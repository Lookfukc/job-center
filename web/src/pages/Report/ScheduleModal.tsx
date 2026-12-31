import { useEffect, useState } from "react";
import { Alert, App, Button, Form, InputNumber, Modal, Select, Switch, TimePicker } from "antd";
import { Link } from "react-router-dom";
import dayjs, { type Dayjs } from "dayjs";
import { appsApi, reportApi } from "@/api";
import { errorMessage } from "@/api/request";
import { useFetch } from "@/hooks/useFetch";
import { REPORT_FREQUENCIES, type ReportScheduleSettings, type ReportScheduleView } from "@/types";
import { fmtTime } from "@/utils/format";
import timezones from "@/data/timezones.json";
import "./schedule.scss";

const WEEKDAYS = ["周一", "周二", "周三", "周四", "周五", "周六", "周日"].map((label, i) => ({ value: i + 1, label }));
// 统计时区的候选项：常用的 IANA 时区，按地区分组，数据在 src/data/timezones.json
const ZONE_OPTIONS = timezones.map((group) => ({
  label: group.label,
  options: group.zones.map((zone) => ({ value: zone.value, label: `${zone.label}（${zone.value}）` })),
}));
const DEFAULTS: ReportScheduleSettings = {
  enabled: false,
  frequency: "daily",
  hour: 9,
  minute: 0,
  weekday: 1,
  dayOfMonth: 1,
  everyHours: 6,
  apps: [],
  recipients: [],
  timezone: "Asia/Shanghai",
};
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

// 表单中的发送时刻用时间选择器，保存时拆成时、分
type FormValues = Omit<ReportScheduleSettings, "hour" | "minute"> & { time: Dayjs };

interface Props {
  open: boolean;
  onClose: () => void;
}

