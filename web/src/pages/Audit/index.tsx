import { useEffect, useState } from "react";
import { Alert, App, Button, DatePicker, Descriptions, Drawer, Input, Select, Table, Tag, Typography } from "antd";
import type { TableColumnsType } from "antd";
import { DownloadOutlined, ReloadOutlined } from "@ant-design/icons";
import dayjs, { type Dayjs } from "dayjs";
import { operationLogApi, usersApi } from "@/api";
import { errorMessage } from "@/api/request";
import { Chip } from "@/components/StatusTag";
import { useFetch } from "@/hooks/useFetch";
import { useQueryState } from "@/hooks/useQueryState";
import { exportExcel } from "@/utils/excel";
import { fmtShortTime, fmtTime } from "@/utils/format";
import { PAGE_SIZE, PAGE_SIZE_OPTIONS } from "@/utils/paging";
import { MODULES, OPERATIONS, type OperationLog } from "@/types/audit";

// 导出时每页获取的条数：接口上限为 200
const EXPORT_PAGE_SIZE = 200;
// 单次导出的最大条数：超过时不生成文件，需缩小时间范围
const EXPORT_LIMIT = 100_000;
// 地址栏中的 to 是不包含在范围内的终点：恰为 00:00 时，选择器中最后一天按前一天计算
const lastDay = (to: Dayjs) => (to.isSame(to.startOf("day")) ? to.subtract(1, "millisecond") : to);
const RANGES: Record<string, [Dayjs, Dayjs]> = {
  今天: [dayjs().startOf("day"), dayjs()],
  "近 7 天": [dayjs().subtract(6, "day").startOf("day"), dayjs()],
  "近 30 天": [dayjs().subtract(29, "day").startOf("day"), dayjs()],
};
const METHOD_COLOR: Record<string, string> = { GET: "cyan", POST: "blue", PUT: "orange", DELETE: "red", PATCH: "purple" };

const moduleName = (v: string) => MODULES[v] ?? v;
const operationName = (v: string) => OPERATIONS[v] ?? v;
const toneOf = (status: number) => (status < 300 ? "ok" : status < 500 ? "warn" : "err");
const paramText = (row: OperationLog) => JSON.stringify(row.params ?? {}, null, 2);

