import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { App, AutoComplete, Button, Checkbox, Drawer, Form, Input, Modal, Spin, Tag } from "antd";
import { appsApi, jobsApi } from "@/api";
import { errorMessage } from "@/api/request";
import { JobDependencyFields } from "@/components/JobDependencyFields";
import { JobSettingsFields, SETTINGS_DEFAULTS, SETTINGS_KEYS, normalize, settingsOf, type SettingsValues } from "@/components/JobSettingsFields";
import { useFetch } from "@/hooks/useFetch";
import type { DepMode, JobCreatePayload, JobOverrides, JobView } from "@/types";

// 任务页面的三个弹层：编辑抽屉、新建抽屉和手动执行弹窗

/** 与中心一致的任务名规则：字母、数字、点、下划线、连字符，1–63 位，点不能连续出现，也不能放在开头或结尾 */
const NAME_PATTERN = /^(?!.*\.\.)[A-Za-z0-9_-](?:[A-Za-z0-9._-]{0,61}[A-Za-z0-9_-])?$/;

export const NAME_RULES = [
  { required: true, message: "请输入任务名" },
  { pattern: NAME_PATTERN, message: "仅支持字母、数字、点、下划线和连字符，1–63 位，点不能连续出现或放在首尾" },
];

/** 任务依赖的表单值：触发条件与上游任务编号 */
interface DependencyValues {
  depMode: DepMode;
  upstream: string[];
}

const DEPENDENCY_DEFAULTS: DependencyValues = { depMode: "all", upstream: [] };

type FormValues = SettingsValues & DependencyValues;

function dependencyOf(job: JobView): DependencyValues {
  return { depMode: job.depMode || "all", upstream: (job.upstream ?? []).map((u) => u.jobId) };
}

/** 两组任务编号是否相同，不计次序 */
function sameIds(a: string[], b: string[]) {
  const x = [...a].sort();
  const y = [...b].sort();
  return x.length === y.length && x.every((id, i) => id === y[i]);
}

/** 将表单值转换为待提交的设置：空文本不提交，数字按原值 */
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
  // 打开时预填的应用和任务名（从执行器页面点击「注册」进入）
  defaults: { app: string; name: string };
  onClose: () => void;
  onCreated: (job: JobView) => void;
}

export function CreateJobModal({ open, defaults, onClose, onCreated }: CreateProps) {
  const [form] = Form.useForm<FormValues & { app: string; name: string }>();
  const [saving, setSaving] = useState(false);
  const { message } = App.useApp();
  const apps = useFetch(() => appsApi.list(), [], {});
  const appOptions = (apps.data ?? []).map((a) => ({ value: a.app }));
  const app = Form.useWatch("app", form) ?? "";
  const name = Form.useWatch("name", form) ?? "";
  const appName = app.trim();
  // 在代码中声明了上游的任务在这里手动注册：不选上游任务时按代码中的声明连上，先让用户看到代码里声明了什么
  const reported = useFetch(() => (appName ? appsApi.reported(appName) : Promise.resolve([])), [appName]);
  // 应用名改了、新清单还没回来时不算：可能匹配到上一个应用里的同名任务
  const declared = (reported.stale ? undefined : reported.data)?.find((j) => j.name === name.trim())?.upstream ?? [];

  useEffect(() => {
    if (open) form.setFieldsValue({ app: defaults.app, name: defaults.name, ...SETTINGS_DEFAULTS, ...DEPENDENCY_DEFAULTS });
  }, [open, defaults.app, defaults.name, form]);

  const submit = async () => {
    const values = await form.validateFields();
    const { app, name, ...rest } = values;
    const payload: JobCreatePayload = {
      app: app.trim(),
      name: name.trim(),
      ...toDecl(normalize(rest)),
      // 未选择上游任务时触发条件不生效，不提交
      ...(rest.upstream.length > 0 ? { depMode: rest.depMode, upstream: rest.upstream } : {}),
    };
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
          <Form.Item name="app" label="应用" rules={[{ required: true, message: "请输入应用名" }]}>
            <AutoComplete options={appOptions} placeholder="billing" filterOption={(input, o) => (o?.value ?? "").includes(input)} />
          </Form.Item>
          <Form.Item name="name" label="任务名" rules={NAME_RULES}>
            <Input className="mono-input" placeholder="nightly-settle" />
          </Form.Item>
        </JobSettingsFields>
        <JobDependencyFields app={appName} selfName={name} createDeclared={declared} />
      </Form>
    </Drawer>
  );
}

interface EditProps {
  job: JobView | null;
  onClose: () => void;
  onSaved: (job: JobView) => void;
}

