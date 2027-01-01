import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { Alert, App, Button, Segmented, Spin, Switch, Tooltip } from "antd";
import { ArrowLeftOutlined, CopyOutlined, DownloadOutlined, FileUnknownOutlined, PauseCircleOutlined, ReloadOutlined } from "@ant-design/icons";
import { runsApi } from "@/api";
import { useCan } from "@/hooks/useCan";
import { P } from "@/perms";
import { errorMessage, saveFile } from "@/api/request";
import { KillModal } from "@/components/KillModal";
import { RunStatusTag, TRIGGER_LABEL, TriggerTag } from "@/components/StatusTag";
import { useFetch } from "@/hooks/useFetch";
import { fmtShortTime, fmtTime, fmtTimeout, runElapsed } from "@/utils/format";
import type { LogLine } from "@/types";
import "./detail.scss";

const ACTIVE = new Set(["queued", "running"]);
// 单次请求的最大行数；界面最多渲染的行数（超出部分可下载）
const PAGE = 500;
const RENDER_CAP = 5000;

function logText(lines: LogLine[]): string {
  return lines.map((l) => `${l.at ? fmtTime(l.at) : ""} [${l.level.toUpperCase()}] ${l.message}`).join("\n");
}

export default function RunDetail() {
  const { can } = useCan();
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

  // ---- 日志：按行号增量拉取。cursor 为下一批的起点：-1 表示尚未拉取，大于 0 表示未读取完，0 表示已读取完。 ----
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

  // 切换执行记录时：在渲染前清空日志并从头拉取，避免旧游标作用于新的执行记录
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

  // from 为 0 时从头拉取并整体替换，否则追加到末尾。quiet 为后台检查新行，不显示加载状态。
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
      if (idRef.current === id) setLogError(errorMessage(e, "日志加载失败"));
    } finally {
      if (loadingId.current === id) loadingId.current = "";
      if (idRef.current === id) setLogLoading(false);
    }
  };

  // 未读取完时继续拉取
  useEffect(() => {
    if (cursor === -1) load(0);
    else if (cursor > 0) load(cursor);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cursor, runId]);

  // 取完后执行仍在进行：每 2 秒检查一次新行；执行结束时再补取一次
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

  // 跟随滚动到底部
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
      message.error("复制失败，浏览器拒绝访问剪贴板");
    }
  };

  // 下载内容为中心保存的全部日志，包含界面未渲染的部分；文件开头附带本次执行的信息
  const [downloading, setDownloading] = useState(false);
  const download = async () => {
    setDownloading(true);
    try {
      saveFile(await runsApi.logText(runId));
    } catch (e) {
      message.error(errorMessage(e, "日志下载失败"));
    } finally {
      setDownloading(false);
    }
  };

  const [killing, setKilling] = useState(false);

  if (run.error && !r) {
    return (
      <div className="page">
        <div className="page-head">
          <div>
            <Link className="crumb" to="/runs">
              <ArrowLeftOutlined /> 执行记录
            </Link>
            <h1 className="page-title">执行详情</h1>
          </div>
        </div>
        <section className="panel">
          <div className="panel-body state-box">
            <span className="state-icon">
              <FileUnknownOutlined />
            </span>
            <h3>执行记录加载失败</h3>
            <p>
              {errorMessage(run.error, "执行记录加载失败")}
              {runId && (
                <>
                  <br />
                  执行 ID：<span className="mono">{runId}</span>
                </>
              )}
              <br />
              链接无误时，该记录可能已被清理（执行记录仅保留一定天数）。
            </p>
            <div className="state-actions">
              <Link to="/runs">
                <Button type="primary">返回执行记录</Button>
              </Link>
              <Button onClick={() => run.refresh()}>重试</Button>
            </div>
          </div>
        </section>
      </div>
    );
  }
  if (!r) {
    return (
      <div className="page">
        <div className="page-head">
          <div>
            <Link className="crumb" to="/runs">
              <ArrowLeftOutlined /> 执行记录
            </Link>
            <h1 className="page-title">执行详情</h1>
          </div>
        </div>
        <section className="panel">
          <div className="panel-body state-box">
            <Spin />
            <p>正在加载执行记录</p>
          </div>
        </section>
      </div>
    );
  }

  const jobRuns = `/runs`;
  const elapsed = runElapsed(r);

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <Link className="crumb" to={jobRuns}>
            <ArrowLeftOutlined /> 该任务的执行记录
          </Link>
          <h1 className="page-title run-title">
            <span className="run-name">{r.jobName}</span>
            <span className="job-cell-app">{r.app}</span>
            <RunStatusTag status={r.status} />
          </h1>
          <p className="page-sub">
            {TRIGGER_LABEL[r.trigger]}
            {r.operator ? `（${r.operator}）` : ""} · {fmtTime(r.triggered)} 触发
            {r.finished ? ` · 耗时 ${elapsed}` : r.status === "queued" ? " · 待执行" : active ? " · 执行中" : ""}
          </p>
        </div>
        <div className="page-actions">
          {active && can(P.runsKill) && (
            <Button danger icon={<PauseCircleOutlined />} onClick={() => setKilling(true)}>
              终止
            </Button>
          )}
          <Button icon={<ReloadOutlined />} onClick={() => run.refresh()}>
            刷新
          </Button>
        </div>
      </div>

      {run.error && <Alert className="notice" type="error" showIcon message={errorMessage(run.error, "刷新失败")} />}

      {/* 关键信息横条 */}
      <div className="fact-strip">
        <div>
          <div className="fact-label">状态</div>
          <div className="fact-value">
            <RunStatusTag status={r.status} />
          </div>
        </div>
        <div>
          <div className="fact-label">触发方式</div>
          <div className="fact-value">
            <TriggerTag trigger={r.trigger} short={false} />
          </div>
        </div>
        {(r.shardTotal ?? 0) > 0 && (
          <div>
            <div className="fact-label">分片</div>
            <div className="fact-value num">
              第 {(r.shardIndex ?? 0) + 1} 片<span className="faint"> · 共 {r.shardTotal} 片</span>
            </div>
          </div>
        )}
        <div>
          <div className="fact-label">开始</div>
          <div className="fact-value num">{r.started ? fmtTime(r.started) : r.status === "queued" ? "待执行" : "—"}</div>
        </div>
        <div>
          <div className="fact-label">耗时</div>
          <div className="fact-value num">
            {elapsed}
            {active && r.status === "running" && <span className="faint"> · 执行中</span>}
          </div>
        </div>
        <div>
          <div className="fact-label">结束</div>
          <div className="fact-value num">{r.finished ? fmtTime(r.finished) : "—"}</div>
        </div>
      </div>

      <div className="grid-2 grid-detail">
        <div className="col-stack">
          {r.error && (
            <section className="panel">
              <div className="panel-head">
                <h3 className="panel-title">错误</h3>
                <div className="panel-extra">
                  <a onClick={() => copy(r.error ?? "", "错误")}>复制</a>
                </div>
              </div>
              <div className="panel-body">
                <pre className="issue">{r.error}</pre>
              </div>
            </section>
          )}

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

          <section className="panel">
            <div className="panel-head">
              <h3 className="panel-title">日志<span className="panel-sub">{lines.length} 行</span></h3>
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
                {can(P.runsDownloadLog) && (
                  <Button size="small" icon={<DownloadOutlined />} loading={downloading} onClick={download}>
                    下载
                  </Button>
                )}
              </div>
            </div>
            <div className="panel-body panel-body-flush">
              {logError && (
                <Alert
                  className="notice"
                  type="error"
                  showIcon
                  message={logError}
                  action={
                    <Button size="small" onClick={() => load(cursor || 0)}>
                      重试
                    </Button>
                  }
                />
              )}
              {lines.length === 0 && !logError && !logLoading && (
                <div className="log-empty">
                  {active ? "暂无日志，任务输出日志后在此处显示。" : "该次执行无日志。"}
                  {r.logLines > 0 ? " 调度中心记录该执行存在日志，可能已被清理。" : ""}
                </div>
              )}
              {hiddenBefore > 0 && <div className="log-notice">前 {hiddenBefore} 行未渲染，完整内容请下载。</div>}
              {lines.length > 0 && (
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
                      <Spin size="small" /> 正在加载日志
                    </div>
                  )}
                </div>
              )}
              {lines.length === 0 && logLoading && (
                <div className="log-empty">
                  <Spin size="small" /> 正在加载日志
                </div>
              )}
            </div>
          </section>

        </div>

        <aside className="col-stack">
          <section className="panel">
            <div className="panel-head">
              <h3 className="panel-title">详细信息</h3>
            </div>
            <div className="panel-body">
              <dl className="facts">
                <div>
                  <dt>任务</dt>
                  <dd>
                    <Link to={jobRuns}>{r.jobName}</Link>
                  </dd>
                </div>
                <div>
                  <dt>应用</dt>
                  <dd>
                    <Link to={`/executors?app=${encodeURIComponent(r.app)}`}>{r.app}</Link>
                  </dd>
                </div>
                <div>
                  <dt>尝试</dt>
                  <dd>
                    {r.attempt > 0 ? (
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
                    )}
                  </dd>
                </div>
                <div>
                  <dt>实例</dt>
                  <dd>{r.address ? <span className="mono">{r.address}</span> : <span className="faint">尚未分配实例</span>}</dd>
                </div>
                <div>
                  <dt>超时时间</dt>
                  <dd>{fmtTimeout(r.timeoutSec)}</dd>
                </div>
                <div>
                  <dt>参数</dt>
                  <dd>{r.param ? <span className="code">{r.param}</span> : <span className="faint">无</span>}</dd>
                </div>
                <div>
                  <dt>执行 ID</dt>
                  <dd className="cell-inline">
                    <span className="mono">{r.id}</span>
                    <Tooltip title="复制">
                      <Button
                        type="text"
                        size="small"
                        className="pad-none"
                        aria-label="复制执行 ID"
                        icon={<CopyOutlined className="faint" />}
                        onClick={() => copy(r.id, "执行 ID")}
                      />
                    </Tooltip>
                  </dd>
                </div>
                <div>
                  <dt>触发时间</dt>
                  <dd className="num">{fmtTime(r.triggered)}</dd>
                </div>
              </dl>
            </div>
          </section>
        </aside>
      </div>

      <KillModal run={killing ? r : null} onClose={() => setKilling(false)} onDone={() => run.refresh()} />
    </div>
  );
}
