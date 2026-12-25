import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { App, AutoComplete, Button, Drawer, Form, Input, Modal, Tag } from "antd";
import { appsApi, jobsApi } from "@/api";
import { errorMessage } from "@/api/request";
import { JobSettingsFields, SETTINGS_DEFAULTS, SETTINGS_KEYS, normalize, settingsOf, type SettingsValues } from "@/components/JobSettingsFields";
import { useFetch } from "@/hooks/useFetch";
import type { JobCreatePayload, JobOverrides, JobView } from "@/types";

// 任务页用到的三个弹层：编辑抽屉、新建抽屉、立即执行弹窗

/** 和中心一样的任务名规则：字母、数字、点、下划线、连字符，1–63 位 */
const NAME_PATTERN = /^[A-Za-z0-9._-]{1,63}$/;

export const NAME_RULES = [
  { required: true, message: "给任务起个名字" },
  { pattern: NAME_PATTERN, message: "只能用字母、数字、点、下划线和连字符，最多 63 位" },
];

/** 表单里的值变成要提交的设置：空文本不带，数字按原样 */
function toDecl(v: SettingsValues): JobOverrides {
  return {
    title: v.title || undefined,
    description: v.description || undefined,
    cron: v.cron || undefined,
    param: v.param || undefined,
    timeoutSec: v.timeoutSec || 0,
    blockStrategy: v.blockStrategy,
    routeStrategy: v.routeStrategy,
    retryCount: v.retryCount || 0,
    retryIntervalSec: v.retryIntervalSec || 0,
  };
}

interface CreateProps {
  open: boolean;
  // 打开时预填的应用和任务名（从执行器页点「创建」过来）
  defaults: { app: string; name: string };
  onClose: () => void;
  onCreated: (job: JobView) => void;
}

