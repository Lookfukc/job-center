import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { Alert, App, Button, Empty, Segmented, Spin, Switch, Tag } from "antd";
import { CopyOutlined, DownloadOutlined, PauseCircleOutlined, ReloadOutlined } from "@ant-design/icons";
import { runsApi } from "@/api";
import { errorMessage } from "@/api/request";
import { KillModal } from "@/components/KillModal";
import { Dot, RunStatusTag, TriggerTag } from "@/components/StatusTag";
import { useFetch } from "@/hooks/useFetch";
import { fmtDuration, fmtShortTime, fmtTime, fmtTimeout, runElapsed } from "@/utils/format";
import { runStatusLabel } from "@/components/StatusTag";
import type { LogLine } from "@/types";

const ACTIVE = new Set(["queued", "running"]);
// 一次最多取多少行；页面上最多画多少行（再多的可以下载）
const PAGE = 500;
const RENDER_CAP = 5000;

function logText(lines: LogLine[]): string {
  return lines.map((l) => `${l.at ? fmtTime(l.at) : ""} [${l.level.toUpperCase()}] ${l.message}`).join("\n");
}

export default function RunDetail() {
  const { runId = "" } = useParams();
  const idRef = useRef(runId);
  idRef.current = runId;
  const { message } = App.useApp();
  const run = useFetch(() => runsApi.get(runId), [runId], {
    interval: 2000,
    poll: (d) => ACTIVE.has(d?.status ?? ""),
  });
  const r = run.data;
  const active = !!r && ACTIVE.has(r.status);

  const siblings = useFetch(() => (r ? runsApi.list({ jobId: r.jobId, pageSize: 10 }) : Promise.resolve(null)), [r?.jobId], { interval: 15_000 });

  // ---- 日志：按行号往下取。cursor 是下一批的起点：-1 还没取，大于 0 是没取完，0 是取完了 ----
  const [lines, setLines] = useState<LogLine[]>([]);
  const [cursor, setCursor] = useState(-1);
  const [logError, setLogError] = useState("");
  const [logLoading, setLogLoading] = useState(false);
  const [follow, setFollow] = useState(true);
  const [wrap, setWrap] = useState(true);
  const [level, setLevel] = useState("all");
  const logBox = useRef<HTMLDivElement>(null);
  const loadingId = useRef("");
  const lastSeq = useRef(0);
  const cursorRef = useRef(-1);
  const wasActive = useRef(false);
  cursorRef.current = cursor;

  // 换了一条执行：在画之前就把日志清掉从头取，不让旧的游标用到新的执行上
  const [seen, setSeen] = useState(runId);
  if (seen !== runId) {
    setSeen(runId);
    setLines([]);
    setCursor(-1);
    lastSeq.current = 0;
    setLogError("");
    setFollow(true);
    setLevel("all");
  }

  // from 是 0 就从头取、整份替换；不是 0 就接在后面。quiet 是后台看着有没有新行，不转圈。
  const load = async (from: number, quiet = false) => {
    const id = runId;
    if (!id || loadingId.current === id) return;
    loadingId.current = id;
    if (!quiet) setLogLoading(true);
    try {
      const page = await runsApi.logs(id, from, PAGE);
      if (idRef.current !== id) return;
      setLines((old) => (from === 0 ? page.items : [...old, ...page.items]));
      if (page.items.length > 0) lastSeq.current = page.items[page.items.length - 1].seq;
      else if (from === 0) lastSeq.current = 0;
      setCursor(page.next);
      setLogError("");
    } catch (e) {
      if (idRef.current === id) setLogError(errorMessage(e, "日志没取到"));
    } finally {
      if (loadingId.current === id) loadingId.current = "";
      if (idRef.current === id) setLogLoading(false);
    }
  };

  // 没取完就接着取
  useEffect(() => {
    if (cursor === -1) load(0);
    else if (cursor > 0) load(cursor);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cursor, runId]);

  // 取完之后执行还在跑：每 2 秒看一眼有没有新行；跑完的那一刻再补最后一眼
  useEffect(() => {
    if (!active) return;
    const t = window.setInterval(() => {
      if (cursorRef.current === 0) load(lastSeq.current, true);
    }, 2000);
    return () => window.clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, runId]);

  useEffect(() => {
    if (wasActive.current && !active && cursorRef.current === 0) load(lastSeq.current);
    wasActive.current = active;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active]);

  // 跟随到底部
  useEffect(() => {
    if (follow && logBox.current) logBox.current.scrollTop = logBox.current.scrollHeight;
  }, [lines, follow, wrap, level]);

  const shown = useMemo(() => (level === "all" ? lines : lines.filter((l) => l.level === level)), [lines, level]);
  const hiddenBefore = Math.max(0, shown.length - RENDER_CAP);
  const rendered = hiddenBefore > 0 ? shown.slice(hiddenBefore) : shown;
  const counts = useMemo(() => {
    const c = { info: 0, warn: 0, error: 0 };
    lines.forEach((l) => {
      if (l.level === "warn") c.warn++;
      else if (l.level === "error") c.error++;
      else c.info++;
    });
    return c;
  }, [lines]);

  const copy = async (text: string, what: string) => {
    try {
      await navigator.clipboard.writeText(text);
      message.success(`${what}已复制`);
    } catch {
      message.error("复制失败，浏览器没让访问剪贴板");
    }
  };

  const download = () => {
    const blob = new Blob([logText(lines) + "\n"], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${runId}.log`;
    a.click();
    URL.revokeObjectURL(url);
  };

  const [killing, setKilling] = useState(false);

  if (run.error && !r) {
    return (
      <div className="page">
        <Alert type="error" showIcon message={errorMessage(run.error, "这条执行没取到")} description="可能已经被清理掉了（执行记录只保留一段时间）。" />
      </div>
    );
  }
  if (!r) {
    return (
      <div className="page">
        <Spin />
      </div>
    );
  }

  const desc: [string, React.ReactNode][] = [
    [
      "任务",
      <Link to={`/runs?jobId=${r.jobId}`}>
        {r.jobName} <span className="mono muted">{r.app}</span>
      </Link>,
    ],
    [
      "触发",
      <>
        <TriggerTag trigger={r.trigger} />
        {r.operator && <span className="muted"> 由 {r.operator} 手动执行</span>}
      </>,
    ],
    [
      "尝试",
      r.attempt > 0 ? (
        <>
          第 {r.attempt + 1} 次
          {r.retryOf && (
            <>
              ，重试自 <Link to={`/runs/${r.retryOf}`}>{r.retryOf.slice(0, 8)}</Link>
            </>
          )}
        </>
      ) : (
        "第 1 次"
      ),
    ],
    ["参数", r.param ? <span className="code break">{r.param}</span> : <span className="faint">没有</span>],
    ["实例", r.address ? <span className="mono">{r.address}</span> : <span className="faint">还没分到实例</span>],
    ["限时", fmtTimeout(r.timeoutSec)],
    ["触发时间", <span className="num">{fmtTime(r.triggered)}</span>],
    ["开始", <span className="num">{fmtTime(r.started)}</span>],
    ["结束", <span className="num">{fmtTime(r.finished)}</span>],
    ["耗时", active ? `${runElapsed(r)}（还在跑）` : runElapsed(r)],
    ["执行 ID", <span className="mono">{r.id}</span>],
    ["日志", `${r.logLines} 行`],
  ];

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h2 className="page-title run-title">
            <span className="mono">{r.id.slice(0, 12)}</span>
            <RunStatusTag status={r.status} />
            {active && (
              <span className="faint run-live">
                <Dot on tone="info">{r.status === "queued" ? "排队中" : "正在跑"}</Dot>
              </span>
            )}
          </h2>
          <div className="page-sub">
            {r.app} / {r.jobName} · {fmtTime(r.triggered)} 触发{r.finished ? `，${runElapsed(r)}跑完` : ""}
          </div>
        </div>
        <div className="page-actions">
          {active && (
            <Button danger icon={<PauseCircleOutlined />} onClick={() => setKilling(true)}>
              终止
            </Button>
          )}
          <Button icon={<CopyOutlined />} onClick={() => copy(r.id, "执行 ID")}>
            复制 ID
          </Button>
          <Button icon={<ReloadOutlined />} onClick={() => run.refresh()}>
            刷新
          </Button>
        </div>
      </div>

      {run.error && <Alert type="error" showIcon style={{ marginBottom: 12 }} message={errorMessage(run.error, "刷新失败")} />}

      <div className="grid-2">
        <div className="col-stack">
          <section className="panel">
            <div className="panel-head">
              <h3 className="panel-title">这次执行</h3>
              <div className="panel-extra">
                状态：<span className="strong">{runStatusLabel(r.status)}</span>
              </div>
            </div>
            <div className="panel-body">
              <dl className="desc">
                {desc.map(([k, v]) => (
                  <div key={k}>
                    <dt>{k}</dt>
                    <dd>{v}</dd>
                  </div>
                ))}
              </dl>
            </div>
          </section>

          {r.result && (
            <section className="panel">
              <div className="panel-head">
                <h3 className="panel-title">结果</h3>
                <div className="panel-extra">
                  <a onClick={() => copy(r.result ?? "", "结果")}>复制</a>
                </div>
              </div>
              <div className="panel-body">
                <pre className="code-block">{r.result}</pre>
              </div>
            </section>
          )}

          {r.error && (
            <section className="panel">
              <div className="panel-head">
                <h3 className="panel-title">错误</h3>
                <div className="panel-extra">
                  <a onClick={() => copy(r.error ?? "", "错误")}>复制</a>
                </div>
              </div>
              <div className="panel-body">
                <pre className="code-block is-error">{r.error}</pre>
              </div>
            </section>
          )}

          <section className="panel">
            <div className="panel-head">
              <h3 className="panel-title">日志</h3>
              <div className="panel-extra log-toolbar">
                <Segmented
                  size="small"
                  value={level}
                  onChange={(v) => setLevel(v as string)}
                  options={[
                    { label: `全部 ${lines.length}`, value: "all" },
                    { label: `警告 ${counts.warn}`, value: "warn" },
                    { label: `错误 ${counts.error}`, value: "error" },
                  ]}
                />
                <span className="toolbar-sep" />
                <span className="toolbar-label">换行</span>
                <Switch size="small" checked={wrap} onChange={setWrap} />
                {active && (
                  <>
                    <span className="toolbar-label">跟随</span>
                    <Switch size="small" checked={follow} onChange={setFollow} />
                  </>
                )}
                <Button size="small" icon={<CopyOutlined />} disabled={lines.length === 0} onClick={() => copy(logText(lines), "日志")}>
                  复制
                </Button>
                <Button size="small" icon={<DownloadOutlined />} disabled={lines.length === 0} onClick={download}>
                  下载
                </Button>
              </div>
            </div>
            <div className="panel-body panel-body-flush">
              {logError && <Alert type="error" showIcon message={logError} style={{ margin: 12 }} action={<Button size="small" onClick={() => load(cursor || 0)}>重试</Button>} />}
              {lines.length === 0 && !logError && !logLoading && (
                <div className="log-empty">
                  {active ? "还没有日志。任务写了日志，这里会跟着出来。" : "这次执行没有日志。"}
                  {r.logLines > 0 ? " 中心记着它有日志，可能已经被清理了。" : ""}
                </div>
              )}
              {hiddenBefore > 0 && (
                <div className="log-notice">
                  前面的 {hiddenBefore} 行没有画出来，要看完整的请下载。
                </div>
              )}
              <div
                className={`log-view ${wrap ? "is-wrap" : ""}`}
                ref={logBox}
                onScroll={(e) => {
                  const el = e.currentTarget;
                  if (follow && el.scrollHeight - el.scrollTop - el.clientHeight > 40) setFollow(false);
                  else if (!follow && active && el.scrollHeight - el.scrollTop - el.clientHeight <= 2) setFollow(true);
                }}
              >
                {rendered.map((l) => (
                  <div key={l.seq} className="log-line">
                    <span className="log-time">{l.at ? fmtTime(l.at) : ""}</span>
                    <span className={`log-level level-${l.level}`}>{l.level.toUpperCase()}</span>
                    <span className="log-msg">{l.message}</span>
                  </div>
                ))}
                {logLoading && (
                  <div className="log-notice">
                    <Spin size="small" /> 取日志中
                  </div>
                )}
              </div>
            </div>
          </section>
        </div>

        <aside className="col-stack">
          <section className="panel">
            <div className="panel-head">
              <h3 className="panel-title">同一任务的最近执行</h3>
              <div className="panel-extra">
                <Link to={`/runs?jobId=${r.jobId}`}>全部</Link>
              </div>
            </div>
            <div className="panel-body">
              <div className="rows">
                {(siblings.data?.items ?? [])
                  .filter((s) => s.id !== r.id)
                  .slice(0, 8)
                  .map((s) => (
                    <Link key={s.id} to={`/runs/${s.id}`} className={`sibling ${s.id === r.retryOf ? "is-retry-of" : ""}`}>
                      <div className="rows-main">
                        <b>
                          <span className="mono">{s.id.slice(0, 8)}</span>
                          <RunStatusTag status={s.status} />
                          {s.attempt > 0 && <span className="faint"> 第 {s.attempt + 1} 次</span>}
                        </b>
                        <span>
                          {fmtShortTime(s.started ?? s.triggered)} · {runElapsed(s)}
                        </span>
                      </div>
                    </Link>
                  ))}
                {(siblings.data?.items ?? []).filter((s) => s.id !== r.id).length === 0 && <div className="log-empty">没有别的执行记录</div>}
              </div>
            </div>
          </section>
          {r.error && (
            <section className="panel">
              <div className="panel-head">
                <h3 className="panel-title">碰到错误可以看</h3>
              </div>
              <div className="panel-body hint-list">
                <div>
                  <Tag bordered={false}>{runStatusLabel(r.status)}</Tag>
                  {r.status === "lost" ? "中心联系不上执行器，或者执行器到点没有回话。先看执行器还在不在线。" : r.status === "killed" ? "这次执行是被终止的。" : "任务自己抛了错。错误里第一行「at」前面的那句通常是原因；下面是从哪一行抛出来的。"}
                </div>
                <div>
                  <Link to={`/executors?app=${encodeURIComponent(r.app)}`}>看 {r.app} 的执行器</Link>
                </div>
                <div>
                  <Link to={`/jobs?app=${encodeURIComponent(r.app)}&keyword=${encodeURIComponent(r.jobName)}`}>看任务的设置</Link>
                </div>
              </div>
            </section>
          )}
        </aside>
      </div>

      <KillModal run={killing ? r : null} onClose={() => setKilling(false)} onDone={() => run.refresh()} />
    </div>
  );
}