export default function Audit() {
  const { message } = App.useApp();
  const [params, patch] = useQueryState();
  const userName = params.get("userName") ?? "";
  const ip = params.get("ip") ?? "";
  const from = params.get("from") ?? "";
  const to = params.get("to") ?? "";
  const page = Number(params.get("page")) || 1;
  const pageSize = Number(params.get("pageSize")) || PAGE_SIZE;

  const users = useFetch(() => usersApi.options(), []);
  const userOptions = (users.data ?? []).map((u) => ({ value: u.userName, label: u.userName }));

  // IP 在输入框中修改，点击「查询」或按 Enter 键后生效
  const [draftIp, setDraftIp] = useState(ip);
  useEffect(() => setDraftIp(ip), [ip]);

  const list = useFetch(() => operationLogApi.list({ userName, ip, from, to, page, pageSize }), [userName, ip, from, to, page, pageSize]);
  const rows = list.data?.items ?? [];
  const total = list.data?.total ?? 0;

  const [current, setCurrent] = useState<OperationLog | null>(null);
  const [exporting, setExporting] = useState(false);

  const search = () => patch({ ip: draftIp.trim() || null, page: null });
  const reset = () => patch({ userName: null, ip: null, from: null, to: null, page: null });

  // 导出当前筛选条件下的全部记录（不限于当前页）：按页获取后交给工具函数，工具函数每 5000 行写入一个工作表
  const exportAll = async () => {
    setExporting(true);
    try {
      const all: OperationLog[] = [];
      for (let p = 1; ; p++) {
        const res = await operationLogApi.list({ userName, ip, from, to, page: p, pageSize: EXPORT_PAGE_SIZE });
        all.push(...res.items);
        // 总数超过上限时立即停止，无需获取后续页
        if (res.total > EXPORT_LIMIT || all.length > EXPORT_LIMIT) {
          message.warning("记录超过 10 万条，请缩小时间范围后再导出");
          return;
        }
        if (res.items.length < EXPORT_PAGE_SIZE || all.length >= res.total) break;
      }
      if (all.length === 0) {
        message.info("暂无可导出的记录");
        return;
      }
      await exportExcel(`operation-logs-${dayjs().format("YYYYMMDD-HHmmss")}.xlsx`, [
        {
          name: "操作日志",
          head: ["编号", "操作人", "模块", "操作类型", "说明", "请求方法", "请求路径", "请求参数", "响应码", "失败原因", "来源 IP", "耗时（毫秒）", "时间"],
          rows: all.map((r) => [
            r.id, r.userName, moduleName(r.module), operationName(r.operation), r.description, r.method, r.path,
            JSON.stringify(r.params ?? {}), r.status, r.errorMsg, r.ip, r.costMs, fmtTime(r.createdAt),
          ]),
        },
      ]);
    } catch (err) {
      message.error(errorMessage(err, "导出失败"));
    } finally {
      setExporting(false);
    }
  };

  // 单元格采用两行布局：较窄的窗口下也无需横向滚动
  const columns: TableColumnsType<OperationLog> = [
    { title: "时间", dataIndex: "createdAt", width: 122, render: (v: string) => <span className="num nowrap">{fmtShortTime(v)}</span> },
    {
      title: "操作人",
      dataIndex: "userName",
      width: 150,
      render: (v: string, r) => (
        <div className="cell-2">
          <span className="cell-main">{v || "—"}</span>
          <span className="cell-sub mono">{r.ip || "—"}</span>
        </div>
      ),
    },
    {
      title: "操作内容",
      key: "what",
      width: 300,
      // 宽度固定，超长时省略；仅在鼠标悬停且文本确实被截断时显示提示框
      render: (_, r) => (
        <div className="cell-2">
          <Typography.Text className="ellipsis" ellipsis={{ tooltip: r.description }}>
            {r.description || "—"}
          </Typography.Text>
          <span className="cell-sub">
            {moduleName(r.module)} · {operationName(r.operation)}
          </span>
        </div>
      ),
    },
    {
      title: "请求",
      key: "request",
      width: 290,
      render: (_, r) => (
        <span className="cell-inline">
          <Tag bordered={false} className="mono" color={METHOD_COLOR[r.method]}>
            {r.method}
          </Tag>
          <Typography.Text className="mono ellipsis" ellipsis={{ tooltip: r.path }}>
            {r.path}
          </Typography.Text>
        </span>
      ),
    },
    {
      title: "结果",
      key: "result",
      width: 100,
      render: (_, r) => (
        <div className="cell-2">
          <span>
            <Chip tone={toneOf(r.status)}>{r.status}</Chip>
          </span>
          <span className="cell-sub">{r.costMs} ms</span>
        </div>
      ),
    },
    {
      title: "操作",
      key: "actions",
      width: 64,
      render: (_, r) => (
        <Button type="link" size="small" onClick={(e) => { e.stopPropagation(); setCurrent(r); }}>
          详情
        </Button>
      ),
    },
    // 末尾保留一列不设宽度：屏幕较宽时多余空间分配给该列，前面各列不会被拉宽
    { title: "", key: "gap", render: () => null },
  ];

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">操作日志</h1>
          <p className="page-sub">控制台各模块的操作记录，保留 90 天</p>
        </div>
        <div className="page-actions">
          <Button icon={<DownloadOutlined />} loading={exporting} disabled={!total} onClick={exportAll}>
            导出
          </Button>
          <Button icon={<ReloadOutlined />} onClick={() => list.refresh()} />
        </div>
      </div>

      {list.error && (
        <Alert
          className="notice"
          type="error"
          showIcon
          message={errorMessage(list.error, "操作日志加载失败")}
          action={<Button size="small" onClick={() => list.refresh()}>重试</Button>}
        />
      )}

      <div className="list-card">
        <div className="toolbar">
          <span className="filter">
            <span className="toolbar-label">操作人</span>
            <Select
              allowClear
              showSearch
              placeholder="全部用户"
              value={userName || undefined}
              options={userOptions}
              onChange={(v) => patch({ userName: v ?? null, page: null })}
              style={{ width: 150 }}
            />
          </span>
          <span className="filter">
            <span className="toolbar-label">IP</span>
            <Input allowClear placeholder="来源地址" value={draftIp} onChange={(e) => setDraftIp(e.target.value)} onPressEnter={search} style={{ width: 160 }} />
          </span>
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
          <Button type="primary" onClick={search}>
            查询
          </Button>
          <Button onClick={reset}>重置</Button>
          <span className="toolbar-spacer" />
          <span className="toolbar-count">共 {total} 条</span>
        </div>
        <Table<OperationLog>
          rowKey="id"
          size="middle"
          tableLayout="fixed"
          scroll={{ x: 1030 }}
          loading={list.loading}
          dataSource={rows}
          columns={columns}
          onRow={(r) => ({ onClick: () => setCurrent(r), style: { cursor: "pointer" } })}
          pagination={{
            current: page,
            pageSize,
            total,
            showSizeChanger: true,
            pageSizeOptions: PAGE_SIZE_OPTIONS,
            showTotal: (n) => `共 ${n} 条`,
            onChange: (p, s) => patch({ page: p > 1 ? String(p) : null, pageSize: s !== PAGE_SIZE ? String(s) : null }),
          }}
          locale={{ emptyText: "当前范围内无操作日志" }}
        />
      </div>

      <Drawer title="操作详情" width={600} open={!!current} onClose={() => setCurrent(null)}>
        {current && (
          <>
            <Descriptions
              bordered
              size="small"
              column={1}
              labelStyle={{ width: 120 }}
              items={[
                { key: "id", label: "编号", children: current.id },
                { key: "user", label: "操作人", children: current.userName },
                { key: "time", label: "时间", children: fmtTime(current.createdAt) },
                { key: "module", label: "模块", children: moduleName(current.module) },
                { key: "operation", label: "操作类型", children: operationName(current.operation) },
                { key: "description", label: "说明", children: current.description },
                { key: "request", label: "请求", children: `${current.method} ${current.path}` },
                { key: "status", label: "响应码", children: <Chip tone={toneOf(current.status)}>{current.status}</Chip> },
                ...(current.errorMsg ? [{ key: "error", label: "失败原因", children: current.errorMsg }] : []),
                { key: "ip", label: "来源 IP", children: current.ip },
                { key: "cost", label: "耗时", children: `${current.costMs} ms` },
              ]}
            />
            <div style={{ margin: "16px 0 8px", fontWeight: 600 }}>请求参数</div>
            <pre
              style={{
                margin: 0,
                padding: 12,
                borderRadius: 8,
                background: "var(--tl-elevated-bg)",
                fontSize: 12,
                lineHeight: 1.6,
                whiteSpace: "pre-wrap",
                wordBreak: "break-all",
              }}
            >
              {paramText(current)}
            </pre>
          </>
        )}
      </Drawer>
    </div>
  );
}