export function CreateJobModal({ open, defaults, onClose, onCreated }: CreateProps) {
  const [form] = Form.useForm<SettingsValues & { app: string; name: string }>();
  const [saving, setSaving] = useState(false);
  const { message } = App.useApp();
  const apps = useFetch(() => appsApi.list(), [], {});
  const appOptions = (apps.data ?? []).map((a) => ({ value: a.app }));

  useEffect(() => {
    if (open) form.setFieldsValue({ app: defaults.app, name: defaults.name, ...SETTINGS_DEFAULTS });
  }, [open, defaults.app, defaults.name, form]);

  const submit = async () => {
    const values = await form.validateFields();
    const { app, name, ...rest } = values;
    const payload: JobCreatePayload = { app: app.trim(), name: name.trim(), ...toDecl(normalize(rest)) };
    setSaving(true);
    try {
      const job = await jobsApi.create(payload);
      message.success("任务已创建");
      onCreated(job);
      onClose();
    } catch (e) {
      message.error(errorMessage(e, "任务创建失败"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Drawer
      title="新建任务"
      open={open}
      onClose={onClose}
      width={560}
      destroyOnHidden
      footer={
        <div className="drawer-foot">
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={saving} onClick={submit}>
            新建任务
          </Button>
        </div>
      }
    >
      <Form form={form} layout="vertical" className="form-stack">
        <JobSettingsFields>
          <Form.Item name="app" label="应用" rules={[{ required: true, message: "填应用名" }]}>
            <AutoComplete options={appOptions} placeholder="billing" filterOption={(input, o) => (o?.value ?? "").includes(input)} />
          </Form.Item>
          <Form.Item name="name" label="任务名" rules={NAME_RULES}>
            <Input className="mono-input" placeholder="nightly-settle" />
          </Form.Item>
        </JobSettingsFields>
      </Form>
    </Drawer>
  );
}

interface EditProps {
  job: JobView | null;
  onClose: () => void;
  onSaved: (job: JobView) => void;
}

// 编辑抽屉：只提交改过的项；点过「恢复代码里的值」的项送 null
export function JobDrawer({ job, onClose, onSaved }: EditProps) {
  const [form] = Form.useForm<SettingsValues>();
  const [reverted, setReverted] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const { message } = App.useApp();
  const navigate = useNavigate();

  useEffect(() => {
    if (job) {
      form.setFieldsValue(settingsOf(job));
      setReverted([]);
    }
  }, [job, form]);

  const submit = async () => {
    if (!job) return;
    const values = normalize(await form.validateFields());
    const before = settingsOf(job);
    const overrides: Record<string, unknown> = {};
    SETTINGS_KEYS.forEach((k) => {
      if (reverted.includes(k)) overrides[k] = null;
      else if (values[k] !== before[k]) overrides[k] = values[k];
    });
    if (Object.keys(overrides).length === 0) {
      message.info("没有改动");
      onClose();
      return;
    }
    setSaving(true);
    try {
      const saved = await jobsApi.update(job.id, overrides as JobOverrides);
      message.success("已保存");
      onSaved(saved);
      onClose();
    } catch (e) {
      message.error(errorMessage(e, "没保存上"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Drawer
      title={job?.title || job?.name}
      open={!!job}
      onClose={onClose}
      width={560}
      destroyOnHidden
      extra={
        job && (
          <a
            onClick={() => {
              onClose();
              navigate(`/runs?jobId=${job.id}`);
            }}
          >
            查看执行记录
          </a>
        )
      }
      footer={
        <div className="drawer-foot">
          <span className="faint">只提交改过的项</span>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={saving} onClick={submit}>
            保存
          </Button>
        </div>
      }
    >
      {job && (
        <>
          <div className="job-head mono muted">
            {job.app} / {job.name} {!job.fromCode && <Tag bordered={false}>页面上登记的</Tag>}
            {job.changed.length > 0 && (
              <Tag bordered={false} color="processing">
                和代码里不一样：{job.changed.length} 项
              </Tag>
            )}
          </div>
          <Form form={form} layout="vertical" className="form-stack">
            <JobSettingsFields overridden={job.fromCode ? job.changed : []} reverted={reverted} onRevert={(k) => setReverted((r) => [...r, k])} />
          </Form>
        </>
      )}
    </Drawer>
  );
}

interface RunProps {
  job: JobView | null;
  onClose: () => void;
}

// 立即执行：参数只对这一次生效
export function RunJobModal({ job, onClose }: RunProps) {
  const [param, setParam] = useState("");
  const [running, setRunning] = useState(false);
  const [run, setRun] = useState<{ id: string } | null>(null);
  const { message } = App.useApp();
  const navigate = useNavigate();

  useEffect(() => {
    if (job) {
      setParam("");
      setRun(null);
    }
  }, [job]);

  const go = async () => {
    if (!job) return;
    setRunning(true);
    try {
      const created = await jobsApi.run(job.id, param.trim() ? param : undefined);
      setRun(created);
    } catch (e) {
      message.error(errorMessage(e, "没触发成"));
    } finally {
      setRunning(false);
    }
  };

  return (
    <Modal
      title={
        <>
          立即执行 <span className="mono muted">{job?.title || job?.name}</span>
        </>
      }
      open={!!job}
      onCancel={onClose}
      okText={run ? "执行详情" : "执行"}
      cancelText={run ? "关掉" : "取消"}
      confirmLoading={running}
      onOk={async () => {
        if (run) {
          onClose();
          navigate(`/runs/${run.id}`);
          return;
        }
        await go();
      }}
      destroyOnHidden
    >
      {run ? (
        <div>
          已触发，执行记录 <a onClick={() => navigate(`/runs/${run.id}`)}>{run.id.slice(0, 8)}</a>
        </div>
      ) : (
        <div className="form-stack">
          <div className="faint">
            这次执行用的是任务现在的设置：{job && !job.enabled ? "这个任务是停用的，要先启用" : ""}
          </div>
          <div>
            <div className="field-label" style={{ marginBottom: 6 }}>
              参数（只对这一次生效）
            </div>
            <Input.TextArea rows={3} value={param} onChange={(e) => setParam(e.target.value)} placeholder={job?.param ? "不给就用任务自己的参数" : "可以不给"} className="mono-input" />
          </div>
        </div>
      )}
    </Modal>
  );
}