export default function ScheduleModal({ open, onClose }: Props) {
  const { message } = App.useApp();
  const [form] = Form.useForm<FormValues>();
  const [saved, setSaved] = useState<ReportScheduleView | null>(null);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [sending, setSending] = useState(false);
  // 有未保存的修改时不允许立即发送
  const [dirty, setDirty] = useState(false);
  const apps = useFetch(() => appsApi.list(), []);
  const frequency = Form.useWatch("frequency", form) ?? DEFAULTS.frequency;
  const hint = REPORT_FREQUENCIES.find((f) => f.value === frequency)?.hint;

  const load = () => {
    setLoading(true);
    reportApi
      .schedule()
      .then((v) => {
        setSaved(v);
        form.setFieldsValue({ ...DEFAULTS, ...v, time: dayjs().hour(v.hour).minute(v.minute) });
        setDirty(false);
      })
      .catch((err) => message.error(errorMessage(err, "定时发送设置加载失败")))
      .finally(() => setLoading(false));
  };

  useEffect(() => {
    if (open) load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const save = async (v: FormValues) => {
    setSaving(true);
    try {
      const { time, ...rest } = v;
      const next = await reportApi.saveSchedule({ ...rest, hour: time.hour(), minute: time.minute() });
      setSaved(next);
      setDirty(false);
      message.success("设置已保存");
    } catch (err) {
      message.error(errorMessage(err, "保存失败"));
    } finally {
      setSaving(false);
    }
  };

  // 按已保存的设置立即发送一次
  const send = async () => {
    setSending(true);
    try {
      const r = await reportApi.send();
      if (r.error) message.error(`发送失败：${r.error}`);
      else message.success(`已发送「${r.subject}」，共 ${r.recipients.length} 个收件人`);
      load();
    } catch (err) {
      message.error(errorMessage(err, "发送失败"));
    } finally {
      setSending(false);
    }
  };

  return (
    <Modal
      title="定时发送报表"
      open={open}
      onCancel={onClose}
      width={620}
      destroyOnHidden
      footer={
        <div className="sched-footer">
          <Button loading={sending} disabled={!saved || dirty} onClick={send}>
            立即发送
          </Button>
          <span className="sched-footer-tip">{dirty && saved ? "有未保存的修改" : "按已保存的设置发送一次"}</span>
          <span className="toolbar-spacer" />
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={saving} onClick={() => form.submit()}>
            保存
          </Button>
        </div>
      }
    >
      <div className="sched-status">
        <span>下次发送：{saved?.nextSendAt ? fmtTime(saved.nextSendAt) : "保存后显示"}</span>
        <span>上次发送：{saved?.lastSentAt ? fmtTime(saved.lastSentAt) : "尚未发送"}</span>
      </div>
      {saved?.lastError && <Alert className="notice" type="error" showIcon message={`最近一次发送失败：${saved.lastError}`} />}

      <Form
        form={form}
        layout="vertical"
        requiredMark={false}
        onFinish={save}
        disabled={loading || saving}
        onValuesChange={() => setDirty(true)}
        initialValues={{ ...DEFAULTS, time: dayjs().hour(DEFAULTS.hour).minute(DEFAULTS.minute) }}
      >
        <Form.Item name="enabled" valuePropName="checked" label="启用定时发送">
          <Switch />
        </Form.Item>
        <Form.Item name="frequency" label="发送频率" extra={hint}>
          <Select options={REPORT_FREQUENCIES.map((f) => ({ value: f.value, label: f.label }))} style={{ width: 200 }} />
        </Form.Item>
        {frequency === "hourly" ? (
          <Form.Item name="everyHours" label="间隔" rules={[{ required: true, message: "请输入间隔小时数" }]}>
            <InputNumber min={1} max={72} precision={0} addonAfter="小时" style={{ width: 200 }} />
          </Form.Item>
        ) : (
          <div className="sched-row">
            {frequency === "weekly" && (
              <Form.Item name="weekday" label="星期" rules={[{ required: true, message: "请选择星期" }]}>
                <Select options={WEEKDAYS} style={{ width: 120 }} />
              </Form.Item>
            )}
            {frequency === "monthly" && (
              <Form.Item name="dayOfMonth" label="日期" extra="当月没有该日期时，按月末发送" rules={[{ required: true, message: "请输入日期" }]}>
                <InputNumber min={1} max={31} precision={0} addonAfter="号" style={{ width: 140 }} />
              </Form.Item>
            )}
            <Form.Item name="time" label="发送时间" rules={[{ required: true, message: "请选择发送时间" }]}>
              <TimePicker format="HH:mm" minuteStep={5} allowClear={false} style={{ width: 120 }} />
            </Form.Item>
          </div>
        )}
        <Form.Item name="apps" label="应用范围" extra="不选择表示全部应用">
          <Select
            mode="multiple"
            allowClear
            placeholder="全部应用"
            options={(apps.data ?? []).map((a) => ({ value: a.app, label: a.app }))}
            maxTagCount="responsive"
          />
        </Form.Item>
        <Form.Item
          name="recipients"
          label="收件人"
          extra="输入邮箱后按回车添加，可添加多个"
          rules={[
            { required: true, message: "请输入收件人" },
            { validator: (_, v: string[] = []) => (v.every((s) => EMAIL.test(s)) ? Promise.resolve() : Promise.reject(new Error("收件人须为有效的邮箱地址"))) },
          ]}
        >
          <Select mode="tags" tokenSeparators={[",", ";", " "]} placeholder="name@example.com" open={false} />
        </Form.Item>
        <Form.Item name="timezone" label="统计时区" extra="统计范围按该时区计算" rules={[{ required: true, message: "请选择时区" }]}>
          <Select showSearch optionFilterProp="label" options={ZONE_OPTIONS} style={{ width: 320 }} />
        </Form.Item>
      </Form>

      <p className="sched-note">
        邮件通过「告警设置」中的邮件渠道发送，须先在其中启用并填写发信邮箱
        <Link to="/alert-settings">前往告警设置</Link>
      </p>
    </Modal>
  );
}
