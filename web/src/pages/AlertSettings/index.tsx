import { useCallback, useEffect, useState } from "react";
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

// 三个群机器人。hook 是各自的 Webhook 地址开头：填错了一眼看出来
const BOTS: { key: BotChannel; name: string; hook: string; signed?: boolean; where: string }[] = [
  { key: "wecom", name: "企业微信", hook: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=", where: "群聊的设置里 → 群机器人 → 添加" },
  { key: "feishu", name: "飞书", hook: "https://open.feishu.cn/open-apis/bot/v2/hook/", signed: true, where: "群设置 → 群机器人 → 添加机器人" },
  { key: "dingtalk", name: "钉钉", hook: "https://oapi.dingtalk.com/robot/send?access_token=", signed: true, where: "群设置 → 智能群助手 → 添加机器人" },
];

// 表单里「任务失败时通知」是个开关；库里只存次数，0 次就是不通知
type FormValues = AlertSettings & { failOn: boolean };
const toSettings = ({ failOn, ...rest }: FormValues): AlertSettings => ({ ...rest, failStreak: failOn ? rest.failStreak : 0 });

const CHANNEL_NAME: Record<AlertChannel, string> = {
  wecom: "企业微信",
  feishu: "飞书",
  dingtalk: "钉钉",
  email: "邮箱",
};

// 常见邮箱的 SMTP 服务器。发信邮箱的后缀对得上，服务器、端口、加密方式就自动填好，不用自己查。
// 自己公司搭的邮箱不在这里，在「高级设置」里填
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
  const email = Form.useWatch("email", form) as Email | undefined;

  // 把接口给的设置放进表单。库里 0 次表示不通知：开关关着，数字框里留着页面上原来的数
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
      // 存的是自己填的服务器（不在常见邮箱里）：把「高级设置」打开，免得以为没存上
      setAdvanced(!!(s.email.host && !isKnownHost(s.email.host)));
    } catch (err) {
      message.error(errorMessage(err, "告警设置没取到"));
    } finally {
      setLoading(false);
    }
  }, [fillForm, message]);

  useEffect(() => {
    void load();
  }, [load]);

  const save = async (values: FormValues) => {
    setSaving(true);
    try {
      const s = await alertsApi.saveSettings(toSettings(values));
      setSettings(s);
      fillForm(s);
      message.success("告警设置已保存");
    } catch (err) {
      message.error(errorMessage(err, "保存失败"));
    } finally {
      setSaving(false);
    }
  };

  // 发测试消息用的是页面上现在的值，不用先保存
  const sendTest = async (channel: AlertChannel) => {
    const values = await form.validateFields();
    setTesting((t) => ({ ...t, [channel]: true }));
    try {
      await alertsApi.test(toSettings(values), channel);
      message.success(`测试消息已经发到${CHANNEL_NAME[channel]}`);
    } catch (err) {
      message.error(errorMessage(err, "发送失败"));
    } finally {
      setTesting((t) => ({ ...t, [channel]: false }));
    }
  };

  // 没有修改权限的人看不到这个按钮
  const testButton = (channel: AlertChannel) =>
    can(P.alertSettingsTest) ? (
      <Button size="small" icon={<SendOutlined />} loading={testing[channel]} onClick={() => sendTest(channel)}>
        发送测试
      </Button>
    ) : null;

  // 发信邮箱填完（光标离开）时，按后缀把服务器、端口、加密方式带出来。
  // 服务器没填、或者填的是别的常见邮箱带出来的那一台，才跟着换；自己填过的不动
  const fillServer = () => {
    const cur = (form.getFieldValue("email") ?? {}) as Email;
    const server = EMAIL_SERVERS[domainOf(cur.user)];
    if (!server) return;
    if (!cur.host || isKnownHost(cur.host)) {
      form.setFieldsValue({ email: { ...cur, host: server.host, port: server.port, encryption: server.encryption } });
    }
  };

  // 发信邮箱下面的一行字：认得出来的邮箱写明会通过哪台服务器发
  const domain = domainOf(email?.user);
  const host = email?.host?.trim() ?? "";
  let serverHint: string;
  if (host) serverHint = `通过 ${host} 发出`;
  else if (EMAIL_SERVERS[domain]) serverHint = `会通过 ${EMAIL_SERVERS[domain].host} 发出`;
  else if (domain) serverHint = "认不出这个邮箱的服务器：在下面的「高级设置」里填";
  else serverHint = "QQ、163、阿里云邮箱、Gmail 这些，服务器和端口会自动填好";

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">告警设置</h1>
          <p className="page-sub">任务失败、执行器掉线时，发到群里或者发到邮箱</p>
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
          这个账号只能查看告警设置，不能修改。要改的话，请管理员在「用户管理」的菜单权限里给它勾上「告警设置 · 修改」。
        </p>
      )}

      <Form form={form} layout="vertical" requiredMark={false} onFinish={save} disabled={loading || !canEdit}>
        <section className="panel">
          <div className="panel-head">
            <h3 className="panel-title">
              什么时候通知
              <span className="panel-sub">同一件事通知过之后，静默时间里不重复</span>
            </h3>
            <div className="panel-extra">
              <span className="toolbar-label">启用告警</span>
              <Form.Item name="enabled" valuePropName="checked" noStyle>
                <Switch />
              </Form.Item>
            </div>
          </div>
          <div className="panel-body rules-grid">
            <Form.Item name="failOn" valuePropName="checked" label="任务失败时通知" extra="关掉后，任务失败不发通知">
              <Switch />
            </Form.Item>
            <Form.Item name="failStreak" label="连续失败几次才通知" extra="还会重试的那一次不算，重试也失败了才算一次">
              <InputNumber min={1} max={100} precision={0} style={{ width: "100%" }} />
            </Form.Item>
            <Form.Item name="executorOffline" valuePropName="checked" label="执行器全部离线" extra="一个应用的执行器一个都不剩时通知，恢复在线时再通知一声">
              <Switch />
            </Form.Item>
            <Form.Item name="silenceMinutes" label="静默时间（分钟）" extra="过了这段时间还在失败，会再通知一次">
              <InputNumber min={1} max={10080} precision={0} style={{ width: "100%" }} />
            </Form.Item>
          </div>
        </section>

        <section className="panel gap-top">
          <div className="panel-head">
            <h3 className="panel-title">
              发到哪里
              <span className="panel-sub">可以同时开几个；没启用的不发</span>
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
                    extra={settings?.[c.key].secretSet ? "已经存了一个：留空就是不改" : "机器人开了签名校验才填"}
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
                  <Input placeholder="name@qq.com" autoComplete="off" onBlur={fillServer} />
                </Form.Item>
                <Form.Item
                  name={["email", "password"]}
                  label="密码（授权码）"
                  extra={settings?.email.passwordSet ? "已经存了一个：留空就是不改" : "QQ 邮箱、163 邮箱要在邮箱设置里打开 SMTP，拿一个授权码"}
                >
                  <Input.Password autoComplete="new-password" />
                </Form.Item>
                <Form.Item name={["email", "recipients"]} label="收件人" extra="输完一个按回车">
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
                <span className="muted">自己的邮件服务器、想换端口或者加密方式，在这里填</span>
              </div>
              {advanced && (
                <div className="channel-fields is-four">
                  <Form.Item name={["email", "host"]} label="SMTP 服务器">
                    <Input placeholder="smtp.qq.com" autoComplete="off" />
                  </Form.Item>
                  <Form.Item name={["email", "port"]} label="端口" extra="不写：SSL 用 465，其余用 587">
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
                  <Form.Item name={["email", "from"]} label="发件人" extra="不写就是发信邮箱">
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
