import { useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { Alert, Button, Empty, Input, Select, Switch, Table, Tag, Tooltip, type TableColumnsType } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { appsApi, jobsApi, runsApi } from "@/api";
import { errorMessage } from "@/api/request";
import { KillModal } from "@/components/KillModal";
import { RunStatusTag, TriggerTag } from "@/components/StatusTag";
import { useClock } from "@/hooks/useClock";
import { useFetch } from "@/hooks/useFetch";
import { clip, fmtShortTime, runElapsed } from "@/utils/format";
import { RUN_STATUSES, TRIGGERS, type RunView } from "@/types";

const ACTIVE = new Set(["queued", "running"]);
const ALL = "__all__";

export default function Runs() {
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const now = useClock(1000);

  const jobId = params.get("jobId") ?? "";
  const app = params.get("app") ?? "";
  const status = params.get("status") ?? "";
  const trigger = params.get("trigger") ?? "";
  const page = Number(params.get("page")) || 1;
  const pageSize = Number(params.get("pageSize")) || 10;
  const auto = params.get("auto") !== "0";

  const update = (patch: Record<string, string | number | null>) => {
    const next = new URLSearchParams(params);
    Object.entries(patch).forEach(([k, v]) => {
      if (v === null || v === "" || v === ALL) next.delete(k);
      else next.set(k, String(v));
    });
    setParams(next);
  };

  const list = useFetch(
    () => runsApi.list({ jobId, app, status, trigger, page, pageSize }),
    [jobId, app, status, trigger, page, pageSize],
    { interval: auto ? 5000 : 0 },
  );
  const apps = useFetch(() => appsApi.list(), [], { interval: 60_000 });
  // 只看某一个任务的执行时，把任务名取来放在标题里
  const job = useFetch(() => (jobId ? jobsApi.get(jobId) : Promise.resolve(null)), [jobId], {});

  const rows = list.data?.items ?? [];
  const total = list.data?.total ?? 0;
  // 这页里还有没跑完的，才需要自动刷新
  const hasActive = rows.some((r) => ACTIVE.has(r.status));
  const [killing, setKilling] = useState<RunView | null>(null);

  const columns: TableColumnsType<RunView> = [
    {
      title: "执行",
      dataIndex: "id",
      width: 110,
      render: (_, run) => (
        <Link to={`/runs/${run.id}`} className="mono table-link" onClick={(e) => e.stopPropagation()}>
          {run.id.slice(0, 8)}
        </Link>
      ),
    },
    {
      title: "应用 / 任务",
      key: "job",
      width: 230,
      render: (_, run) => (
        <Link to={`/runs?jobId=${run.jobId}`} className="stack-sm table-link" onClick={(e) => e.stopPropagation()}>
          <span className="small">{run.jobName}</span>
          <span className="mono small muted">{run.app}</span>
        </Link>
      ),
    },
    {
      title: "触发",
      dataIndex: "trigger",
      width: 130,
      render: (_, run) => (
        <div className="stack-sm">
          <div>
            <TriggerTag trigger={run.trigger} />
          </div>
          {run.attempt > 0 && <span className="small faint">第 {run.attempt + 1} 次尝试</span>}
        </div>
      ),
    },
    {
      title: "状态",
      dataIndex: "status",
      width: 130,
      render: (_, run) => (
        <div className="stack-sm">
          <RunStatusTag status={run.status} />
          {run.status === "running" && <span className="small faint">已跑 {runElapsed(run, now)}</span>}
        </div>
      ),
    },
    {
      title: "开始",
      dataIndex: "started",
      width: 130,
      render: (_, run) => (
        <Tooltip title={run.started ?? run.triggered ?? ""}>
          <span className="nowrap num">{fmtShortTime(run.started ?? run.triggered)}</span>
        </Tooltip>
      ),
    },
    {
      title: "耗时",
      key: "elapsed",
      width: 100,
      render: (_, run) => <span className="num">{runElapsed(run, now)}</span>,
    },
    {
      title: "结果",
      key: "result",
      render: (_, run) => {
        const text = run.error || run.result || "";
        if (!text) return run.status === "skipped" ? <span className="faint">—</span> : <span className="faint" />;
        return (
          <Tooltip title={<span className="break">{text}</span>} placement="topLeft">
            <div className={`cell-result ${run.error ? "is-error" : ""}`}>{clip(text.split("\n")[0], 120)}</div>
          </Tooltip>
        );
      },
    },
    {
      title: "操作",
      key: "actions",
      width: 80,
      render: (_, run) =>
        ACTIVE.has(run.status) ? (
          <Button type="link" size="small" danger className="pad-none" onClick={(e) => { e.stopPropagation(); setKilling(run); }}>
            终止
          </Button>
        ) : null,
    },
  ];

  const jobTitle = job.data ? job.data.title || job.data.name : "";
  const filters: { key: string; label: string; clear: Record<string, string | null> }[] = [
    ...(jobId
      ? [{ key: "job", label: `任务：${jobTitle || `#${jobId}`}`, clear: { jobId: null, app: null } }]
      : app
        ? [{ key: "app", label: `应用：${app}`, clear: { app: null } }]
        : []),
    ...(status ? [{ key: "status", label: `状态：${status}`, clear: { status: null } }] : []),
    ...(trigger ? [{ key: "trigger", label: `触发：${trigger}`, clear: { trigger: null } }] : []),
  ];

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h2 className="page-title">{jobId ? <>{jobTitle || "执行记录"} 的执行记录</> : "执行记录"}</h2>
          <div className="page-sub">每次到点、手动执行、失败重试各记一条</div>
        </div>
        <div className="page-actions">
          {jobId && <Button onClick={() => update({ jobId: null })}>全部执行记录</Button>}
          <Button icon={<ReloadOutlined />} onClick={() => list.refresh()} />
        </div>
      </div>

      <div className="toolbar">
        <Select
          allowClear
          variant="outlined"
          placeholder="全部应用"
          style={{ width: 180 }}
          value={app || undefined}
          disabled={!!jobId}
          onChange={(v) => update({ app: v ?? null, page: null })}
          options={(apps.data ?? []).map((a) => ({ value: a.app, label: a.app }))}
        />
        <Select
          allowClear
          variant="outlined"
          placeholder="全部状态"
          style={{ width: 150 }}
          value={status || undefined}
          onChange={(v) => update({ status: v ?? null, page: null })}
          options={RUN_STATUSES.map((s) => ({ value: s.value, label: s.label }))}
        />
        <Select
          allowClear
          variant="outlined"
          placeholder="全部触发"
          style={{ width: 150 }}
          value={trigger || undefined}
          onChange={(v) => update({ trigger: v ?? null, page: null })}
          options={TRIGGERS.map((t) => ({ value: t.value, label: t.label }))}
        />
        <span className="toolbar-sep" />
        <span className="toolbar-label">自动刷新</span>
        <Switch size="small" checked={auto} onChange={(v) => update({ auto: v ? null : "0" })} />
        <span className="toolbar-spacer" />
        <span className="toolbar-count">
          共 {total} 条{auto && hasActive ? " · 每 5 秒刷新" : ""}
        </span>
      </div>

      {filters.length > 0 && (
        <div className="chip-row">
          {filters.map((f) => (
            <Tag key={f.key} closable onClose={() => update({ ...f.clear, page: null })}>
              {f.label}
            </Tag>
          ))}
          <a onClick={() => setParams({ auto: auto ? "" : "0" })}>清空筛选</a>
        </div>
      )}

      {list.error && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 12 }}
          message={errorMessage(list.error, "执行记录没取到")}
          action={
            <Button size="small" onClick={() => list.refresh()}>
              重试
            </Button>
          }
        />
      )}

      <div className="table-card">
        <Table<RunView>
          rowKey="id"
          size="middle"
          columns={columns}
          dataSource={rows}
          loading={list.loading}
          pagination={{
            current: page,
            pageSize,
            total,
            showSizeChanger: true,
            pageSizeOptions: [10, 20, 50],
            showTotal: (n) => `共 ${n} 条`,
            onChange: (p, ps) => update({ page: p === 1 ? null : p, pageSize: ps === 10 ? null : ps }),
          }}
          onRow={(run) => ({ className: "row-link", onClick: () => navigate(`/runs/${run.id}`) })}
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={jobId || app || status || trigger ? "没有符合条件的执行记录" : "还没有执行记录"} /> }}
        />
      </div>

      <KillModal run={killing} onClose={() => setKilling(null)} onDone={() => list.refresh()} />
    </div>
  );
}
