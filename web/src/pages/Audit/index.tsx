import { Alert, Button, DatePicker, Input, Table, Tooltip } from "antd";
import type { TableColumnsType } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import dayjs, { type Dayjs } from "dayjs";
import { auditApi } from "@/api";
import { errorMessage } from "@/api/request";
import { useFetch } from "@/hooks/useFetch";
import { useQueryState } from "@/hooks/useQueryState";
import { fmtTime } from "@/utils/format";
import type { AuditLog } from "@/types/audit";

const PAGE_SIZE = 20;
// 地址栏里的 to 是不含在范围内的终点：正好是 0 点时，选择器里最后一天算前一天
const lastDay = (to: Dayjs) => (to.isSame(to.startOf("day")) ? to.subtract(1, "millisecond") : to);
const RANGES: Record<string, [Dayjs, Dayjs]> = {
  今天: [dayjs().startOf("day"), dayjs()],
  "近 7 天": [dayjs().subtract(6, "day").startOf("day"), dayjs()],
  "近 30 天": [dayjs().subtract(29, "day").startOf("day"), dayjs()],
};

export default function Audit() {
  const [params, patch] = useQueryState();
  const userName = params.get("userName") ?? "";
  const keyword = params.get("keyword") ?? "";
  const from = params.get("from") ?? "";
  const to = params.get("to") ?? "";
  const page = Number(params.get("page")) || 1;

  const list = useFetch(() => auditApi.list({ userName, keyword, from, to, page, pageSize: PAGE_SIZE }), [userName, keyword, from, to, page]);
  const rows = list.data?.items ?? [];

  const columns: TableColumnsType<AuditLog> = [
    { title: "时间", dataIndex: "createdAt", width: 170, render: (v: string) => <span className="num">{fmtTime(v)}</span> },
    { title: "用户", dataIndex: "userName", width: 140 },
    { title: "做了什么", dataIndex: "action", width: 170, render: (v: string) => <span className="cell-main">{v}</span> },
    {
      title: "对象",
      dataIndex: "detail",
      render: (v: string) =>
        v ? (
          <Tooltip title={v}>
            <span className="ellipsis">{v}</span>
          </Tooltip>
        ) : (
          <span className="cell-note">—</span>
        ),
    },
    { title: "来源地址", dataIndex: "ip", width: 140, render: (v: string) => <span className="num">{v}</span> },
  ];

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">操作记录</h1>
          <p className="page-sub">谁在控制台上做了什么：登录、改任务、执行、终止、改用户、改设置，保留 90 天</p>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={() => list.refresh()} />
        </div>
      </div>

      {list.error && (
        <Alert
          className="notice"
          type="error"
          showIcon
          message={errorMessage(list.error, "操作记录没取到")}
          action={<Button size="small" onClick={() => list.refresh()}>重试</Button>}
        />
      )}

      <div className="list-card">
        <div className="toolbar">
          <span className="toolbar-label">用户</span>
          <Input
            allowClear
            placeholder="用户名"
            defaultValue={userName}
            onPressEnter={(e) => patch({ userName: (e.target as HTMLInputElement).value.trim() || null, page: null })}
            style={{ width: 160 }}
          />
          <span className="toolbar-label">做了什么</span>
          <Input
            allowClear
            placeholder="操作或者对象里的字"
            defaultValue={keyword}
            onPressEnter={(e) => patch({ keyword: (e.target as HTMLInputElement).value.trim() || null, page: null })}
            style={{ width: 220 }}
          />
          <DatePicker.RangePicker
            value={from && to ? [dayjs(from), lastDay(dayjs(to))] : null}
            allowClear
            ranges={RANGES}
            onChange={(v) =>
              patch({
                from: v?.[0] ? v[0].startOf("day").toISOString() : null,
                to: v?.[1] ? v[1].endOf("day").toISOString() : null,
                page: null,
              })
            }
          />
          <span className="toolbar-spacer" />
          <span className="toolbar-count">共 {list.data?.total ?? 0} 条</span>
        </div>
        <Table<AuditLog>
          rowKey="id"
          size="middle"
          tableLayout="fixed"
          scroll={{ x: 900 }}
          loading={list.loading}
          dataSource={rows}
          columns={columns}
          pagination={{
            current: page,
            pageSize: PAGE_SIZE,
            total: list.data?.total ?? 0,
            showSizeChanger: false,
            showTotal: (n) => `共 ${n} 条`,
            onChange: (p) => patch({ page: p > 1 ? String(p) : null }),
          }}
          locale={{ emptyText: "这个范围内没有操作记录" }}
        />
      </div>
    </div>
  );
}
