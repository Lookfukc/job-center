import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { Alert, Button, DatePicker, Empty, Select, Switch, Table, Tooltip, type TableColumnsType } from "antd";
import { ReloadOutlined, SettingOutlined } from "@ant-design/icons";
import dayjs, { type Dayjs } from "dayjs";
import { alertsApi } from "@/api";
import { errorMessage } from "@/api/request";
import { Chip, type Tone } from "@/components/StatusTag";
import { useFetch } from "@/hooks/useFetch";
import { fmtTime } from "@/utils/format";
import type { AlertEvent } from "@/types";

const KINDS = [
  { value: "fail", label: "任务失败" },
  { value: "recover", label: "任务恢复" },
  { value: "offline", label: "执行器离线" },
  { value: "online", label: "恢复在线" },
];
const STATUSES = [
  { value: "sent", label: "已发送" },
  { value: "failed", label: "发送失败" },
  { value: "pending", label: "待发送" },
];
const KIND_LABEL: Record<string, string> = Object.fromEntries(KINDS.map((k) => [k.value, k.label]));
const STATUS_LABEL: Record<string, string> = Object.fromEntries(STATUSES.map((s) => [s.value, s.label]));
const TONE: Record<string, Tone> = { fail: "err", recover: "ok", offline: "warn", online: "info", sent: "ok", failed: "err", pending: "info" };

// 各列宽度加起来的数：窗口比它窄时表格自己横向滚动，不去挤各列
const TABLE_WIDTH = 892;
// 地址栏里的 to 是不含在范围内的终点（第二天的 0 点）：正好是 0 点时，选择器里最后一天算前一天
const lastDay = (to: Dayjs) => (to.isSame(to.startOf("day")) ? to.subtract(1, "millisecond") : to);
// 选择器右上角的几个快捷范围（渲染的时候现算，按当时的时间）
const presets = () => [
  { label: "今天", value: [dayjs().startOf("day"), dayjs()] as [Dayjs, Dayjs] },
  { label: "近 7 天", value: [dayjs().subtract(6, "day").startOf("day"), dayjs()] as [Dayjs, Dayjs] },
  { label: "近 30 天", value: [dayjs().subtract(29, "day").startOf("day"), dayjs()] as [Dayjs, Dayjs] },
];

/** 正文有好几行，表格里压成一行 */
const oneLine = (text: string) => text.split("\n").filter(Boolean).join(" · ");

export default function Alerts() {
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const status = params.get("status") ?? "";
  const kind = params.get("kind") ?? "";
  // 时间范围：出事的时刻在这两天之间（按天选，两头都算上）
  const from = params.get("from") ?? "";
  const to = params.get("to") ?? "";
  const page = Number(params.get("page")) || 1;
  const pageSize = Number(params.get("pageSize")) || 10;
  const auto = params.get("auto") !== "0";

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
  // 这页里还有待发送的，才需要自动刷新
  const hasPending = rows.some((e) => e.status === "pending");
  const filtered = !!(status || kind || from || to);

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
      // 标题一行、正文一行；完整的正文鼠标放上去看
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
      // 发送失败的：鼠标放上去看原因，和试了几次
      render: (s: string, e) => (
        <Tooltip title={s === "failed" && e.error ? `${e.error}（试了 ${e.attempts} 次）` : undefined}>
          <span>
            <Chip tone={TONE[s]}>{STATUS_LABEL[s] ?? s}</Chip>
          </span>
        </Tooltip>
      ),
    },
  ];

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">告警记录</h1>
          <p className="page-sub">任务失败、任务恢复、执行器掉线时发出去的每一条通知，保留 30 天</p>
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
          message={errorMessage(list.error, "告警记录没取到")}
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
            placeholder={["出事时间从", "到"]}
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
            共 {total} 条{auto && hasPending ? " · 有待发送的，每 5 秒刷新" : ""}
          </span>
        </div>

        <Table<AlertEvent>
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
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={filtered ? "没有符合条件的告警" : "还没有发过告警"} /> }}
        />
      </div>
    </div>
  );
}
