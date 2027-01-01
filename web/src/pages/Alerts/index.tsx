import { useEffect, useState, type Key } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { Alert, App as AntdApp, Button, DatePicker, Descriptions, Drawer, Empty, Select, Switch, Table, Tooltip, type TableColumnsType } from "antd";
import { ReloadOutlined, SettingOutlined } from "@ant-design/icons";
import dayjs, { type Dayjs } from "dayjs";
import { alertsApi, type AlertEventParams } from "@/api";
import { errorMessage } from "@/api/request";
import { Chip, type Tone } from "@/components/StatusTag";
import { useCan } from "@/hooks/useCan";
import { useFetch } from "@/hooks/useFetch";
import { fmtTime } from "@/utils/format";
import { PAGE_SIZE, PAGE_SIZE_OPTIONS } from "@/utils/paging";
import type { AlertEvent } from "@/types";
import { P } from "@/perms";

const KINDS = [
  { value: "fail", label: "任务失败" },
  { value: "recover", label: "任务恢复" },
  { value: "offline", label: "执行器离线" },
  { value: "online", label: "执行器恢复在线" },
];
const STATUSES = [
  { value: "sent", label: "已发送" },
  { value: "failed", label: "发送失败" },
  { value: "pending", label: "待发送" },
];
const KIND_LABEL: Record<string, string> = Object.fromEntries(KINDS.map((k) => [k.value, k.label]));
const STATUS_LABEL: Record<string, string> = Object.fromEntries(STATUSES.map((s) => [s.value, s.label]));
const TONE: Record<string, Tone> = { fail: "err", recover: "ok", offline: "warn", online: "info", sent: "ok", failed: "err", pending: "info" };

// 各列宽度之和：窗口窄于该值时表格横向滚动，不压缩列宽
const TABLE_WIDTH = 1076;
// 选择列的宽度，与 antd 的默认值一致；选择状态下表格的最小宽度相应增加
const SELECT_WIDTH = 32;
// 地址栏中的 to 是不包含在范围内的终点（次日 00:00）：恰为 00:00 时，选择器中最后一天按前一天计算
const lastDay = (to: Dayjs) => (to.isSame(to.startOf("day")) ? to.subtract(1, "millisecond") : to);
// 日期选择器的快捷范围（渲染时按当前时间计算）
const presets = () => [
  { label: "今天", value: [dayjs().startOf("day"), dayjs()] as [Dayjs, Dayjs] },
  { label: "近 7 天", value: [dayjs().subtract(6, "day").startOf("day"), dayjs()] as [Dayjs, Dayjs] },
  { label: "近 30 天", value: [dayjs().subtract(29, "day").startOf("day"), dayjs()] as [Dayjs, Dayjs] },
];

/** 正文有多行时，在表格中合并为一行显示 */
const oneLine = (text: string) => text.split("\n").filter(Boolean).join(" · ");

