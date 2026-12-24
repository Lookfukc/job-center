import { useEffect, useMemo } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Button, Empty, Switch, Table, Tag, Tooltip } from "antd";
import type { ColumnsType } from "antd/es/table";
import { ReloadOutlined } from "@ant-design/icons";
import { appsApi } from "@/api";
import { errorMessage } from "@/api/request";
import { Dot } from "@/components/StatusTag";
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

  const apps = useFetch(() => appsApi.list(), [], { interval: 10_000 });
  const list = apps.data ?? NO_APPS;

  // 没选应用、或者选的那个不在了：落到第一个上
  const app = useMemo(() => (list.some((a) => a.app === picked) ? picked : list[0]?.app ?? ""), [list, picked]);
  useEffect(() => {
    if (app && app !== picked) patch({ app });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [app, picked]);

  const instances = useFetch(() => (app ? appsApi.instances({ app, live: liveOnly }) : Promise.resolve([])), [app, liveOnly], {
    interval: 10_000,
  });
  const reported = useFetch(() => (app ? appsApi.reported(app) : Promise.resolve([])), [app], { interval: 15_000 });

  const instanceColumns: ColumnsType<InstanceView> = [
    {
      title: "实例",
      dataIndex: "address",
      width: 240,
      render: (_, r) => (
        <div className="stack-sm">
          <span className="mono">{r.address}</span>
          <span className="muted">
            {r.name}
            {r.version && ` · v${r.version}`}
          </span>
        </div>
      ),
    },
    {
      title: "任务",
      dataIndex: "jobs",
      width: 90,
      align: "right",
      render: (n: number) => <span className="num">{n}</span>,
    },
    {
      title: "状态",
      dataIndex: "live",
      width: 210,
      render: (_, r) => (
        <Tooltip title={`最近心跳 ${fmtTime(r.lastBeat)}`}>
          <span className="beat">
            {r.live ? <Dot on>在线</Dot> : <Dot on={false}>离线</Dot>}
            <span className="muted">{r.live ? fmtAgo(r.lastBeat) : `最后 ${fmtAgo(r.lastBeat)}`}</span>
          </span>
        </Tooltip>
      ),
    },
    {
      title: "首次注册",
      dataIndex: "registered",
      width: 170,
      render: (v: string | null) => <span className="num">{fmtTime(v)}</span>,
    },
    {
      title: "执行记录",
      key: "runs",
      width: 100,
      render: (_, r) => (
        <Link className="row-link" to={`/runs?app=${encodeURIComponent(r.app)}&page=1`}>
          查看
        </Link>
      ),
    },
  ];

  const jobColumns: ColumnsType<ReportedJob> = [
    {
      title: "任务",
      dataIndex: "name",
      render: (_, j) => (
        <div className="stack-sm">
          {j.registered && j.jobId ? (
            <Link className="row-link" to={`/jobs?app=${encodeURIComponent(app)}&keyword=${encodeURIComponent(j.name)}`}>
              <span className="mono">{j.name}</span>
            </Link>
          ) : (
            <span className="mono">{j.name}</span>
          )}
          <span className="muted">{j.title || "没有标题"}</span>
        </div>
      ),
    },
    {
      title: "定时",
      dataIndex: "cron",
      width: 180,
      render: (v?: string) => (v ? <span className="mono">{v}</span> : <span className="faint">只能手动执行</span>),
    },
    {
      title: "来自",
      dataIndex: "from",
      width: 110,
      align: "right",
      render: (v: string[]) => <span className="muted">{v?.length ?? 0} 个实例</span>,
    },
    {
      title: "建档",
      key: "registered",
      width: 120,
      render: (_, j) =>
        j.registered ? (
          <Tag bordered={false} color="success">
            已建档
          </Tag>
        ) : (
          <Button
            size="small"
            type="primary"
            ghost
            onClick={() => navigate(`/jobs?app=${encodeURIComponent(app)}&create=${encodeURIComponent(j.name)}`)}
          >
            创建
          </Button>
        ),
    },
  ];

  const unregistered = (reported.data ?? []).filter((j) => !j.registered).length;

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h2 className="page-title">执行器</h2>
          <div className="page-sub">接入进来的应用、它们的实例，以及代码里上报上来的任务</div>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={() => (apps.refresh(), instances.refresh(), reported.refresh())}>
            刷新
          </Button>
        </div>
      </div>

      <div className="grid-2 grid-side">
        <section className="panel">
          <div className="panel-head">
            <h3 className="panel-title">应用</h3>
            <div className="panel-extra muted">{list.length} 个</div>
          </div>
          <div className="app-list">
            {apps.error && !apps.loading && <div className="pad">{errorMessage(apps.error, "应用没取到")}</div>}
            {!apps.loading && list.length === 0 && (
              <div className="pad">
                <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有应用接进来。执行器第一次心跳之后会出现在这里。" />
              </div>
            )}
            {list.map((a: AppView) => (
              <button key={a.app} className={`app-row ${a.app === app ? "is-active" : ""}`} onClick={() => patch({ app: a.app, page: null })}>
                <div className="rows-main">
                  <b>
                    <span className="mono">{a.app}</span>
                  </b>
                  <span>
                    在线 {a.instances} 个实例 · 上报 {a.reported} 个任务
                  </span>
                </div>
                <div className="app-badges">
                  {a.reported > a.registered && (
                    <Tooltip title={`有 ${a.reported - a.registered} 个上报上来的任务还没建档`}>
                      <Tag bordered={false} color="warning">
                        {a.reported - a.registered} 没建档
                      </Tag>
                    </Tooltip>
                  )}
                  {a.instances === 0 && (
                    <Tooltip title="最近没有收到心跳">
                      <Tag bordered={false}>不在线</Tag>
                    </Tooltip>
                  )}
                </div>
              </button>
            ))}
          </div>
        </section>

        <div className="col-stack">
          <section className="panel">
            <div className="panel-head">
              <h3 className="panel-title">
                实例
                {app && <span className="panel-sub">{app}</span>}
              </h3>
              <div className="panel-extra">
                <span className="toolbar-label">只看在线</span>
                <Switch size="small" checked={liveOnly} onChange={(v) => patch({ live: v ? "1" : null })} />
              </div>
            </div>
            <Table<InstanceView>
              className="table-noborder"
              rowKey="address"
              size="middle"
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
                {app && (
                  <Link to={`/jobs?app=${encodeURIComponent(app)}`}>
                    看这个应用的任务
                  </Link>
                )}
              </div>
            </div>
            <Table<ReportedJob>
              className="table-noborder"
              rowKey="name"
              size="middle"
              loading={reported.loading}
              dataSource={reported.data ?? []}
              columns={jobColumns}
              pagination={{ defaultPageSize: 10, showSizeChanger: true, pageSizeOptions: [10, 20, 50], showTotal: (n) => `共 ${n} 个` }}
              locale={{ emptyText: "在线的实例没有上报任务" }}
            />
          </section>
        </div>
      </div>
    </div>
  );
}
