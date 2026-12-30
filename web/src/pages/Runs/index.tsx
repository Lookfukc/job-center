import {useState} from "react";
import {useNavigate, useSearchParams} from "react-router-dom";
import {App as AntdApp, Alert, Button, DatePicker, Empty, Select, Switch, Table, type TableColumnsType, Tag, Tooltip} from "antd";
import {DownloadOutlined, ReloadOutlined} from "@ant-design/icons";
import dayjs from "dayjs";
import {appsApi, jobsApi, runsApi} from "@/api";
import {errorMessage, saveFile} from "@/api/request";
import {KillModal} from "@/components/KillModal";
import {RunStatusTag, TriggerTag} from "@/components/StatusTag";
import {useClock} from "@/hooks/useClock";
import {useFetch} from "@/hooks/useFetch";
import {useCan} from "@/hooks/useCan";
import {fmtShortTime, fmtTime, runElapsed} from "@/utils/format";
import {RUN_STATUSES, type RunView, TRIGGERS} from "@/types";
import {P} from "@/perms";

const ACTIVE = new Set(["queued", "running"]);
// 各列宽度加起来的数：窗口比它窄时表格自己横向滚动，不去挤各列
const TABLE_WIDTH = 1270;
// 地址栏里的 to 是不含在范围内的终点（报表页给的是第二天的 0 点）：正好是 0 点时，选择器里最后一天算前一天
const lastDay = (to: ReturnType<typeof dayjs>) => (to.isSame(to.startOf("day")) ? to.subtract(1, "millisecond") : to);