export default function Alerts() {
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const status = params.get("status") ?? "";
  const kind = params.get("kind") ?? "";
  // 时间范围：事件发生时刻位于两天之间（按天选择，包含首尾）
  const from = params.get("from") ?? "";
  const to = params.get("to") ?? "";
  const page = Number(params.get("page")) || 1;
  const pageSize = Number(params.get("pageSize")) || PAGE_SIZE;
  const auto = params.get("auto") !== "0";
  const { message, modal } = AntdApp.useApp();
  const { can } = useCan();

  const update = (patch: Record<string, string | number | null>) => {
    const next = new URLSearchParams(params);
    Object.entries(patch).forEach(([k, v]) => {
      if (v === null || v === "" || v === "__all__") next.delete(k);
      else next.set(k, String(v));
    });
    setParams(next);
  };

  const list = useFetch(
    () => alertsApi.events({ status, kind, from, to, page, pageSize }),
    [status, kind, from, to, page, pageSize],
    { interval: auto ? 5000 : 0 },
  );
  const rows = list.data?.items ?? [];
  const total = list.data?.total ?? 0;
  // 当前页存在待发送记录时才自动刷新
  const hasPending = rows.some((e) => e.status === "pending");
  const filtered = !!(status || kind || from || to);
  // 选择状态：点击「删除」后显示复选框；selected 为已选记录的 ID
  const [selecting, setSelecting] = useState(false);
  const [selected, setSelected] = useState<Key[]>([]);
  // 详情抽屉显示的记录；列表自动刷新后同一编号的记录有变化时，抽屉里跟着变
  const [current, setCurrent] = useState<AlertEvent | null>(null);
  const shown = current ? (rows.find((e) => e.id === current.id) ?? current) : null;
  // 列表数据变化后去掉已不在当前页中的选中项；自动刷新不影响仍在当前页中的选中项
  useEffect(() => {
    const items = list.data?.items;
    setSelected((keys) => {
      if (!keys.length || !items) return keys;
      const next = keys.filter((k) => items.some((e) => e.id === k));
      return next.length === keys.length ? keys : next;
    });
  }, [list.data]);

  const columns: TableColumnsType<AlertEvent> = [
    {
      title: "时间",
      dataIndex: "created",
      width: 168,
      render: (v: string | null) => <span className="num nowrap">{fmtTime(v)}</span>,
    },
    {
      title: "类型",
      dataIndex: "kind",
      width: 104,
      render: (k: string) => <Chip tone={TONE[k]}>{KIND_LABEL[k] ?? k}</Chip>,
    },
    {
      // 普通用户只看得到被授权应用的告警；升级前补不上所属应用的旧记录显示为 —
      title: "应用",
      dataIndex: "app",
      width: 120,
      ellipsis: true,
      render: (v: string | undefined) => (v ? <span className="mono ellipsis">{v}</span> : <span className="cell-sub">—</span>),
    },
    {
      // 标题一行、正文一行；完整正文在鼠标悬停时显示
      title: "内容",
      key: "title",
      render: (_, e) => (
        <Tooltip title={<span className="break">{e.text}</span>} placement="topLeft">
          <div className="cell-2">
            <span className="cell-main ellipsis">{e.title}</span>
            <span className="cell-sub ellipsis">{oneLine(e.text)}</span>
          </div>
        </Tooltip>
      ),
    },
    {
      title: "状态",
      dataIndex: "status",
      width: 110,
      render: (s: string) => <Chip tone={TONE[s]}>{STATUS_LABEL[s] ?? s}</Chip>,
    },
    {
      title: "操作",
      key: "actions",
      width: 64,
      render: (_, e) => (
        <Button type="link" size="small" onClick={(ev) => { ev.stopPropagation(); setCurrent(e); }}>
          详情
        </Button>
      ),
    },
  ];

  // 当前筛选条件的文字描述，显示在「清空」的确认框中
  const conditions = () => {
    const out: string[] = [];
    if (kind) out.push(`类型：${KIND_LABEL[kind] ?? kind}`);
    if (status) out.push(`状态：${STATUS_LABEL[status] ?? status}`);
    const since = from ? dayjs(from).format("YYYY-MM-DD") : "";
    const until = to ? lastDay(dayjs(to)).format("YYYY-MM-DD") : "";
    if (since || until) out.push(`时间：${since || "不限"} 至 ${until || "不限"}`);
    return out;
  };

  // 「清空」接口的筛选参数：只包含已设置的条件，不含分页
  const filterParams = (): AlertEventParams =>
    Object.fromEntries(Object.entries({ status, kind, from, to }).filter(([, v]) => v));

  const cancelSelect = () => {
    setSelecting(false);
    setSelected([]);
  };

  const removeSelected = () => {
    const ids = selected.map(Number);
    modal.confirm({
      title: `确认删除选中的 ${ids.length} 条告警记录？`,
      content: "删除后无法恢复。",
      okText: "删除",
      okButtonProps: { danger: true },
      cancelText: "取消",
      onOk: async () => {
        try {
          const res = await alertsApi.deleteEvents(ids);
          message.success(`已删除 ${res.deleted} 条`);
          cancelSelect();
          // 当前页的记录全部删除后回到上一页，其余情况刷新当前页
          if (ids.length >= rows.length && page > 1) update({ page: page - 1 === 1 ? null : page - 1 });
          else list.refresh();
        } catch (e) {
          message.error(errorMessage(e, "删除失败"));
        }
      },
    });
  };

  const clearAll = () => {
    const conds = conditions();
    modal.confirm({
      title: "确认清空告警记录？",
      content: (
        <>
          <div>
            {conds.length
              ? "将删除符合以下筛选条件的全部告警记录，删除后无法恢复。"
              : "当前未设置筛选条件，将删除全部告警记录，删除后无法恢复。"}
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
      okButtonProps: { danger: true },
      cancelText: "取消",
      onOk: async () => {
        try {
          const res = await alertsApi.clearEvents(filterParams());
          message.success(`已删除 ${res.deleted} 条`);
          // 记录数减少后回到第一页；未删除任何记录时刷新当前页
          if (res.deleted > 0 && page > 1) update({ page: null });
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
          <h1 className="page-title">告警记录</h1>
          <p className="page-sub">任务失败、任务恢复、执行器离线时发送的每条通知，保留 30 天</p>
        </div>
        <div className="page-actions">
          <Button icon={<SettingOutlined />} onClick={() => navigate("/alert-settings")}>
            告警设置
          </Button>
          <Button icon={<ReloadOutlined />} onClick={() => list.refresh()} />
        </div>
      </div>

      {list.error && (
        <Alert
          className="notice"
          type="error"
          showIcon
          message={errorMessage(list.error, "告警记录加载失败")}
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
            placeholder="全部类型"
            style={{ width: 136 }}
            value={kind || undefined}
            onChange={(v) => update({ kind: v ?? null, page: null })}
            options={KINDS}
          />
          <Select
            allowClear
            variant="outlined"
            placeholder="全部状态"
            style={{ width: 136 }}
            value={status || undefined}
            onChange={(v) => update({ status: v ?? null, page: null })}
            options={STATUSES}
          />
          <DatePicker.RangePicker
            allowClear
            variant="outlined"
            placeholder={["开始时间", "结束时间"]}
            presets={presets()}
            value={from && to ? [dayjs(from), lastDay(dayjs(to))] : null}
            onChange={(v) =>
              update({
                from: v?.[0] ? v[0].startOf("day").toISOString() : null,
                to: v?.[1] ? v[1].endOf("day").toISOString() : null,
                page: null,
              })
            }
          />
          <span className="toolbar-sep" />
          <span className="toolbar-label">自动刷新</span>
          <Switch size="small" checked={auto} onChange={(v) => update({ auto: v ? null : "0" })} />
          <span className="toolbar-spacer" />
          <span className="toolbar-count">
            共 {total} 条{auto && hasPending ? " · 存在待发送记录，每 5 秒刷新" : ""}
          </span>
          {can(P.alertsDelete) &&
            (selecting ? (
              // 筛选栏换行时「已选 N 项」与按钮不拆开
              <div className="filter">
                <span className="toolbar-sep" />
                <span className="toolbar-label">已选 {selected.length} 项</span>
                <Button type="primary" danger disabled={!selected.length} onClick={removeSelected}>
                  删除所选
                </Button>
                <Button onClick={cancelSelect}>取消</Button>
              </div>
            ) : (
              <div className="filter">
                <span className="toolbar-sep" />
                <Button disabled={!rows.length} onClick={() => setSelecting(true)}>
                  删除
                </Button>
                <Button disabled={!total} onClick={clearAll}>
                  清空
                </Button>
              </div>
            ))}
        </div>

        <Table<AlertEvent>
          rowKey="id"
          size="middle"
          tableLayout="fixed"
          scroll={{ x: TABLE_WIDTH + (selecting ? SELECT_WIDTH : 0) }}
          rowSelection={
            selecting
              ? {
                  selectedRowKeys: selected,
                  columnWidth: SELECT_WIDTH,
                  onChange: (keys) => setSelected(keys),
                }
              : undefined
          }
          columns={columns}
          dataSource={rows}
          loading={list.loading}
          // 选择状态下点一行不打开详情：勾选用第一列的复选框
          onRow={(e) => (selecting ? {} : { onClick: () => setCurrent(e), style: { cursor: "pointer" } })}
          pagination={{
            current: page,
            pageSize,
            total,
            showSizeChanger: true,
            pageSizeOptions: PAGE_SIZE_OPTIONS,
            onChange: (p, ps) => update({ page: p === 1 ? null : p, pageSize: ps === PAGE_SIZE ? null : ps }),
          }}
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={filtered ? "暂无符合条件的结果" : "暂无告警记录"} /> }}
        />
      </div>

      <Drawer title="告警详情" width={600} open={!!shown} onClose={() => setCurrent(null)}>
        {shown && (
          <>
            <Descriptions
              bordered
              size="small"
              column={1}
              labelStyle={{ width: 120 }}
              items={[
                { key: "id", label: "编号", children: shown.id },
                { key: "kind", label: "类型", children: <Chip tone={TONE[shown.kind]}>{KIND_LABEL[shown.kind] ?? shown.kind}</Chip> },
                {
                  key: "app",
                  label: "应用",
                  children: shown.app ? <span className="mono">{shown.app}</span> : <span className="cell-sub">—</span>,
                },
                { key: "created", label: "发生时间", children: fmtTime(shown.created) },
                {
                  key: "status",
                  label: "状态",
                  children: (
                    <span className="cell-inline">
                      <Chip tone={TONE[shown.status]}>{STATUS_LABEL[shown.status] ?? shown.status}</Chip>
                      {shown.status !== "sent" && shown.attempts > 0 && <span className="cell-sub">已尝试 {shown.attempts} 次</span>}
                    </span>
                  ),
                },
                // 发送成功后记录发送时刻；发送失败时同一个时刻是最近一次尝试的时刻
                ...(shown.status !== "pending" && shown.sent
                  ? [{ key: "sent", label: shown.status === "sent" ? "发送时间" : "最近一次尝试", children: fmtTime(shown.sent) }]
                  : []),
              ]}
            />
            <div className="detail-title">内容</div>
            <pre className="detail-pre">{`${shown.title}\n${shown.text}`}</pre>
            {shown.status === "failed" && shown.error && (
              <>
                <div className="detail-title">失败原因</div>
                <pre className="detail-pre">{shown.error}</pre>
              </>
            )}
          </>
        )}
      </Drawer>
    </div>
  );
}
