import { Link, useNavigate } from "react-router-dom";
import { Alert, Button, Empty, Spin, Table, Tag, Tooltip } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import type { ReactNode } from "react";
import dayjs from "dayjs";
import { appsApi, jobsApi, runsApi, systemApi } from "@/api";
import { Dot, RunStatusTag, TriggerTag } from "@/components/StatusTag";
import { useFetch } from "@/hooks/useFetch";
import { fmtAgo, fmtCount, fmtDuration, fmtShortTime, fmtUntil, runElapsed } from "@/utils/format";
import { useClock } from "@/hooks/useClock";
import type { JobView, RunView } from "@/types";

const REFRESH = 15_000;
const HOURS = Array.from({ length: 24 }, (_, h) => h);
const pad = (h: number) => String(h).padStart(2, "0");

// 各状态一共有多少次。pageSize 给 1 是为了少取点东西，只要 total。
const countRuns = (status?: string) => runsApi.list({ pageSize: 1, status });

interface Hour {
  ok: number;
  warn: number;
  fail: number;
}

function hourTotal(h: Hour) {
  return h.ok + h.warn + h.fail;
}

interface Attention {
  key: string;
  to: string;
  main: string;
  sub: string;
  right: ReactNode;
}

function Overview() {
  const navigate = useNavigate();
  const counts = useFetch(
    () =>
      Promise.all([countRuns(), countRuns("success"), countRuns("failed"), countRuns("running"), countRuns("queued")]),
    [],
    { interval: REFRESH },
  );
  const dist = useFetch(() => runsApi.list({ pageSize: 200 }), [], { interval: REFRESH });
  const recent = useFetch(() => runsApi.list({ pageSize: 10 }), [], { interval: REFRESH });
  const jobs = useFetch(() => jobsApi.list({ pageSize: 200 }), [], { interval: REFRESH });
  const instances = useFetch(() => appsApi.instances(), [], { interval: REFRESH });
  const info = useFetch(() => systemApi.info(), [], { interval: 60_000 });
  // 每 5 秒重画一次：相对时间（「3 分钟后」这些）要跟着走
  useClock(5_000);

  const refreshAll = () => {
    counts.refresh();
    dist.refresh();
    recent.refresh();
    jobs.refresh();
    instances.refresh();
    info.refresh();
  };

  const error = counts.error || dist.error || recent.error || jobs.error || instances.error;
  const [total, success, failed, running, queued] = counts.data ?? [];
  const jobList = jobs.data?.items ?? [];
  const instanceList = instances.data ?? [];

  const sample = dist.data?.items ?? [];

  // 需要关注的：最近失败过的任务、代码里已经没有的任务、掉线的实例
  const attention: Attention[] = [];
  // 最近这批执行里失败过的任务：失败了几次、最近一次失败在什么时候
  const failures = new Map<string, { job?: JobView; count: number; last: string }>();
  sample.forEach((r) => {
    if (r.status !== "failed" && r.status !== "lost") return;
    const at = r.triggered ?? "";
    const f = failures.get(r.jobId);
    if (!f) {
      failures.set(r.jobId, { job: jobList.find((j) => j.id === r.jobId), count: 1, last: at });
      return;
    }
    f.count += 1;
    if (at > f.last) f.last = at;
  });
  Array.from(failures.values())
    .filter((f) => f.job)
    .sort((a, b) => b.last.localeCompare(a.last))
    .forEach((f) => {
      const job = f.job as JobView;
      const still = job.lastStatus === "failed" || job.lastStatus === "lost";
      attention.push({
        key: `fail-${job.id}`,
        to: `/runs?jobId=${job.id}&status=failed`,
        main: job.title,
        sub: `${job.app} / ${job.name} · 最近这 ${sample.length} 次里失败 ${f.count} 次，最近一次 ${fmtAgo(f.last)}`,
        right: still ? (
          <Tag bordered={false} color="error" className="status-tag">
            还在失败
          </Tag>
        ) : (
          <Tag bordered={false} className="status-tag">
            后来成功了
          </Tag>
        ),
      });
    });
  jobList
    .filter((j) => j.missing)
    .forEach((j) =>
      attention.push({
        key: `missing-${j.id}`,
        to: `/jobs?app=${encodeURIComponent(j.app)}&keyword=${encodeURIComponent(j.name)}`,
        main: j.title,
        sub: `${j.app} / ${j.name} · 在线的执行器都不再上报这个任务`,
        right: (
          <Tag bordered={false} color="warning" className="status-tag">
            代码里没有
          </Tag>
        ),
      }),
    );
  instanceList
    .filter((i) => !i.live)
    .forEach((i) =>
      attention.push({
        key: `inst-${i.app}-${i.address}`,
        to: `/executors?app=${encodeURIComponent(i.app)}`,
        main: i.name,
        sub: `${i.app} · ${i.address} · 最后心跳 ${fmtAgo(i.lastBeat)}`,
        right: (
          <Dot on={false} tone="warn">
            离线
          </Dot>
        ),
      }),
    );
  const disabledCount = jobList.filter((j) => !j.enabled).length;
  if (disabledCount > 0) {
    attention.push({
      key: "disabled",
      to: "/jobs?enabled=false",
      main: `有 ${disabledCount} 个任务停着`,
      sub: "到点不会触发",
      right: <span className="faint">查看</span>,
    });
  }

  // 接下来要跑的：按下一次触发时间排
  const upcoming = jobList
    .filter((j) => j.enabled && j.nextTrigger)
    .sort((a, b) => (a.nextTrigger as string).localeCompare(b.nextTrigger as string))
    .slice(0, 8);

  // 这些执行按小时分布
  const hours: Hour[] = HOURS.map(() => ({ ok: 0, warn: 0, fail: 0 }));
  sample.forEach((r) => {
    const d = dayjs(r.triggered);
    if (!d.isValid()) return;
    const h = hours[d.hour()];
    if (r.status === "success") h.ok += 1;
    else if (r.status === "failed" || r.status === "lost") h.fail += 1;
    else h.warn += 1;
  });
  const max = Math.max(1, ...hours.map(hourTotal));
  const pct = (n: number) => `${(n / max) * 100}%`;

  const sys = info.data;
  const uptime = sys?.startedAt ? fmtDuration(Math.max(0, dayjs(sys.serverTime || undefined).diff(dayjs(sys.startedAt)))) : null;

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">概览</h1>
          <p className="page-sub">
            每 15 秒自动刷新
            {sys && <> · 执行记录保留 {sys.retentionDays} 天</>}
          </p>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={refreshAll}>
            刷新
          </Button>
        </div>
      </div>

      {error && <Alert className="notice" type="error" showIcon message={error} />}

      <Spin spinning={counts.loading}>
        <div className="kpi-grid">
          <Link to="/runs" className="kpi is-link">
            <div className="kpi-label">执行记录</div>
            <div className="kpi-value">{fmtCount(total?.total)}</div>
            <div className="kpi-foot">保留期内的全部执行</div>
          </Link>
          <Link to="/runs?status=success" className="kpi is-link">
            <div className="kpi-label">成功</div>
            <div className="kpi-value">
              {fmtCount(success?.total)}
              {total?.total ? <small>成功率 {Math.round(((success?.total ?? 0) / total.total) * 100)}%</small> : null}
            </div>
            <div className="kpi-foot">按执行次数算，重试的每次各算一次</div>
          </Link>
          <Link to="/runs?status=failed" className="kpi is-link">
            <div className="kpi-label">失败</div>
            <div className="kpi-value">{fmtCount(failed?.total)}</div>
            <div className="kpi-foot">看「需要关注」里是哪几个任务</div>
          </Link>
          <Link to="/runs?status=running" className="kpi is-link">
            <div className="kpi-label">执行中</div>
            <div className="kpi-value">
              {fmtCount(running?.total)}
              {(queued?.total ?? 0) > 0 && <small>另有 {queued?.total} 次待执行</small>}
            </div>
            <div className="kpi-foot">
              在线实例 {instanceList.filter((i) => i.live).length} / {instanceList.length} · 任务 {jobList.length}
            </div>
          </Link>
        </div>
      </Spin>

      <div className="grid-2">
        <section className="panel">
          <div className="panel-head">
            <div>
              <span className="panel-title">最近 {sample.length} 次执行</span>
              <span className="panel-sub">按触发的小时分布</span>
            </div>
            <div className="panel-extra day-legend">
              <span>
                <i className="ok" />
                成功
              </span>
              <span>
                <i className="warn" />
                进行中 / 已终止
              </span>
              <span>
                <i className="fail" />
                失败 / 失联
              </span>
            </div>
          </div>
          <div className="panel-body">
            {sample.length === 0 ? (
              <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有执行记录" />
            ) : (
              <>
                <div className="day-bars">
                  {hours.map((h, hour) => (
                    <Tooltip
                      key={hour}
                      title={
                        hourTotal(h) === 0
                          ? `${pad(hour)} 点 · 没有执行`
                          : `${pad(hour)} 点 · 成功 ${h.ok} · 失败 ${h.fail}${h.warn ? ` · 其它 ${h.warn}` : ""}`
                      }
                    >
                      <div className="day-col">
                        {h.fail > 0 && <i className="fail" style={{ height: pct(h.fail) }} />}
                        {h.warn > 0 && <i className="warn" style={{ height: pct(h.warn) }} />}
                        {h.ok > 0 && <i className="ok" style={{ height: pct(h.ok) }} />}
                      </div>
                    </Tooltip>
                  ))}
                </div>
                <div className="day-hours">
                  {HOURS.map((h) => (
                    <span key={h}>{h % 6 === 0 ? pad(h) : ""}</span>
                  ))}
                </div>
              </>
            )}
          </div>
        </section>

        <section className="panel">
          <div className="panel-head">
            <div>
              <span className="panel-title">需要关注</span>
              <span className="panel-sub">{attention.length ? `${attention.length} 项` : "一切正常"}</span>
            </div>
          </div>
          {attention.length === 0 ? (
            <div className="panel-body muted">没有失败的任务，没有掉线的实例。</div>
          ) : (
            <div className="rows">
              {attention.map((a) => (
                <Link key={a.key} to={a.to}>
                  <div className="rows-main">
                    <b>{a.main}</b>
                    <span>{a.sub}</span>
                  </div>
                  {a.right}
                </Link>
              ))}
            </div>
          )}
        </section>
      </div>

      <div className="grid-2 gap-top">
        <section className="panel">
          <div className="panel-head">
            <div>
              <span className="panel-title">最近执行</span>
              <span className="panel-sub">最新 10 次</span>
            </div>
            <div className="panel-extra">
              <Link to="/runs">全部</Link>
            </div>
          </div>
          <Table<RunView>
            className="table-noborder"
            rowKey="id"
            size="small"
            pagination={false}
            dataSource={recent.data?.items ?? []}
            loading={recent.loading}
            locale={{ emptyText: "还没有执行记录" }}
            onRow={(r) => ({ onClick: () => navigate(`/runs/${r.id}`), style: { cursor: "pointer" } })}
            columns={[
              { title: "时间", dataIndex: "triggered", width: 110, render: (v: string) => <span className="num nowrap">{fmtShortTime(v)}</span> },
              { title: "应用", dataIndex: "app", width: 90, render: (v: string) => <span className="nowrap">{v}</span> },
              { title: "任务", dataIndex: "jobName", width: 120, ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
              { title: "触发", dataIndex: "trigger", width: 96, render: (v: RunView["trigger"]) => <TriggerTag trigger={v} /> },
              { title: "状态", dataIndex: "status", width: 88, render: (v: RunView["status"]) => <RunStatusTag status={v} /> },
              { title: "耗时", key: "elapsed", width: 96, align: "right", render: (_: unknown, r) => <span className="num">{runElapsed(r)}</span> },
            ]}
          />
        </section>

        <section className="panel">
          <div className="panel-head">
            <div>
              <span className="panel-title">接下来要跑</span>
              <span className="panel-sub">最近触发的 8 个</span>
            </div>
            <div className="panel-extra">
              <Link to="/jobs">全部任务</Link>
            </div>
          </div>
          {upcoming.length === 0 ? (
            <div className="panel-body muted">没有排定时间的任务。</div>
          ) : (
            <div className="rows">
              {upcoming.map((j) => (
                <Link key={j.id} to={`/runs?jobId=${j.id}`}>
                  <div className="rows-main">
                    <b>{j.title}</b>
                    <span>
                      {j.app} / {j.name} · <span className="mono">{j.cron}</span>
                    </span>
                  </div>
                  <div className="up-next">
                    <b>{fmtUntil(j.nextTrigger)}</b>
                    <span>{fmtShortTime(j.nextTrigger)}</span>
                  </div>
                </Link>
              ))}
            </div>
          )}
        </section>
      </div>

      {sys && (
        <p className="sys-line faint">
          中心 v{sys.version} · {sys.goVersion}
          {uptime && <> · 已运行 {uptime}</>} · 数据库 {sys.dbDriver} · 自动建档{sys.autoCreate ? "开" : "关"}
          {sys.leader ? "" : " · 这一台不是主节点"}
        </p>
      )}
    </div>
  );
}

export default Overview;