export default function Runs() {
    const navigate = useNavigate();
    const [params, setParams] = useSearchParams();
    const now = useClock(1000);

    const jobId = params.get("jobId") ?? "";
    const app = params.get("app") ?? "";
    const status = params.get("status") ?? "";
    const trigger = params.get("trigger") ?? "";
    // 时间范围：触发时刻在这两天之间（按天选，两头都算上）。列表按它筛，导出日志也按它
    const from = params.get("from") ?? "";
    const to = params.get("to") ?? "";
    const page = Number(params.get("page")) || 1;
    const pageSize = Number(params.get("pageSize")) || 10;
    const auto = params.get("auto") !== "0";
    const {message} = AntdApp.useApp();
    const {can} = useCan();
    const [exporting, setExporting] = useState(false);

    const update = (patch: Record<string, string | number | null>) => {
        const next = new URLSearchParams(params);
        Object.entries(patch).forEach(([k, v]) => {
            if (v === null || v === "" || v === "__all__") next.delete(k);
            else next.set(k, String(v));
        });
        setParams(next);
    };

    const list = useFetch(
        () => runsApi.list({jobId, app, status, trigger, from, to, page, pageSize}),
        [jobId, app, status, trigger, from, to, page, pageSize],
        {interval: auto ? 5000 : 0},
    );
    const apps = useFetch(() => appsApi.list(), [], {interval: 60_000});
    // 只看某一个任务的执行时，把任务名取来放在标题里
    const job = useFetch(() => (jobId ? jobsApi.get(jobId) : Promise.resolve(null)), [jobId], {});

    const rows = list.data?.items ?? [];
    const total = list.data?.total ?? 0;
    // 这页里还有没跑完的，才需要自动刷新
    const hasActive = rows.some((r) => ACTIVE.has(r.status));
    const [killing, setKilling] = useState<RunView | null>(null);

    const columns: TableColumnsType<RunView> = [
        {
            title: "执行id",
            dataIndex: "id",
            width: 96,
            render: (_, run) => (
                <span className="mono nowrap">{run.id.slice(0, 8)}</span>
            ),
        },
        {
            // 应用名和任务名长了都不折行，省略成…，鼠标放上去看全的
            title: "应用",
            key: "app",
            width: 200,
            render: (_, run) => (
                <Tooltip title={run.app}>
                    <span className="ellipsis muted">{run.app}</span>
                </Tooltip>
            ),
        },
        {
            title: "任务",
            key: "job",
            width: 220,
            render: (_, run) => (
                <Tooltip title={run.jobName}>
                    <span className="ellipsis">{run.jobName}</span>
                </Tooltip>
            ),
        },
        {
            title: "触发",
            dataIndex: "trigger",
            width: 176,
            render: (_, run) => (
                <span className="cell-inline">
                    <TriggerTag trigger={run.trigger}/>
                    {run.attempt > 0 && <span className="cell-note">第 {run.attempt + 1} 次</span>}
                    {(run.shardTotal ?? 0) > 0 && <span className="cell-note">分片 {(run.shardIndex ?? 0) + 1}/{run.shardTotal}</span>}
                </span>
            ),
        },
        {
            // 没跑完的在这一格里就能终止，不用再单开一列
            title: "状态",
            dataIndex: "status",
            width: 150,
            render: (_, run) => (
                <span className="cell-inline">
                    <RunStatusTag status={run.status}/>
                    {ACTIVE.has(run.status) && can(P.runsKill) && (
                        <Button
                            type="link"
                            size="small"
                            danger
                            className="pad-none"
                            onClick={(e) => {
                                e.stopPropagation();
                                setKilling(run);
                            }}
                        >
                            终止
                        </Button>
                    )}
                </span>
            ),
        },
        {
            title: "开始",
            dataIndex: "started",
            width: 120,
            render: (_, run) => (
                <Tooltip title={fmtTime(run.started ?? run.triggered)}>
                    <span className="num nowrap">{fmtShortTime(run.started ?? run.triggered)}</span>
                </Tooltip>
            ),
        },
        {
            title: "耗时",
            key: "elapsed",
            width: 96,
            render: (_, run) => (
                <Tooltip title={run.finished ? undefined : "还在跑，按到现在算"}>
                    <span
                        className={`num nowrap ${run.status === "running" ? "muted" : ""}`}>{runElapsed(run, now)}</span>
                </Tooltip>
            ),
        },
        {
            title: "结果",
            key: "result",
            ellipsis: {showTitle: false},
            render: (_, run) => {
                const text = run.error || run.result || "";
                if (!text) return run.status === "skipped" ? <span className="faint">—</span> : null;
                return (
                    <Tooltip title={<span className="break">{text}</span>} placement="topLeft">
                        <div className={`cell-result ${run.error ? "is-error" : ""}`}>{text.split("\n")[0]}</div>
                    </Tooltip>
                );
            },
        },
    ];

    const jobTitle = job.data ? job.data.title || job.data.name : "";

    // 按现在的筛选条件和时间范围，把执行日志打成一个 zip 下载下来
    const exportLogs = async () => {
        setExporting(true);
        try {
            saveFile(await runsApi.exportLogs({jobId, app, status, trigger, from, to}));
        } catch (e) {
            message.error(errorMessage(e, "日志没导出来"));
        } finally {
            setExporting(false);
        }
    };

    return (
        <div className="page">
            <div className="page-head">
                <div>
                    <h1 className="page-title">{jobId ? <>{jobTitle || "这个任务"} 的执行记录</> : "执行记录"}</h1>
                    <p className="page-sub">每次到点、手动执行、失败重试各记一条</p>
                </div>
                <div className="page-actions">
                    {/*{jobId && <Button onClick={() => update({jobId: null})}>全部执行记录</Button>}*/}
                    {can(P.runsExport) && (
                        <Button icon={<DownloadOutlined/>} loading={exporting} onClick={exportLogs}>导出日志</Button>
                    )}
                    <Button icon={<ReloadOutlined/>} onClick={() => list.refresh()}/>
                </div>
            </div>

            {list.error && (
                <Alert
                    className="notice"
                    type="error"
                    showIcon
                    message={errorMessage(list.error, "执行记录没取到")}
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
                        style={{width: 168}}
                        value={app || undefined}
                        disabled={!!jobId}
                        onChange={(v) => update({app: v ?? null, page: null})}
                        options={(apps.data ?? []).map((a) => ({value: a.app, label: a.app}))}
                    />
                    <Select
                        allowClear
                        variant="outlined"
                        placeholder="全部状态"
                        style={{width: 136}}
                        value={status || undefined}
                        onChange={(v) => update({status: v ?? null, page: null})}
                        options={RUN_STATUSES.map((s) => ({value: s.value, label: s.label}))}
                    />
                    <Select
                        allowClear
                        variant="outlined"
                        placeholder="全部触发"
                        style={{width: 136}}
                        value={trigger || undefined}
                        onChange={(v) => update({trigger: v ?? null, page: null})}
                        options={TRIGGERS.map((t) => ({value: t.value, label: t.label}))}
                    />
                    <DatePicker.RangePicker
                        allowClear
                        variant="outlined"
                        placeholder={["触发时间从", "到"]}
                        value={from && to ? [dayjs(from), lastDay(dayjs(to))] : null}
                        onChange={(v) =>
                            update({
                                from: v?.[0] ? v[0].startOf("day").toISOString() : null,
                                to: v?.[1] ? v[1].endOf("day").toISOString() : null,
                                page: null,
                            })
                        }
                    />
                    <span className="toolbar-sep"/>
                    <span className="toolbar-label">自动刷新</span>
                    <Switch size="small" checked={auto} onChange={(v) => update({auto: v ? null : "0"})}/>
                    <span className="toolbar-spacer"/>
                    <span className="toolbar-count">
            共 {total} 条{auto && hasActive ? " · 有没跑完的，每 5 秒刷新" : ""}
          </span>
                </div>

                <Table<RunView>
                    rowKey="id"
                    size="middle"
                    tableLayout="fixed"
                    scroll={{x: TABLE_WIDTH}}
                    columns={columns}
                    dataSource={rows}
                    loading={list.loading}
                    pagination={{
                        current: page,
                        pageSize,
                        total,
                        showSizeChanger: true,
                        pageSizeOptions: [10, 20, 50],
                        onChange: (p, ps) => update({page: p === 1 ? null : p, pageSize: ps === 10 ? null : ps}),
                    }}
                    onRow={(run) => ({className: "row-link", onClick: () => navigate(`/runs/${run.id}`)})}
                    locale={{
                        emptyText: (
                            <Empty
                                image={Empty.PRESENTED_IMAGE_SIMPLE}
                                description={jobId || app || status || trigger ? "没有符合条件的执行记录" : "还没有执行记录"}
                            />
                        ),
                    }}
                />
            </div>

            <KillModal run={killing} onClose={() => setKilling(null)} onDone={() => list.refresh()}/>
        </div>
    );
}
