import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { App as AntdApp, Button, Empty, Popconfirm, Switch, Table, Tooltip } from "antd";
import type { ColumnsType } from "antd/es/table";
import { ClearOutlined, ReloadOutlined } from "@ant-design/icons";
import { appsApi } from "@/api";
import { useCan } from "@/hooks/useCan";
import { P } from "@/perms";
import { errorMessage } from "@/api/request";
import { Chip, Dot } from "@/components/StatusTag";
import { useClock } from "@/hooks/useClock";
import { useFetch } from "@/hooks/useFetch";
import { useQueryState } from "@/hooks/useQueryState";
import { fmtAgo, fmtTime } from "@/utils/format";
import type { AppView, InstanceView, ReportedJob } from "@/types";

// 还没取到应用清单时用它，地址不变，省得依赖它的 useMemo 每次都重算
const NO_APPS: AppView[] = [];

export default function Executors() {
  const navigate = useNavigate();
  const [params, patch] = useQueryState();
  const picked = params.get("app") ?? "";
  const liveOnly = params.get("live") === "1";
  useClock(10_000);
  const { message } = AntdApp.useApp();
  const { can, isAdmin } = useCan();
  const [busy, setBusy] = useState(false);

  const apps = useFetch(() => appsApi.list(), [], { interval: 10_000 });
  const list = apps.data ?? NO_APPS;

  // 没选应用、或者选的那个不在了：落到第一个上
  const app = useMemo(() => (list.some((a) => a.app === picked) ? picked : (list[0]?.app ?? "")), [list, picked]);
  useEffect(() => {
    if (app && app !== picked) patch({ app });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [app, picked]);

  // 只看在线时才带 live 参数：不带是全部，带了 false 会被当成「只看离线的」
  const instances = useFetch(() => (app ? appsApi.instances(liveOnly ? { app, live: true } : { app }) : Promise.resolve([])), [app, liveOnly], {
    interval: 10_000,
  });
  const reported = useFetch(() => (app ? appsApi.reported(app) : Promise.resolve([])), [app], { interval: 15_000 });

  const refreshAll = () => (apps.refresh(), instances.refresh(), reported.refresh());

  // 移除一个离线的实例：只删掉它的登记，任务档案和执行记录不动
  const removeOne = async (r: InstanceView) => {
    setBusy(true);
    try {
      await appsApi.removeInstance(r.app, r.address);
      message.success(`已移除 ${r.address}`);
      refreshAll();
    } catch (e) {
      message.error(errorMessage(e, "没移除掉"));
    } finally {
      setBusy(false);
    }
  };

  // 一次清掉这个应用所有离线的实例：执行器换地址重启之后，旧地址会一直留着
  const cleanup = async () => {
    setBusy(true);
    try {
      const { removed } = await appsApi.cleanupInstances(app);
      message.success(removed > 0 ? `移除了 ${removed} 个离线的实例` : "没有离线的实例要清理");
      refreshAll();
    } catch (e) {
      message.error(errorMessage(e, "没清理成"));
    } finally {
      setBusy(false);
    }
  };

  const instanceColumns: ColumnsType<InstanceView> = [
    {
      title: "实例",
      dataIndex: "address",
      width: 300,
      render: (_, r) => (
        <div className="cell-2">
          <span className="mono ellipsis">{r.address}</span>
          <span className="cell-sub">
            {r.name}
            {r.version ? ` · v${r.version}` : ""}
          </span>
        </div>
      ),
    },
    {
      title: "任务",
      dataIndex: "jobs",
      width: 72,
      render: (n: number) => <span className="num">{n}</span>,
    },
    {
      title: "状态",
      dataIndex: "live",
      width: 200,
      render: (_, r) => (
        <Tooltip title={`最近心跳 ${fmtTime(r.lastBeat)}`}>
          <span className="cell-inline">
            {r.live ? <Dot on>在线</Dot> : <Dot on={false} tone="warn">离线</Dot>}
            <span className="cell-note">{r.live ? fmtAgo(r.lastBeat) : `最后 ${fmtAgo(r.lastBeat)}`}</span>
          </span>
        </Tooltip>
      ),
    },
    {
      title: "首次注册",
      dataIndex: "registered",
      width: 190,
      render: (v: string | null) => <span className="num">{fmtTime(v)}</span>,
    },
    {
      title: "执行记录",
      key: "runs",
      width: 96,
      render: (_, r) => (
        <Link to={`/runs?app=${encodeURIComponent(r.app)}`} className="nowrap">
          查看
        </Link>
      ),
    },
    {
      title: "操作",
      key: "remove",
      width: 96,
      render: (_, r) =>
        !can(P.executorsCleanup) ? null : r.live ? (
          <Tooltip title="在线的实例移不掉：它下一次心跳又会回来。要移除，先停掉这个执行器">
            <span className="faint">—</span>
          </Tooltip>
        ) : (
          <Popconfirm
            title="移除这个实例？"
            description="只删掉它的登记，任务和执行记录不受影响，执行器还在跑的话，下一次心跳会重新出现"
            okText="移除"
            okButtonProps={{ danger: true }}
            cancelText="取消"
            onConfirm={() => removeOne(r)}
          >
            <Button type="link" size="small" danger>
              移除
            </Button>
          </Popconfirm>
        ),
    },
  ];

  const jobColumns: ColumnsType<ReportedJob> = [
    {
      title: "任务",
      dataIndex: "name",
      width: 320,
      render: (_, j) => (
        <div className="cell-2">
          {j.registered && j.jobId ? (
            <Link className="table-link" to={`/jobs?app=${encodeURIComponent(app)}&keyword=${encodeURIComponent(j.name)}`}>
              <span className="cell-title mono">{j.name}</span>
            </Link>
          ) : (
            <span className="cell-title mono">{j.name}</span>
          )}
          <span className="cell-sub">{j.title || "没有标题"}</span>
        </div>
      ),
    },
    {
      title: "定时",
      dataIndex: "cron",
      width: 200,
      render: (v?: string) => (v ? <span className="mono ellipsis" title={v}>{v}</span> : <span className="faint">只能手动执行</span>),
    },
    {
      title: "来自",
      dataIndex: "from",
      width: 120,
      align: "right",
      render: (v: string[]) => <span className="cell-note">{v?.length ?? 0} 个实例</span>,
    },
    {
      title: "建档",
      key: "registered",
      width: 100,
      render: (_, j) =>
        j.registered ? (
          <Chip tone="ok">已建档</Chip>
        ) : (
          <Button size="small" type="primary" ghost onClick={() => navigate(`/jobs?app=${encodeURIComponent(app)}&create=${encodeURIComponent(j.name)}`)}>
            创建
          </Button>
        ),
    },
  ];

  const unregistered = (reported.data ?? []).filter((j) => !j.registered).length;
  const instanceCount = instances.data?.length ?? 0;
  const offline = (instances.data ?? []).filter((i) => !i.live).length;

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">执行器</h1>
          <p className="page-sub">接入进来的应用、它们的实例，以及代码里上报上来的任务</p>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={() => (apps.refresh(), instances.refresh(), reported.refresh())}>
            刷新
          </Button>
        </div>
      </div>

      {apps.error && !apps.loading && (
        <section className="panel">
          <div className="panel-body state-box">
            <h3>应用没取到</h3>
            <p>{errorMessage(apps.error, "加载失败")}</p>
            <div className="state-actions">
              <Button onClick={() => apps.refresh()}>再试一次</Button>
            </div>
          </div>
        </section>
      )}

      {!apps.loading && list.length === 0 && !apps.error && (
        <section className="panel">
          <div className="panel-body state-box">
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description={isAdmin ? "还没有应用接进来。执行器第一次心跳之后会出现在这里。" : "你能看的应用现在没有执行器实例。执行器报过心跳之后会出现在这里。"}
            />
          </div>
        </section>
      )}

      {list.length > 0 && (
        <div className="exec-layout">
          <div className="app-strip" role="tablist" aria-label="应用">
            {list.map((a: AppView) => (
              <button key={a.app} role="tab" aria-selected={a.app === app} className={`app-row ${a.app === app ? "is-active" : ""}`} onClick={() => patch({ app: a.app })}>
                <span className="app-name">
                  <span className="mono">{a.app}</span>
                  {a.instances > 0 ? <Dot on>在线</Dot> : <Dot on={false} tone="warn">离线</Dot>}
                </span>
                <span className="app-meta">
                  {a.instances} 个实例在线 · {a.jobs} 个任务
                </span>
                <span className="app-meta">
                  时区 {a.timezone || "UTC"} · 记录保留 {a.retentionDays} 天{a.autoCreate ? " · 自动建档" : ""}
                </span>
                {a.reported > a.registered && (
                  <span className="app-badges">
                    <Tooltip title={`有 ${a.reported - a.registered} 个上报上来的任务还没建档`}>
                      <Chip tone="warn">{a.reported - a.registered} 个没建档</Chip>
                    </Tooltip>
                  </span>
                )}
              </button>
            ))}
          </div>

          <div className="col-stack">
            <section className="panel">
              <div className="panel-head">
                <h3 className="panel-title">
                  实例<span className="panel-sub">{instanceCount} 个</span>
                </h3>
                <div className="panel-extra">
                  {can(P.executorsCleanup) && !liveOnly && offline > 0 && (
                    <Popconfirm
                      title={`移除 ${offline} 个离线的实例？`}
                      description="只删掉它们的登记，任务和执行记录不受影响"
                      okText="移除"
                      okButtonProps={{ danger: true }}
                      cancelText="取消"
                      onConfirm={cleanup}
                    >
                      <Button size="small" icon={<ClearOutlined />} loading={busy}>
                        清理离线
                      </Button>
                    </Popconfirm>
                  )}
                  <span className="toolbar-label">只看在线</span>
                  <Switch size="small" checked={liveOnly} onChange={(v) => patch({ live: v ? "1" : null })} />
                </div>
              </div>
              <Table<InstanceView>
                className="table-noborder"
                rowKey="address"
                size="middle"
                tableLayout="fixed"
                scroll={{ x: 960 }}
                loading={instances.loading}
                dataSource={instances.data ?? []}
                columns={instanceColumns}
                pagination={{ defaultPageSize: 10, showSizeChanger: true, pageSizeOptions: [10, 20, 50], showTotal: (n) => `共 ${n} 个` }}
                locale={{ emptyText: liveOnly ? "这个应用现在没有在线的实例" : "这个应用还没有实例报过心跳" }}
              />
            </section>

            <section className="panel">
              <div className="panel-head">
                <h3 className="panel-title">
                  上报的任务
                  {unregistered > 0 && <span className="panel-sub">{unregistered} 个还没建档</span>}
                </h3>
                <div className="panel-extra">
                  <Link to={`/jobs?app=${encodeURIComponent(app)}`}>看这个应用的任务</Link>
                </div>
              </div>
              <Table<ReportedJob>
                className="table-noborder"
                rowKey="name"
                size="middle"
                tableLayout="fixed"
                scroll={{ x: 760 }}
                loading={reported.loading}
                dataSource={reported.data ?? []}
                columns={jobColumns}
                pagination={{ defaultPageSize: 10, showSizeChanger: true, pageSizeOptions: [10, 20, 50], showTotal: (n) => `共 ${n} 个` }}
                locale={{ emptyText: "在线的实例没有上报任务" }}
              />
            </section>
          </div>
        </div>
      )}
    </div>
  );
}
