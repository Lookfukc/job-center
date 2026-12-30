import { useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { Alert, App, Button, Dropdown, Empty, Input, Segmented, Select, Switch, Table, Tooltip, type TableColumnsType } from "antd";
import { MoreOutlined, PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import { appsApi, jobsApi } from "@/api";
import { errorMessage } from "@/api/request";
import { Chip, RunStatusTag } from "@/components/StatusTag";
import { useClock } from "@/hooks/useClock";
import { useFetch } from "@/hooks/useFetch";
import { useCan } from "@/hooks/useCan";
import { fmtAgo, fmtTimeout, fmtUntil } from "@/utils/format";
import { P } from "@/perms";
import { BLOCK_STRATEGIES, ROUTE_STRATEGIES, type JobView } from "@/types";
import { CreateJobModal, JobDrawer, RunJobModal } from "./forms";

const BLOCK_LABEL = Object.fromEntries(BLOCK_STRATEGIES.map((b) => [b.value, b.label]));
const ROUTE_LABEL = Object.fromEntries(ROUTE_STRATEGIES.map((r) => [r.value, r.label]));
// 各列宽度加起来的数：窗口比它窄时表格自己横向滚动，不去挤各列
const TABLE_WIDTH = 1000;

export default function Jobs() {
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const { message, modal } = App.useApp();
  const { can } = useCan();
  useClock(10_000);

  const app = params.get("app") ?? "";
  const keyword = params.get("keyword") ?? "";
  const enabledFilter = params.get("enabled") ?? "all";
  const page = Number(params.get("page")) || 1;
  const pageSize = Number(params.get("pageSize")) || 10;
  const createOpen = params.has("create");
  const createName = params.get("create") || "";

  // 筛选条件都放在地址栏里，刷新、后退、从别的页面带条件跳过来都好用
  const update = (patch: Record<string, string | number | null>) => {
    const next = new URLSearchParams(params);
    Object.entries(patch).forEach(([k, v]) => {
      if (v === null || v === "" || v === "all") next.delete(k);
      else next.set(k, String(v));
    });
    setParams(next);
  };

  const [keywordInput, setKeywordInput] = useState(keyword);
  useEffect(() => setKeywordInput(keyword), [keyword]);
  useEffect(() => {
    const t = window.setTimeout(() => {
      if (keywordInput !== keyword) update({ keyword: keywordInput, page: null });
    }, 350);
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keywordInput]);

  const list = useFetch(
    () =>
      jobsApi.list({
        app,
        keyword,
        enabled: enabledFilter === "on" ? true : enabledFilter === "off" ? false : undefined,
        page,
        pageSize,
      }),
    [app, keyword, enabledFilter, page, pageSize],
  );
  const apps = useFetch(() => appsApi.list(), [], { interval: 30_000 });

  const [editing, setEditing] = useState<JobView | null>(null);
  const [running, setRunning] = useState<JobView | null>(null);
  const [toggling, setToggling] = useState<string | null>(null);

  const toggle = async (job: JobView, enabled: boolean) => {
    setToggling(job.id);
    try {
      await jobsApi.setEnabled(job.id, enabled);
      list.refresh();
    } catch (e) {
      message.error(errorMessage(e, "没改上"));
    } finally {
      setToggling(null);
    }
  };

  const revert = (job: JobView) =>
    modal.confirm({
      title: "恢复代码里的设置？",
      content: `${job.title || job.name} 在页面上改过的 ${job.changed.length} 项会全部回到代码里的值。`,
      okText: "恢复",
      cancelText: "取消",
      onOk: async () => {
        try {
          await jobsApi.revert(job.id);
          message.success("已恢复");
          list.refresh();
        } catch (e) {
          message.error(errorMessage(e, "没恢复成"));
        }
      },
    });

  const remove = (job: JobView) =>
    modal.confirm({
      title: "删除这个任务？",
      content: (
        <>
          <span className="mono">{job.app}</span> / <span className="mono">{job.name}</span> 的设置会被删掉；它的执行记录留着。
          {job.fromCode && " 执行器下次心跳还会把它报上来。"}
        </>
      ),
      okText: "删除",
      okButtonProps: { danger: true },
      cancelText: "取消",
      onOk: async () => {
        try {
          await jobsApi.remove(job.id);
          message.success("已删除");
          list.refresh();
        } catch (e) {
          message.error(errorMessage(e, "没删掉"));
        }
      },
    });

  const runDisabled = (job: JobView) => (!job.enabled ? "任务停用了，先启用" : job.missing ? "代码里已经没有这个任务" : "");

  // 到点以后会怎么样，写在定时表达式下面
  const scheduleNote = (job: JobView) =>
    !job.enabled ? "已停用，到点不跑" : job.missing ? "代码里没有它，到点也不会跑" : job.nextTrigger ? fmtUntil(job.nextTrigger) : "";

  const columns: TableColumnsType<JobView> = [
    {
      title: "任务",
      dataIndex: "name",
      width: 290,
      render: (_, job) => (
        <div className="cell-2">
          <div className="cell-main">
            <span className="cell-title" title={job.title || job.name}>
              {job.title || job.name}
            </span>
            {job.missing && <Chip tone="warn">代码里没有</Chip>}
            {!job.fromCode && <Chip>页面创建</Chip>}
            {job.changed.length > 0 && <Chip tone="info">改过 {job.changed.length} 项</Chip>}
          </div>
          <span className="cell-sub" title={`${job.app} / ${job.name}`}>
            {job.app} / {job.name}
          </span>
        </div>
      ),
    },
    {
      title: "定时",
      dataIndex: "cron",
      width: 172,
      render: (_, job) => (
        <div className="cell-2">
          {job.cron ? (
            <span className="mono ellipsis" title={job.cron}>
              {job.cron}
            </span>
          ) : (
            <span className="faint">只能手动执行</span>
          )}
          <span className="cell-sub">{scheduleNote(job)}</span>
        </div>
      ),
    },
    {
      title: "执行设置",
      key: "settings",
      width: 176,
      render: (_, job) => (
        <div className="cell-2">
          <span className="cell-sub" style={{ color: "var(--tl-text-1)" }}>
            {BLOCK_LABEL[job.blockStrategy] ?? job.blockStrategy} · {ROUTE_LABEL[job.routeStrategy] ?? job.routeStrategy}
          </span>
          <span className="cell-sub">
            限时 {fmtTimeout(job.timeoutSec)}
            {job.retryCount > 0 ? ` · 失败后重试 ${job.retryCount} 次` : ""}
          </span>
        </div>
      ),
    },
    {
      title: "最近一次",
      dataIndex: "lastTrigger",
      width: 156,
      render: (_, job) =>
        job.lastStatus ? (
          <span className="cell-inline">
            <RunStatusTag status={job.lastStatus} />
            <span className="cell-note">{job.lastTrigger ? fmtAgo(job.lastTrigger) : ""}</span>
          </span>
        ) : (
          <span className="faint">还没执行过</span>
        ),
    },
    {
      title: "启用",
      dataIndex: "enabled",
      width: 60,
      align: "center",
      render: (_, job) =>
        can(P.jobsEnable) ? (
          <Switch size="small" checked={job.enabled} loading={toggling === job.id} onChange={(v) => toggle(job, v)} />
        ) : (
          <span className="cell-note">{job.enabled ? "已启用" : "已停用"}</span>
        ),
    },
    {
      title: "操作",
      key: "actions",
      width: 136,
      fixed: "right",
      render: (_, job) => (
        <div className="actions" onClick={(e) => e.stopPropagation()}>
          {can(P.jobsRun) && (
            <Tooltip title={runDisabled(job) || undefined}>
              <Button type="link" size="small" className="pad-none" disabled={!!runDisabled(job)} onClick={() => setRunning(job)}>
                执行
              </Button>
            </Tooltip>
          )}
          {can(P.jobsUpdate) && (
            <Button type="link" size="small" className="pad-none" onClick={() => setEditing(job)}>
              编辑
            </Button>
          )}
          <Dropdown
            trigger={["click"]}
            menu={{
              items: [
                { key: "runs", label: "执行记录" },
                ...(can(P.jobsUpdate) ? [{ key: "revert", label: "恢复代码里的设置", disabled: !job.fromCode || job.changed.length === 0 }] : []),
                ...(can(P.jobsDelete) ? [{ type: "divider" as const }, { key: "delete", label: "删除", danger: true }] : []),
              ],
              onClick: ({ key, domEvent }) => {
                domEvent.stopPropagation();
                if (key === "runs") navigate(`/runs?jobId=${job.id}`);
                if (key === "revert") revert(job);
                if (key === "delete") remove(job);
              },
            }}
          >
            <Button type="text" size="small" className="pad-none" icon={<MoreOutlined />} />
          </Dropdown>
        </div>
      ),
    },
  ];

  const rows = list.data?.items ?? [];
  const total = list.data?.total ?? 0;

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">任务</h1>
          <p className="page-sub">设置在页面上改，代码里的设置是底稿</p>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={() => list.refresh()} />
          {can(P.jobsCreate) && (
            <Button type="primary" icon={<PlusOutlined />} onClick={() => update({ create: "1", app: app || null })}>
              新建任务
            </Button>
          )}
        </div>
      </div>

      {list.error && (
        <Alert
          className="notice"
          type="error"
          showIcon
          message={errorMessage(list.error, "任务列表没取到")}
          action={
            <Button size="small" onClick={() => list.refresh()}>
              重试
            </Button>
          }
        />
      )}

      <div className="list-card">
        <div className="toolbar">
          <Select
            allowClear
            variant="outlined"
            placeholder="全部应用"
            style={{ width: 168 }}
            value={app || undefined}
            onChange={(v) => update({ app: v ?? null, page: null })}
            options={(apps.data ?? []).map((a) => ({ value: a.app, label: a.app }))}
          />
          <Input.Search allowClear placeholder="搜名称、标题、应用" style={{ width: 220 }} value={keywordInput} onChange={(e) => setKeywordInput(e.target.value)} />
          <Segmented
            value={enabledFilter}
            onChange={(v) => update({ enabled: v as string, page: null })}
            options={[
              { label: "全部", value: "all" },
              { label: "启用", value: "on" },
              { label: "停用", value: "off" },
            ]}
          />
          <span className="toolbar-spacer" />
          <span className="toolbar-count">共 {total} 个任务</span>
        </div>

        <Table<JobView>
          rowKey="id"
          size="middle"
          tableLayout="fixed"
          scroll={{ x: TABLE_WIDTH }}
          columns={columns}
          dataSource={rows}
          loading={list.loading}
          pagination={{
            current: page,
            pageSize,
            total,
            showSizeChanger: true,
            pageSizeOptions: [10, 20, 50],
            onChange: (p, ps) => update({ page: p === 1 ? null : p, pageSize: ps === 10 ? null : ps }),
          }}
          locale={{
            emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={app || keyword ? "没有符合条件的任务" : "还没有任务"} />,
          }}
        />
      </div>

      <CreateJobModal
        open={createOpen}
        defaults={{ app, name: createName === "1" ? "" : createName }}
        onClose={() => update({ create: null })}
        onCreated={() => {
          list.refresh();
          apps.refresh();
        }}
      />
      <JobDrawer
        job={editing}
        onClose={() => setEditing(null)}
        onSaved={() => {
          list.refresh();
          apps.refresh();
        }}
      />
      <RunJobModal job={running} onClose={() => setRunning(null)} />
    </div>
  );
}
