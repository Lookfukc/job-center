import {useEffect, useState, type Key} from "react";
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
import {PAGE_SIZE, PAGE_SIZE_OPTIONS} from "@/utils/paging";
import {RUN_STATUSES, type RunListParams, type RunView, TRIGGERS} from "@/types";
import {P} from "@/perms";

const ACTIVE = new Set(["queued", "running"]);
// 选择列的宽度，与 antd 的默认值一致；选择状态下表格的最小宽度相应增加
const SELECT_WIDTH = 32;
// 各列宽度之和：窗口窄于该值时表格横向滚动，不压缩列宽
const TABLE_WIDTH = 1270;
// 地址栏中的 to 是不包含在范围内的终点（报表页传递的为次日 00:00）：恰为 00:00 时，选择器中最后一天按前一天计算
const lastDay = (to: ReturnType<typeof dayjs>) => (to.isSame(to.startOf("day")) ? to.subtract(1, "millisecond") : to);

export default function Runs() {
    const navigate = useNavigate();
    const [params, setParams] = useSearchParams();
    const now = useClock(1000);

    const jobId = params.get("jobId") ?? "";
    const app = params.get("app") ?? "";
    const status = params.get("status") ?? "";
    const trigger = params.get("trigger") ?? "";
    // 时间范围：触发时刻位于两天之间（按天选择，包含首尾）；列表筛选和日志导出均使用该范围
    const from = params.get("from") ?? "";
    const to = params.get("to") ?? "";
    const page = Number(params.get("page")) || 1;
    const pageSize = Number(params.get("pageSize")) || PAGE_SIZE;
    const auto = params.get("auto") !== "0";
    const {message, modal} = AntdApp.useApp();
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
    // 仅查看某个任务的执行时，读取任务名显示在标题中
    const job = useFetch(() => (jobId ? jobsApi.get(jobId) : Promise.resolve(null)), [jobId], {});

    const rows = list.data?.items ?? [];
    const total = list.data?.total ?? 0;
    // 当前页存在未结束的执行时才自动刷新
    const hasActive = rows.some((r) => ACTIVE.has(r.status));
    const [killing, setKilling] = useState<RunView | null>(null);
    // 选择状态：点击「删除」后显示复选框；selected 为已选执行记录的 ID
    const [selecting, setSelecting] = useState(false);
    const [selected, setSelected] = useState<Key[]>([]);
    // 列表数据变化后去掉已不在当前页中的选中项；自动刷新不影响仍在当前页中的选中项
    useEffect(() => {
        const items = list.data?.items;
        setSelected((keys) => {
            if (!keys.length || !items) return keys;
            const next = keys.filter((k) => items.some((r) => r.id === k));
            return next.length === keys.length ? keys : next;
        });
    }, [list.data]);

    const columns: TableColumnsType<RunView> = [
        {
            title: "执行 ID",
            dataIndex: "id",
            width: 96,
            render: (_, run) => (
                <span className="mono nowrap">{run.id.slice(0, 8)}</span>
            ),
        },
        {
            // 应用名和任务名过长时不换行，显示为省略号，鼠标悬停时显示全文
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
            // 未结束的执行可直接在此列终止，无需单独增加一列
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
            title: "开始时间",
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
                <Tooltip title={run.finished ? undefined : "执行中，按当前时刻计算"}>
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
                // 失败、失联、超时终止都标红；跳过的原因按普通文字显示：跳过不算失败
                const bad = run.error && run.status !== "skipped";
                return (
                    <Tooltip title={<span className="break">{text}</span>} placement="topLeft">
                        <div className={`cell-result ${bad ? "is-error" : ""}`}>{text.split("\n")[0]}</div>
                    </Tooltip>
                );
            },
        },
    ];

    const jobTitle = job.data ? job.data.title || job.data.name : "";

    // 按当前筛选条件和时间范围，将执行日志打包为 zip 下载
    const exportLogs = async () => {
        setExporting(true);
        try {
            saveFile(await runsApi.exportLogs({jobId, app, status, trigger, from, to}));
        } catch (e) {
            message.error(errorMessage(e, "日志导出失败"));
        } finally {
            setExporting(false);
        }
    };

    // 当前筛选条件的文字描述，显示在「清空」的确认框中
    const conditions = () => {
        const out: string[] = [];
        if (jobId) out.push(`任务：${jobTitle || jobId}`);
        if (app) out.push(`应用：${app}`);
        if (status) out.push(`状态：${RUN_STATUSES.find((s) => s.value === status)?.label ?? status}`);
        if (trigger) out.push(`触发：${TRIGGERS.find((t) => t.value === trigger)?.label ?? trigger}`);
        const since = from ? dayjs(from).format("YYYY-MM-DD") : "";
        const until = to ? lastDay(dayjs(to)).format("YYYY-MM-DD") : "";
        if (since || until) out.push(`时间：${since || "不限"} 至 ${until || "不限"}`);
        return out;
    };

    // 「清空」接口的筛选参数：只包含已设置的条件，不含分页
    const filterParams = (): RunListParams =>
        Object.fromEntries(Object.entries({jobId, app, status, trigger, from, to}).filter(([, v]) => v));

    const cancelSelect = () => {
        setSelecting(false);
        setSelected([]);
    };

    const removeSelected = () => {
        const ids = selected.map(String);
        modal.confirm({
            title: `确认删除选中的 ${ids.length} 条执行记录？`,
            content: "删除后无法恢复。",
            okText: "删除",
            okButtonProps: {danger: true},
            cancelText: "取消",
            onOk: async () => {
                try {
                    const res = await runsApi.delete(ids);
                    message.success(`已删除 ${res.deleted} 条`);
                    cancelSelect();
                    // 当前页的记录全部删除后回到上一页，其余情况刷新当前页
                    if (ids.length >= rows.length && page > 1) update({page: page - 1 === 1 ? null : page - 1});
                    else list.refresh();
                } catch (e) {
                    // 被拒绝时（如包含未结束的执行）显示接口返回的说明
                    message.error(errorMessage(e, "删除失败"));
                }
            },
        });
    };

    const clearAll = () => {
        const conds = conditions();
        modal.confirm({
            title: "确认清空执行记录？",
            content: (
                <>
                    <div>
                        {conds.length
                            ? "将删除符合以下筛选条件的全部已结束的执行记录，待执行、执行中的记录保留，删除后无法恢复。"
                            : "当前未设置筛选条件，将删除全部已结束的执行记录，待执行、执行中的记录保留，删除后无法恢复。"}
                    </div>
                    {conds.length > 0 && (
                        <div className="tag-row gap-top">
                            {conds.map((c) => (
                                <span key={c} className="chip">
                                    {c}
                                </span>
                            ))}
                        </div>
                    )}
                </>
            ),
            okText: "清空",
            okButtonProps: {danger: true},
            cancelText: "取消",
            onOk: async () => {
                try {
                    const res = await runsApi.clear(filterParams());
                    message.success(`已删除 ${res.deleted} 条${res.skipped ? `，保留 ${res.skipped} 条未结束的执行` : ""}`);
                    // 记录数减少后回到第一页；未删除任何记录时刷新当前页
                    if (res.deleted > 0 && page > 1) update({page: null});
                    else list.refresh();
                } catch (e) {
                    message.error(errorMessage(e, "清空失败"));
                }
            },
        });
    };

    return (
        <div className="page">
            <div className="page-head">
                <div>
                    <h1 className="page-title">{jobId ? <>{jobTitle || "该任务"}的执行记录</> : "执行记录"}</h1>
                    <p className="page-sub">定时触发、手动执行、失败重试各记录一条</p>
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
                    message={errorMessage(list.error, "执行记录加载失败")}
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
                        placeholder={["开始时间", "结束时间"]}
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
                        共 {total} 条{auto && hasActive ? " · 存在未结束的执行，每 5 秒刷新" : ""}
                    </span>
                    {can(P.runsDelete) &&
                        (selecting ? (
                            // 筛选栏换行时「已选 N 项」与按钮不拆开
                            <div className="filter">
                                <span className="toolbar-sep"/>
                                <span className="toolbar-label">已选 {selected.length} 项</span>
                                <Button type="primary" danger disabled={!selected.length} onClick={removeSelected}>
                                    删除所选
                                </Button>
                                <Button onClick={cancelSelect}>取消</Button>
                            </div>
                        ) : (
                            <div className="filter">
                                <span className="toolbar-sep"/>
                                <Button disabled={!rows.length} onClick={() => setSelecting(true)}>删除</Button>
                                <Button disabled={!total} onClick={clearAll}>清空</Button>
                            </div>
                        ))}
                </div>

                <Table<RunView>
                    rowKey="id"
                    size="middle"
                    tableLayout="fixed"
                    scroll={{x: TABLE_WIDTH + (selecting ? SELECT_WIDTH : 0)}}
                    rowSelection={
                        selecting
                            ? {
                                  selectedRowKeys: selected,
                                  columnWidth: SELECT_WIDTH,
                                  onChange: (keys) => setSelected(keys),
                                  // 点击选择列不进入执行详情
                                  onCell: () => ({onClick: (e) => e.stopPropagation()}),
                                  // 未结束的执行无法删除，不可选择；表头全选时同样跳过
                                  getCheckboxProps: (run) => ({disabled: ACTIVE.has(run.status), title: "未结束的执行无法删除"}),
                              }
                            : undefined
                    }
                    columns={columns}
                    dataSource={rows}
                    loading={list.loading}
                    pagination={{
                        current: page,
                        pageSize,
                        total,
                        showSizeChanger: true,
                        pageSizeOptions: PAGE_SIZE_OPTIONS,
                        onChange: (p, ps) => update({page: p === 1 ? null : p, pageSize: ps === PAGE_SIZE ? null : ps}),
                    }}
                    onRow={(run) =>
                        // 选择状态下点击行不进入执行详情，避免丢失已选项
                        selecting ? {} : {className: "row-link", onClick: () => navigate(`/runs/${run.id}`)}
                    }
                    locale={{
                        emptyText: (
                            <Empty
                                image={Empty.PRESENTED_IMAGE_SIMPLE}
                                description={jobId || app || status || trigger ? "暂无符合条件的结果" : "暂无执行记录"}
                            />
                        ),
                    }}
                />
            </div>

            <KillModal run={killing} onClose={() => setKilling(null)} onDone={() => list.refresh()}/>
        </div>
    );
}
