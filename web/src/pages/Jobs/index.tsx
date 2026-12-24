import { useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { Alert, App, Button, Dropdown, Empty, Input, Segmented, Select, Switch, Table, Tag, Tooltip, type TableColumnsType } from "antd";
import { MoreOutlined, PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import { appsApi, jobsApi } from "@/api";
import { errorMessage } from "@/api/request";
import { RunStatusTag } from "@/components/StatusTag";
import { useClock } from "@/hooks/useClock";
import { useFetch } from "@/hooks/useFetch";
import { fmtAgo, fmtTimeout, fmtUntil } from "@/utils/format";
import { BLOCK_STRATEGIES, ROUTE_STRATEGIES, type JobView } from "@/types";
import { CreateJobModal, JobDrawer, RunJobModal } from "./forms";

const BLOCK_LABEL = Object.fromEntries(BLOCK_STRATEGIES.map((b) => [b.value, b.label]));
const ROUTE_LABEL = Object.fromEntries(ROUTE_STRATEGIES.map((r) => [r.value, r.label]));

export default function Jobs() {
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const { message, modal } = App.useApp();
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

  const columns: TableColumnsType<JobView> = [
    {
      title: "任务",
      dataIndex: "name",
      width: 300,
      render: (_, job) => (
        <div className="stack-sm">
          <div className="ellipsis">
            <span className="strong">{job.title || job.name}</span>
          </div>
          <div className="mono small muted">
            {job.app} / {job.name}
          </div>
          {(job.missing || !job.fromCode || job.changed.length > 0) && (
            <div className="tag-row">
              {job.missing && (
                <Tag bordered={false} color="warning">
                  代码里没有
                </Tag>
              )}
              {!job.fromCode && <Tag bordered={false}>页面创建</Tag>}
              {job.changed.length > 0 && (
                <Tag bordered={false} color="processing">
                  改过 {job.changed.length} 项
                </Tag>
              )}
            </div>
          )}
        </div>
      ),
    },
    {
      title: "定时",
      dataIndex: "cron",
      width: 230,
      render: (_, job) => (
        <div className="stack-sm">
          {job.cron ? <div className="mono small">{job.cron}</div> : <div className="small faint">只能手动执行</div>}
          <div className="small faint">
            {!job.enabled ? "已停用" : job.missing ? "到点也不会跑" : job.nextTrigger ? fmtUntil(job.nextTrigger) : ""}
          </div>
        </div>
      ),
    },
    {
      title: "执行设置",
      dataIndex: "blockStrategy",
      width: 250,
      render: (_, job) => (
        <div className="stack-sm">
          <div className="small">
            {BLOCK_LABEL[job.blockStrategy] ?? job.blockStrategy} · {ROUTE_LABEL[job.routeStrategy] ?? job.routeStrategy}
          </div>
          <div className="small faint">限时 {fmtTimeout(job.timeoutSec)}</div>
          {job.retryCount > 0 && <div className="small faint">失败后重试 {job.retryCount} 次</div>}
        </div>
      ),
    },
    {
      title: "最近一次",
      dataIndex: "lastTrigger",
      width: 160,
      render: (_, job) =>
        job.lastStatus ? (
          <div className="stack-sm">
            <RunStatusTag status={job.lastStatus} />
            <div className="small faint">{job.lastTrigger ? fmtAgo(job.lastTrigger) : ""}</div>
          </div>
        ) : (
          <span className="faint">还没执行过</span>
        ),
    },
    {
      title: "状态",
      dataIndex: "enabled",
      width: 90,
      render: (_, job) => <Switch size="small" checked={job.enabled} loading={toggling === job.id} onChange={(v) => toggle(job, v)} />,
    },
    {
      title: "操作",
      key: "actions",
      width: 170,
      render: (_, job) => (
        <div className="actions" onClick={(e) => e.stopPropagation()}>
          <Tooltip title={runDisabled(job) || ""}>
            <Button type="link" size="small" className="pad-none" disabled={!!runDisabled(job)} onClick={() => setRunning(job)}>
              执行
            </Button>
          </Tooltip>
          <Button type="link" size="small" className="pad-none" onClick={() => setEditing(job)}>
            编辑
          </Button>
          <Dropdown
            trigger={["click"]}
            menu={{
              items: [
                { key: "runs", label: "执行记录" },
                { key: "revert", label: "恢复代码里的设置", disabled: !job.fromCode || job.changed.length === 0 },
                { type: "divider" },
                { key: "delete", label: "删除", danger: true },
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
          <h2 className="page-title">任务</h2>
          <div className="page-sub">设置在页面上改，代码里的设置是底稿</div>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={() => list.refresh()} />
          <Button type="primary" icon={<PlusOutlined />} onClick={() => update({ create: "1", app: app || null })}>
            新建任务
          </Button>
        </div>
      </div>

      <div className="toolbar">
        <Select
          allowClear
          variant="outlined"
          placeholder="全部应用"
          style={{ width: 190 }}
          value={app || undefined}
          onChange={(v) => update({ app: v ?? null, page: null })}
          options={(apps.data ?? []).map((a) => ({ value: a.app, label: a.app }))}
        />
        <Input.Search
          allowClear
          placeholder="搜名称、标题、应用"
          style={{ width: 260 }}
          value={keywordInput}
          onChange={(e) => setKeywordInput(e.target.value)}
        />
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

      {list.error && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 12 }}
          message={errorMessage(list.error, "任务列表没取到")}
          action={
            <Button size="small" onClick={() => list.refresh()}>
              重试
            </Button>
          }
        />
      )}

      <div className="table-card">
        <Table<JobView>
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
            showTotal: (n) => `共 ${n} 个`,
            onChange: (p, ps) => update({ page: p === 1 ? null : p, pageSize: ps === 10 ? null : ps }),
          }}
          onRow={(job) => ({ className: "row-link", onClick: () => navigate(`/runs?jobId=${job.id}`) })}
          locale={{
            emptyText: (
              <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={app || keyword ? "没有符合条件的任务" : "还没有任务"}>
                {!app && !keyword && (
                  <Button type="primary" onClick={() => update({ create: "1" })}>
                    新建任务
                  </Button>
                )}
              </Empty>
            ),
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
