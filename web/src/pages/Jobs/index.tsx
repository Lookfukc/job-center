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
import { PAGE_SIZE, PAGE_SIZE_OPTIONS } from "@/utils/paging";
import { P } from "@/perms";
import { BLOCK_STRATEGIES, ROUTE_STRATEGIES, type JobView } from "@/types";
import { CreateJobModal, JobDrawer, RunJobModal } from "./forms";

const BLOCK_LABEL = Object.fromEntries(BLOCK_STRATEGIES.map((b) => [b.value, b.label]));
const ROUTE_LABEL = Object.fromEntries(ROUTE_STRATEGIES.map((r) => [r.value, r.label]));
// 各列宽度之和：窗口窄于该值时表格横向滚动，不压缩列宽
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
  const pageSize = Number(params.get("pageSize")) || PAGE_SIZE;
  const createOpen = params.has("create");
  const createName = params.get("create") || "";

  // 筛选条件保存在地址栏中，刷新、后退和从其他页面带条件跳转时均能保留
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
      message.error(errorMessage(e, "修改失败"));
    } finally {
      setToggling(null);
    }
  };

  // 列表接口不返回 changed，恢复前先读取任务详情；没有在控制台修改过的设置时不弹确认框
  const revert = async (job: JobView) => {
    let detail: JobView;
    try {
      detail = await jobsApi.get(job.id);
    } catch (e) {
      message.error(errorMessage(e, "任务详情加载失败"));
      return;
    }
    if (!(detail.changed ?? []).length) {
      message.info("没有在控制台修改过的设置");
      return;
    }
    modal.confirm({
      title: "确认恢复代码中的设置？",
      content: `${job.title || job.name} 在控制台修改的设置和上游依赖将全部恢复为代码中的值。`,
      okText: "恢复",
      cancelText: "取消",
      onOk: async () => {
        try {
          await jobsApi.revert(job.id);
          message.success("已恢复");
          list.refresh();
        } catch (e) {
          message.error(errorMessage(e, "恢复失败"));
        }
      },
    });
  };

  const remove = (job: JobView) =>
    modal.confirm({
      title: "确认删除该任务？",
      content: (
        <>
          <span className="mono">{job.app}</span> / <span className="mono">{job.name}</span> 的设置将被删除，执行记录保留。
          {job.fromCode && " 执行器下次心跳时会重新上报该任务。"}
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
          message.error(errorMessage(e, "删除失败"));
        }
      },
    });

  const runDisabled = (job: JobView) => (!job.enabled ? "任务已停用，请先启用" : job.missing ? "代码中已删除该任务" : "");

  // 下次触发的情况，显示在定时表达式下方
  const scheduleNote = (job: JobView) =>
    !job.enabled ? "已停用，不触发" : job.missing ? "代码中已删除，不触发" : job.nextTrigger ? fmtUntil(job.nextTrigger) : "";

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
            {job.missing && <Chip tone="warn">代码中已删除</Chip>}
            <Chip>{job.fromCode ? "自动注册" : "手动注册"}</Chip>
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
            <span className="faint">仅支持手动执行</span>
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
            超时时间 {fmtTimeout(job.timeoutSec)}
            {job.retryCount > 0 ? ` · 失败后重试 ${job.retryCount} 次` : ""}
          </span>
          {(job.upstream?.length ?? 0) > 0 && <span className="cell-sub">依赖 {job.upstream?.length} 个上游任务</span>}
          {(job.unresolved?.length ?? 0) > 0 && (
            <Tooltip
              title={
                <div>
                  {job.unresolved!.map((u) => (
                    <div key={u.name}>
                      {u.name}：{u.reason === "cycle" ? "循环依赖" : "未注册"}
                    </div>
                  ))}
                </div>
              }
            >
              <span className="cell-sub">
                <Chip tone="warn">{job.unresolved!.length} 个上游未生效</Chip>
              </span>
            </Tooltip>
          )}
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
          <span className="faint">暂无执行记录</span>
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
                手动执行
              </Button>
            </Tooltip>
          )}
          {can(P.jobsUpdate) && (
            <Button type="link" size="small" className="pad-none" onClick={() => setEditing(job)}>
              修改
            </Button>
          )}
          <Dropdown
            trigger={["click"]}
            menu={{
              items: [
                { key: "runs", label: "执行记录" },
                ...(can(P.jobsUpdate) ? [{ key: "revert", label: "恢复代码中的设置", disabled: !job.fromCode }] : []),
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
          <p className="page-sub">任务的定时与执行设置，可在控制台修改</p>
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
          message={errorMessage(list.error, "任务列表加载失败")}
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
          <Input.Search allowClear placeholder="搜索名称、标题或应用" style={{ width: 220 }} value={keywordInput} onChange={(e) => setKeywordInput(e.target.value)} />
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
            pageSizeOptions: PAGE_SIZE_OPTIONS,
            onChange: (p, ps) => update({ page: p === 1 ? null : p, pageSize: ps === PAGE_SIZE ? null : ps }),
          }}
          locale={{
            emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={app || keyword ? "暂无符合条件的结果" : "暂无任务"} />,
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
