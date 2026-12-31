import { Col, Form, Input, InputNumber, Radio, Row } from "antd";
import { BLOCK_STRATEGIES, ROUTE_STRATEGIES, type JobView } from "@/types";

// 新建任务和编辑任务共用的设置项。

/** 表单值。文本均为字符串，未填写为空串；数字未填写为 0。 */
export interface SettingsValues {
  title: string;
  description: string;
  cron: string;
  param: string;
  timeoutSec: number;
  blockStrategy: string;
  routeStrategy: string;
  retryCount: number;
  retryIntervalSec: number;
}

export const SETTINGS_KEYS: (keyof SettingsValues)[] = [
  "title",
  "description",
  "cron",
  "param",
  "timeoutSec",
  "blockStrategy",
  "routeStrategy",
  "retryCount",
  "retryIntervalSec",
];

export const SETTINGS_DEFAULTS: SettingsValues = {
  title: "",
  description: "",
  cron: "",
  param: "",
  timeoutSec: 0,
  blockStrategy: "serial",
  routeStrategy: "first",
  retryCount: 0,
  retryIntervalSec: 0,
};

export function settingsOf(job: Partial<JobView>): SettingsValues {
  return {
    title: job.title ?? "",
    description: job.description ?? "",
    cron: job.cron ?? "",
    param: job.param ?? "",
    timeoutSec: job.timeoutSec ?? 0,
    blockStrategy: job.blockStrategy || "serial",
    routeStrategy: job.routeStrategy || "first",
    retryCount: job.retryCount ?? 0,
    retryIntervalSec: job.retryIntervalSec ?? 0,
  };
}

/** 去除文本首尾空白；数字保持不变。 */
export function normalize(values: SettingsValues): SettingsValues {
  return { ...values, title: values.title.trim(), description: values.description.trim(), cron: values.cron.trim(), param: values.param.trim() };
}

// 一组设置的分组标题
function Group({ children }: { children: React.ReactNode }) {
  return <div className="form-section">{children}</div>;
}

/** 单选列表：每项为选项文字加说明。 */
export function ChoiceList({
  options,
  value,
  onChange,
  disabled,
}: {
  options: { value: string; label: string; hint: string }[];
  value?: string;
  onChange?: (v: string) => void;
  disabled?: boolean;
}) {
  return (
    <Radio.Group className="choice-list" value={value} disabled={disabled} onChange={(e) => onChange?.(e.target.value)}>
      {options.map((o) => (
        <Radio key={o.value} value={o.value}>
          <span style={{marginLeft:10}}>{o.label}</span>
          <span className="choice-hint">{o.hint}</span>
        </Radio>
      ))}
    </Radio.Group>
  );
}

interface Props {
  // 在控制台修改过、与代码中的设置不同的项；显示「恢复代码中的值」
  overridden?: string[];
  // 用户点击恢复的项：输入框置灰，提交时发送 null
  reverted?: string[];
  onRevert?: (key: string) => void;
}

export function JobSettingsFields({ overridden = [], reverted = [], onRevert, children }: React.PropsWithChildren<Props>) {
  const revertLink = (key: string) =>
    overridden.includes(key) && !reverted.includes(key) && onRevert ? (
      <a
        onClick={(e) => {
          e.preventDefault();
          onRevert(key);
        }}
      >
        恢复代码中的值
      </a>
    ) : undefined;
  const field = (key: string) => ({ extra: revertLink(key) });
  const off = (key: string) => (reverted.includes(key) ? { disabled: true, placeholder: "使用代码中的值" } : { disabled: false });

  return (
    <>
      <Group>基本信息</Group>
      {children}
      <Form.Item name="title" label="标题" extra={revertLink("title") ?? "在控制台中显示的名称"} rules={[{ max: 127, message: "标题最多 127 个字符" }]}>
        <Input {...off("title")} maxLength={127} placeholder="例如：每天凌晨对账" />
      </Form.Item>
      <Form.Item name="description" label="说明" rules={[{ max: 2000, message: "说明最多 2000 个字符" }]} {...field("description")}>
        <Input.TextArea {...off("description")} rows={2} maxLength={2000} placeholder="任务的用途和注意事项" />
      </Form.Item>
      <Group>时间设置</Group>
      <Form.Item
        name="cron"
        label="定时表达式"
        rules={[{ max: 127, message: "定时表达式最多 127 个字符" }]}
      >
        <Input {...off("cron")} className="mono-input" placeholder="0 0 2 * * *" />
      </Form.Item>
      <Form.Item name="param" label="参数">
        <Input.TextArea rows={2} maxLength={2000} placeholder={"执行时按原值传递给任务；可留空，执行时填写"} className="mono-input" {...off("param")} />
      </Form.Item>
      <Row gutter={16}>
        <Col span={12}>
          <Form.Item name="timeoutSec" label="超时时间" rules={[{ type: "number", min: 0, max: 86400, message: "0 到 86400 之间" }]}>
            <InputNumber min={0} max={86400} precision={0} addonAfter="秒" placeholder={"0 表示不限时"} className="num-full" {...off("timeoutSec")} />
          </Form.Item>
        </Col>
      </Row>
      <Group>执行策略</Group>
      <Form.Item name="blockStrategy" label="阻塞策略" {...field("blockStrategy")}>
        <ChoiceList options={BLOCK_STRATEGIES.map((b) => ({ value: b.value, label: b.label, hint: b.hint }))} />
      </Form.Item>
      <Form.Item name="routeStrategy" label="路由策略" extra={revertLink("routeStrategy") ?? "应用有多个实例时，选择执行该任务的实例"}>
        <ChoiceList options={ROUTE_STRATEGIES.map((b) => ({ value: b.value, label: b.label, hint: b.hint }))} />
      </Form.Item>
      <Form.Item label="失败重试" style={{ marginBottom: 0 }} extra={revertLink("retryCount") ?? revertLink("retryIntervalSec")}>
        <Row gutter={16}>
          <Col span={12}>
            <Form.Item name="retryCount" rules={[{ type: "number", min: 0, max: 10, message: "0 到 10 之间" }]} noStyle>
              <InputNumber min={0} max={10} precision={0} addonAfter="次" className="num-full" disabled={reverted.includes("retryCount")} />
            </Form.Item>
          </Col>
          <Col span={12}>
            <Form.Item name="retryIntervalSec" rules={[{ type: "number", min: 0, max: 3600, message: "0 到 3600 之间" }]} noStyle dependencies={["retryCount"]}>
              <InputNumber min={0} max={3600} precision={0} addonAfter="秒" className="num-full" disabled={reverted.includes("retryIntervalSec")} />
            </Form.Item>
          </Col>
        </Row>
      </Form.Item>
    </>
  );
}
