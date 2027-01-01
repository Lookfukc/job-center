import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { App as AntdApp, Button, Form, Input, InputNumber, Select, Switch } from "antd";
import { DownOutlined, ReloadOutlined, SendOutlined, UpOutlined } from "@ant-design/icons";
import { alertsApi, type AlertChannel } from "@/api";
import { useCan } from "@/hooks/useCan";
import { P } from "@/perms";
import { errorMessage } from "@/api/request";
import type { AlertSettings } from "@/types";
import "./alerts.scss";

type BotChannel = "wecom" | "feishu" | "dingtalk";
type Email = AlertSettings["email"];

// 三个群机器人渠道；hook 为各自 Webhook 地址的前缀：输入错误时可直接判断
const BOTS: { key: BotChannel; name: string; hook: string; signed?: boolean; where: string }[] = [
  { key: "wecom", name: "企业微信", hook: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=", where: "群聊设置 → 群机器人 → 添加" },
  { key: "feishu", name: "飞书", hook: "https://open.feishu.cn/open-apis/bot/v2/hook/", signed: true, where: "群设置 → 群机器人 → 添加机器人" },
  { key: "dingtalk", name: "钉钉", hook: "https://oapi.dingtalk.com/robot/send?access_token=", signed: true, where: "群设置 → 智能群助手 → 添加机器人" },
];

// 表单中的「任务失败时通知」是开关；数据库只保存次数，0 次表示不通知
type FormValues = AlertSettings & { failOn: boolean };
const toSettings = ({ failOn, ...rest }: FormValues): AlertSettings => ({ ...rest, failStreak: failOn ? rest.failStreak : 0 });

const CHANNEL_NAME: Record<AlertChannel, string> = {
  wecom: "企业微信",
  feishu: "飞书",
  dingtalk: "钉钉",
  email: "邮件",
};

// 常见邮箱的 SMTP 服务器：发信邮箱的后缀匹配时，自动填写服务器、端口和加密方式。
// 自建邮箱的服务器不在此表中，在「高级设置」中填写。
const EMAIL_SERVERS: Record<string, { host: string; port: number; encryption: string }> = {
  "qq.com": { host: "smtp.qq.com", port: 465, encryption: "ssl" },
  "foxmail.com": { host: "smtp.qq.com", port: 465, encryption: "ssl" },
  "exmail.qq.com": { host: "smtp.exmail.qq.com", port: 465, encryption: "ssl" },
  "163.com": { host: "smtp.163.com", port: 465, encryption: "ssl" },
  "126.com": { host: "smtp.126.com", port: 465, encryption: "ssl" },
  "yeah.net": { host: "smtp.yeah.net", port: 465, encryption: "ssl" },
  "aliyun.com": { host: "smtp.aliyun.com", port: 465, encryption: "ssl" },
  "qiye.aliyun.com": { host: "smtp.qiye.aliyun.com", port: 465, encryption: "ssl" },
  "gmail.com": { host: "smtp.gmail.com", port: 587, encryption: "starttls" },
  "sina.com": { host: "smtp.sina.com", port: 465, encryption: "ssl" },
  "sohu.com": { host: "smtp.sohu.com", port: 465, encryption: "ssl" },
  "139.com": { host: "smtp.139.com", port: 465, encryption: "ssl" },
  "189.cn": { host: "smtp.189.cn", port: 465, encryption: "ssl" },
};

const domainOf = (user: string | undefined) => (user ?? "").split("@")[1]?.trim().toLowerCase() ?? "";
const isKnownHost = (host: string | undefined) => Object.values(EMAIL_SERVERS).some((s) => s.host === host);

export default function AlertSettings() {
  const navigate = useNavigate();
  const { message } = AntdApp.useApp();
  const { can } = useCan();
  const canEdit = can(P.alertSettingsUpdate);
  const [form] = Form.useForm<FormValues>();
  const [settings, setSettings] = useState<AlertSettings | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState<Partial<Record<AlertChannel, boolean>>>({});
  const [advanced, setAdvanced] = useState(false);
  // 挂载着的邮件字段：「高级设置」收起时，服务器、端口等不在里面（整份设置见 currentEmail）
  const email = Form.useWatch("email", form) as Email | undefined;
  const user = Form.useWatch(["email", "user"], form) as string | undefined;

  // 将接口返回的设置填入表单；数据库中 0 次表示不通知：开关关闭，数字框保留页面上原有的数值
  const fillForm = useCallback(
    (s: AlertSettings) =>
      form.setFieldsValue({
        ...s,
        failOn: s.failStreak > 0,
        failStreak: s.failStreak || form.getFieldValue("failStreak") || 1,
        email: { ...s.email, port: s.email.port || undefined, recipients: s.email.recipients ?? [] },
      }),
    [form],
  );

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const s = await alertsApi.settings();
      setSettings(s);
      fillForm(s);
      // 保存的是手动填写的服务器（不在常见邮箱中）：展开「高级设置」，避免误以为未保存
      setAdvanced(!!(s.email.host && !isKnownHost(s.email.host)));
    } catch (err) {
      message.error(errorMessage(err, "告警设置加载失败"));
    } finally {
      setLoading(false);
    }
  }, [fillForm, message]);

  useEffect(() => {
    void load();
  }, [load]);

  const save = async (values: FormValues) => {
    // 邮箱框可能还没失焦：按发信邮箱补上 SMTP 服务器，再保存
    const filled = { ...values, email: withServer(currentEmail(values.email)) };
    setSaving(true);
    try {
      const s = await alertsApi.saveSettings(toSettings(filled));
      setSettings(s);
      fillForm(s);
      message.success("告警设置已保存");
    } catch (err) {
      message.error(errorMessage(err, "保存失败"));
    } finally {
      setSaving(false);
    }
  };

  // 测试消息使用表单当前的值，无需先保存
  const sendTest = async (channel: AlertChannel) => {
    const values = await form.validateFields();
    const filled = { ...values, email: withServer(currentEmail(values.email)) };
    setTesting((t) => ({ ...t, [channel]: true }));
    try {
      await alertsApi.test(toSettings(filled), channel);
      message.success(`测试消息已通过${CHANNEL_NAME[channel]}发送`);
    } catch (err) {
      message.error(errorMessage(err, "发送失败"));
    } finally {
      setTesting((t) => ({ ...t, [channel]: false }));
    }
  };

  // 无修改权限的用户不显示此按钮
  const testButton = (channel: AlertChannel) =>
    can(P.alertSettingsTest) ? (
      <Button size="small" icon={<SendOutlined />} loading={testing[channel]} onClick={() => sendTest(channel)}>
        发送测试消息
      </Button>
    ) : null;

  // 按发信邮箱的后缀补上 SMTP 服务器、端口和加密方式，
  // 仅当服务器为空或为其他常见邮箱自动填写的主机时才替换；手动填写的不变
  const withServer = (e: Email): Email => {
    const server = EMAIL_SERVERS[domainOf(e.user)];
    if (!server) return e;
    if (!e.host || isKnownHost(e.host)) return { ...e, host: server.host, port: server.port, encryption: server.encryption };
    return e;
  };

  // 表单此刻的整份邮件设置；onFinish、validateFields 只给挂载着的字段：
  // 「高级设置」收起时服务器、端口等不在里面，从表单里取（表单设了 preserve，收起的字段仍保留其值）
  const currentEmail = (mounted: Partial<Email> | undefined): Email =>
    ({ ...(form.getFieldValue("email") as Partial<Email> | undefined), ...mounted }) as Email;

  // 记录自动填入表单的服务器：发信邮箱的域名变化时重新推导并替换；手动填写的服务器保持不变
  const autoHost = useRef<string | undefined>(undefined);

  // 发信邮箱变化时立即填写服务器：无需等待输入框失焦，「高级设置」中即时可见。
  // 上一次自动填写的服务器随发信邮箱变化：域名无法识别时清空；手动填写或手动清空的不变。
  useEffect(() => {
    const cur = form.getFieldValue("email") as Email | undefined;
    if (!cur || !user) return;
    const host = cur.host?.trim() ?? "";
    if (host && host !== autoHost.current) return;
    const next = withServer({ ...cur, host: "", port: 0, encryption: "" });
    autoHost.current = next.host || undefined;
    if (next.host) {
      if (next.host !== host || next.port !== cur.port || next.encryption !== cur.encryption) {
        form.setFieldsValue({ email: { host: next.host, port: next.port, encryption: next.encryption } });
      }
    } else if (host) {
      form.setFieldsValue({ email: { host: "", port: undefined, encryption: "" } }); // 端口留空，不显示 0
    }
  }, [user, form]);

  // 发信邮箱下方的提示：显示实际用来发信的服务器。
  // currentEmail 是整份设置（「高级设置」收起时服务器字段没挂载）；effective 是保存时会用的服务器：表单里手填的照用，否则按发信邮箱推导。
  const current = currentEmail(email);
  const domain = domainOf(user);
  const typed = current.host?.trim() ?? "";
  const effective = withServer(current).host?.trim() ?? "";
  let serverHint: string;
  if (typed && typed === effective) serverHint = `通过 ${typed} 发送`;
  else if (effective) serverHint = `将通过 ${effective} 发送`;
  else if (domain) serverHint = "无法识别该邮箱的服务器：请在下方「高级设置」中填写";
  else serverHint = "QQ 邮箱、163 邮箱、阿里云邮箱、Gmail 等常见邮箱会自动填写服务器和端口";

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">告警设置</h1>
          <p className="page-sub">任务失败、执行器离线时向群或邮箱发送通知</p>
        </div>
        <div className="page-actions">
          <Button onClick={() => navigate("/alerts")}>告警记录</Button>
          <Button icon={<ReloadOutlined />} onClick={load}>
            刷新
          </Button>
          {canEdit && (
            <Button type="primary" loading={saving} onClick={() => form.submit()}>
              保存
            </Button>
          )}
        </div>
      </div>

      {!canEdit && (
        <p className="form-hint gap-top">
          当前用户仅有告警设置的查看权限，如需修改，请管理员在「用户管理」的菜单权限中勾选「告警设置 · 修改」。
        </p>
      )}

      {/* preserve：「高级设置」收起时里面的字段不挂载，值留在表单里，保存时不丢 */}
      <Form
        form={form}
        layout="vertical"
        requiredMark={false}
        preserve
        onFinish={save}
        disabled={loading || !canEdit}
      >
        <section className="panel">
          <div className="panel-head">
            <h3 className="panel-title">
              通知条件
              <span className="panel-sub">同一事件通知后，静默时间内不重复通知</span>
            </h3>
            <div className="panel-extra">
              <span className="toolbar-label">启用告警</span>
              <Form.Item name="enabled" valuePropName="checked" noStyle>
                <Switch />
              </Form.Item>
            </div>
          </div>
          <div className="panel-body rules-grid">
            <Form.Item name="failOn" valuePropName="checked" label="任务失败时通知" extra="关闭后，任务失败不发送通知">
              <Switch />
            </Form.Item>
            <Form.Item name="failStreak" label="连续失败通知次数" extra="待重试的失败不计入，重试后仍失败计一次">
              <InputNumber min={1} max={100} precision={0} style={{ width: "100%" }} />
            </Form.Item>
            <Form.Item name="executorOffline" valuePropName="checked" label="执行器全部离线" extra="应用的执行器全部离线时通知，执行器恢复在线时再次通知">
              <Switch />
            </Form.Item>
            <Form.Item name="silenceMinutes" label="静默时间（分钟）" extra="超过该时间后仍在失败，会再次通知">
              <InputNumber min={1} max={10080} precision={0} style={{ width: "100%" }} />
            </Form.Item>
          </div>
        </section>

        <section className="panel gap-top">
          <div className="panel-head">
            <h3 className="panel-title">
              通知渠道
              <span className="panel-sub">可同时启用多个；未启用的渠道不发送</span>
            </h3>
          </div>
          <div className="panel-body channel-grid">
            {BOTS.map((c) => (
              <div key={c.key} className="channel">
                <div className="channel-head">
                  <span className="channel-name">{c.name}</span>
                  <Form.Item name={[c.key, "enabled"]} valuePropName="checked" noStyle>
                    <Switch size="small" />
                  </Form.Item>
                </div>
                <Form.Item name={[c.key, "webhook"]} label="Webhook 地址" extra={c.where}>
                  <Input placeholder={c.hook + "…"} allowClear autoComplete="off" />
                </Form.Item>
                {c.signed && (
                  <Form.Item
                    name={[c.key, "secret"]}
                    label="签名密钥"
                    extra={settings?.[c.key].secretSet ? "已保存：留空则不修改" : "仅在机器人启用签名校验时填写"}
                  >
                    <Input.Password autoComplete="new-password" />
                  </Form.Item>
                )}
                <div className="channel-foot">{testButton(c.key)}</div>
              </div>
            ))}

            <div className="channel channel-wide">
              <div className="channel-head">
                <span className="channel-name">邮件</span>
                <Form.Item name={["email", "enabled"]} valuePropName="checked" noStyle>
                  <Switch size="small" />
                </Form.Item>
              </div>
              <div className="channel-fields">
                <Form.Item name={["email", "user"]} label="发信邮箱" extra={serverHint}>
                  <Input placeholder="name@qq.com" autoComplete="off" />
                </Form.Item>
                <Form.Item
                  name={["email", "password"]}
                  label="密码（授权码）"
                  extra={settings?.email.passwordSet ? "已保存：留空则不修改" : "QQ 邮箱、163 邮箱需在邮箱设置中开启 SMTP 并获取授权码"}
                >
                  <Input.Password autoComplete="new-password" />
                </Form.Item>
                <Form.Item name={["email", "recipients"]} label="收件人" extra="输入后按 Enter 键添加">
                  <Select mode="tags" tokenSeparators={[",", ";", " "]} open={false} placeholder="name@example.com" />
                </Form.Item>
              </div>
              <div className="channel-more">
                <Button
                  type="link"
                  size="small"
                  className="pad-none"
                  icon={advanced ? <UpOutlined /> : <DownOutlined />}
                  onClick={() => setAdvanced(!advanced)}
                >
                  高级设置
                </Button>
                <span className="muted">自建邮件服务器或需要修改端口、加密方式时在此填写</span>
              </div>
              {advanced && (
                <div className="channel-fields is-four">
                  <Form.Item name={["email", "host"]} label="SMTP 服务器">
                    <Input placeholder="smtp.qq.com" autoComplete="off" />
                  </Form.Item>
                  <Form.Item name={["email", "port"]} label="端口" extra="留空时：SSL 使用 465，其余使用 587">
                    <InputNumber min={1} max={65535} precision={0} style={{ width: "100%" }} placeholder="自动" />
                  </Form.Item>
                  <Form.Item name={["email", "encryption"]} label="加密方式">
                    <Select
                      options={[
                        { value: "ssl", label: "SSL" },
                        { value: "starttls", label: "STARTTLS" },
                        { value: "none", label: "不加密" },
                      ]}
                    />
                  </Form.Item>
                  <Form.Item name={["email", "from"]} label="发件人" extra="留空则为发信邮箱">
                    <Input placeholder="name@example.com" autoComplete="off" />
                  </Form.Item>
                </div>
              )}
              <div className="channel-foot">{testButton("email")}</div>
            </div>
          </div>
        </section>
      </Form>
    </div>
  );
}
