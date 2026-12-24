import { Col, Form, Input, InputNumber, Radio, Row } from "antd";
import { BLOCK_STRATEGIES, ROUTE_STRATEGIES, type JobView } from "@/types";

// 新建和编辑任务共用的设置项。

/** 表单里的值。文本都是字符串，没填就是空串；数字没填就是 0。 */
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

/** 去掉文本两头的空白；数字保持原样。 */
export function normalize(values: SettingsValues): SettingsValues {
  return { ...values, title: values.title.trim(), description: values.description.trim(), cron: values.cron.trim(), param: values.param.trim() };
}

function ChoiceList({ options, value, onChange }: { options: { value: string; label: string; hint: string }[]; value?: string; onChange?: (v: string) => void }) {
  return (
    <Radio.Group className="choice-list" value={value} onChange={(e) => onChange?.(e.target.value)}>
      {options.map((o) => (
        <Radio key={o.value} value={o.value}>
          <span>{o.label}</span>
          <span className="choice-hint">{o.hint}</span>
        </Radio>
      ))}
    </Radio.Group>
  );
}

interface Props {
  // 这几项在页面上改过、和代码里的不一样；显示「恢复代码里的值」
  overridden?: string[];
  // 用户点了恢复的项：输入框变灰，提交时送 null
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
        恢复代码里的值
      </a>
    ) : undefined;
  const field = (key: string) => ({ extra: revertLink(key) });
  const off = (key: string) => (reverted.includes(key) ? { disabled: true, placeholder: "用代码里的值" } : { disabled: false });

  return (
    <>
      {children}
      <Form.Item name="title" label="名称" rules={[{ max: 127, message: "名称最多 127 个字" }]} {...field("title")}>
        <Input {...off("title")} maxLength={127} placeholder="给这个任务起个名字，比如：每天凌晨对账" />
      </Form.Item>
      <Form.Item name="description" label="说明" rules={[{ max: 2000, message: "说明最多 2000 个字" }]} {...field("description")}>
        <Input.TextArea {...off("description")} rows={2} maxLength={2000} placeholder="这个任务做什么、要注意什么" />
      </Form.Item>
      <Form.Item
        name="cron"
        label="定时"
        rules={[{ max: 127, message: "定时表达式最多 127 个字符" }]}
        extra={
          <>
            <span className="faint">写 cron 表达式，或者 @every 10s 这种；不填就只能手动执行。</span> {revertLink("cron")}
          </>
        }
      >
        <Input {...off("cron")} className="mono-input" placeholder="0 0 2 * * *" />
      </Form.Item>
      <Form.Item name="param" label="参数" extra={<span className="faint">执行时原样交给任务；也可以留空，执行的时候再给。</span>}>
        <Input.TextArea rows={2} maxLength={2000} className="mono-input" {...off("param")} />
      </Form.Item>
      <Row gutter={16}>
        <Col span={12}>
          <Form.Item name="timeoutSec" label="限时" rules={[{ type: "number", min: 0, max: 86400, message: "0 到 86400 之间" }]} extra={<span className="faint">0 表示不限时 {revertLink("timeoutSec")}</span>}>
            <InputNumber min={0} max={86400} precision={0} addonAfter="秒" className="num-full" {...off("timeoutSec")} />
          </Form.Item>
        </Col>
      </Row>
      <Form.Item name="blockStrategy" label="上一次还没跑完，又到点了" {...field("blockStrategy")}>
        <ChoiceList options={BLOCK_STRATEGIES.map((b) => ({ value: b.value, label: b.label, hint: b.hint }))} />
      </Form.Item>
      <Form.Item name="routeStrategy" label="这个应用有多个实例时，发给谁" {...field("routeStrategy")}>
        <ChoiceList options={ROUTE_STRATEGIES.map((b) => ({ value: b.value, label: b.label, hint: b.hint }))} />
      </Form.Item>
      <Form.Item label="失败以后" style={{ marginBottom: 0 }} extra={revertLink("retryCount") ?? revertLink("retryIntervalSec")}>
        <Row gutter={16}>
          <Col span={12}>
            <Form.Item name="retryCount" rules={[{ type: "number", min: 0, max: 10, message: "0 到 10 之间" }]} noStyle>
              <InputNumber min={0} max={10} precision={0} addonAfter="次" className="num-full" disabled={reverted.includes("retryCount")} />
            </Form.Item>
          </Col>
          <Col span={12}>
            <Form.Item name="retryIntervalSec" rules={[{ type: "number", min: 0, max: 3600, message: "0 到 3600 之间" }]} noStyle dependencies={["retryCount"]}>
              <InputNumber min={0} max={3600} precision={0} addonAfter="秒后" className="num-full" disabled={reverted.includes("retryIntervalSec")} />
            </Form.Item>
          </Col>
        </Row>
        <span className="faint">再试，每次隔多久。不重试就都填 0。</span>
      </Form.Item>
    </>
  );
}