// 编辑抽屉：打开时按编号读取任务详情（列表接口不返回 changed 等字段）；
// 仅提交修改的项，点击过「恢复代码中的值」的项提交 null。
// 上游任务与触发条件各自记录是否在控制台修改过；「恢复代码中的值」一次恢复两项，
// 来自代码的任务点击恢复时提交 revertUpstream，由中心恢复为代码中声明的值。
export function JobDrawer({ job, onClose, onSaved }: EditProps) {
  const [form] = Form.useForm<FormValues>();
  const [reverted, setReverted] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const { message } = App.useApp();
  const navigate = useNavigate();
  const detail = useFetch(() => (job ? jobsApi.get(job.id) : Promise.resolve(null)), [job?.id]);
  // 切换任务后，上一任务的详情尚未被新详情替换时不显示
  const current = job && detail.data && detail.data.id === job.id ? detail.data : null;

  useEffect(() => {
    if (current) {
      form.setFieldsValue({ ...settingsOf(current), ...dependencyOf(current) });
      setReverted([]);
    }
  }, [current, form]);

  const submit = async () => {
    if (!current) return;
    const raw = await form.validateFields();
    const values: FormValues = { ...normalize(raw), depMode: raw.depMode, upstream: raw.upstream };
    const before = settingsOf(current);
    const depBefore = dependencyOf(current);
    const overrides: Record<string, unknown> = {};
    SETTINGS_KEYS.forEach((k) => {
      if (reverted.includes(k)) overrides[k] = null;
      else if (values[k] !== before[k]) overrides[k] = values[k];
    });
    if (current.fromCode && reverted.includes("upstream")) overrides.revertUpstream = true;
    else {
      if (!sameIds(values.upstream, depBefore.upstream)) overrides.upstream = values.upstream;
      if (values.upstream.length > 0 && values.depMode !== depBefore.depMode) overrides.depMode = values.depMode;
    }
    if (Object.keys(overrides).length === 0) {
      message.info("未做修改");
      onClose();
      return;
    }
    setSaving(true);
    try {
      const saved = await jobsApi.update(current.id, overrides as JobOverrides);
      message.success("已保存");
      onSaved(saved);
      onClose();
    } catch (e) {
      message.error(errorMessage(e, "保存失败"));
    } finally {
      setSaving(false);
    }
  };

  const addRevert = (key: string) => setReverted((r) => [...r, key]);
  const overridden = current && current.fromCode ? current.changed : [];

  return (
    <Drawer
      title={current?.title || current?.name || job?.title || job?.name}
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
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={saving} disabled={!current} onClick={submit}>
            保存
          </Button>
        </div>
      }
    >
      {job &&
        (current ? (
          <>
            <div className="job-head mono muted">
              {current.app} / {current.name}
              {!current.fromCode && <Tag bordered={false}>手动注册</Tag>}
            </div>
            <Form form={form} layout="vertical" className="form-stack">
              <JobSettingsFields overridden={overridden} reverted={reverted} onRevert={addRevert} />
              <JobDependencyFields
                app={current.app}
                selfId={current.id}
                selfName={current.name}
                upstream={current.upstream}
                downstream={current.downstream}
                overridden={overridden}
                reverted={reverted}
                onRevert={addRevert}
                declared={current.fromCode ? current.declaredUpstream : undefined}
                unresolved={current.unresolved}
              />
            </Form>
          </>
        ) : detail.error ? (
          <div className="state-box">
            <h3>任务详情加载失败</h3>
            <p>{detail.error}</p>
            <div className="state-actions">
              <Button onClick={() => detail.refresh()}>重试</Button>
            </div>
          </div>
        ) : (
          <div className="state-box">
            <Spin />
          </div>
        ))}
    </Drawer>
  );
}

interface RunProps {
  job: JobView | null;
  onClose: () => void;
}

// 手动执行弹窗：参数仅对本次执行生效；有下游任务时可选择在本次执行成功后继续触发下游任务
export function RunJobModal({ job, onClose }: RunProps) {
  const [param, setParam] = useState("");
  const [withDeps, setWithDeps] = useState(false);
  const [running, setRunning] = useState(false);
  const [run, setRun] = useState<{ id: string } | null>(null);
  const { message } = App.useApp();
  const navigate = useNavigate();

  useEffect(() => {
    if (job) {
      setParam("");
      setWithDeps(false);
      setRun(null);
    }
  }, [job]);

  const go = async () => {
    if (!job) return;
    setRunning(true);
    try {
      const created = await jobsApi.run(job.id, param.trim() ? param : undefined, withDeps);
      setRun(created);
    } catch (e) {
      message.error(errorMessage(e, "触发失败"));
    } finally {
      setRunning(false);
    }
  };

  return (
    <Modal
      title={
        <>
          手动执行 <span className="mono muted">{job?.title || job?.name}</span>
        </>
      }
      open={!!job}
      onCancel={onClose}
      okText={run ? "执行详情" : "执行"}
      cancelText={run ? "关闭" : "取消"}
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
          已触发，执行记录：<a onClick={() => navigate(`/runs/${run.id}`)}>{run.id.slice(0, 8)}</a>
        </div>
      ) : (
        <div className="form-stack">
          {job && !job.enabled && <div className="faint">本次执行使用任务当前的设置：任务已停用，请先启用</div>}
          <div>
            <div className="field-label" style={{ marginBottom: 6 }}>
              参数（仅对本次执行生效）
            </div>
            <Input.TextArea rows={3} value={param} onChange={(e) => setParam(e.target.value)} placeholder={job?.param ? "留空则使用任务的参数" : "可留空"} className="mono-input" />
          </div>
          {(job?.downstream?.length ?? 0) > 0 && (
            <div>
              <Checkbox checked={withDeps} onChange={(e) => setWithDeps(e.target.checked)}>
                触发下游任务
              </Checkbox>
              <div className="faint" style={{ marginLeft: 24, marginTop: 4 }}>
                本次执行成功后继续触发下游任务
              </div>
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}
