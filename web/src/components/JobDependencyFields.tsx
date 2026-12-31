import { useMemo } from "react";
import { Form, Select, Spin } from "antd";
import { jobsApi } from "@/api";
import { ChoiceList } from "@/components/JobSettingsFields";
import { useFetch } from "@/hooks/useFetch";
import { DEP_MODES, type JobDependency, type JobDownstream } from "@/types";

// 新建任务和编辑任务共用的「任务依赖」分组：上游任务、触发条件和下游任务。

interface Option {
  id: string;
  name: string;
  title: string;
  enabled: boolean;
  missing: boolean;
}

interface Props {
  // 任务所属的应用；尚未填写时为空串，此时提示先选择应用
  app: string;
  // 当前任务的编号和名称，不出现在上游任务选项中
  selfId?: string;
  selfName?: string;
  // 当前任务的上游任务；不在应用任务列表中的（已删除或超出分页范围）同样作为选项显示
  upstream?: JobDependency[];
  downstream?: JobDownstream[];
  overridden?: string[];
  reverted?: string[];
  onRevert?: (key: string) => void;
}

const statusOf = (o: Option) => (o.missing ? "代码中已删除" : !o.enabled ? "已停用" : "");

/** 选项文字：标题（名称）；已停用或已删除的任务附状态说明 */
function optionLabel(o: Option) {
  const status = statusOf(o);
  return (
    <span className={status ? "muted" : undefined}>
      {o.title ? `${o.title}（${o.name}）` : o.name}
      {status && <span className="faint"> · {status}</span>}
    </span>
  );
}

export function JobDependencyFields({
  app,
  selfId,
  selfName,
  upstream = [],
  downstream = [],
  overridden = [],
  reverted = [],
  onRevert,
}: Props) {
  const form = Form.useFormInstance();
  const picked: string[] = Form.useWatch("upstream", form) ?? [];
  const list = useFetch(() => (app ? jobsApi.list({ app, pageSize: 200 }) : Promise.resolve(null)), [app]);

  const options = useMemo(() => {
    const seen = new Map<string, Option>();
    (list.data?.items ?? []).forEach((j) => {
      if (j.id !== selfId && j.name !== selfName) {
        seen.set(j.id, { id: j.id, name: j.name, title: j.title ?? "", enabled: j.enabled, missing: j.missing });
      }
    });
    upstream.forEach((u) => {
      if (!seen.has(u.jobId)) seen.set(u.jobId, { id: u.jobId, name: u.name, title: u.title ?? "", enabled: u.enabled, missing: u.missing });
    });
    return [...seen.values()];
  }, [list.data, selfId, selfName, upstream]);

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

  const hasUpstream = picked.length > 0;

  return (
    <>
      <div className="form-section">任务依赖</div>
      <Form.Item name="upstream" label="上游任务" extra={revertLink("upstream") ?? "同一个应用的其他任务，最多 20 个"}>
        <Select
          mode="multiple"
          showSearch
          allowClear
          maxCount={20}
          optionFilterProp="search"
          placeholder={app ? "搜索并选择任务" : "请先选择应用"}
          disabled={!app || reverted.includes("upstream")}
          loading={!!app && list.loading}
          options={options.map((o) => ({ value: o.id, search: `${o.title} ${o.name}`, label: optionLabel(o) }))}
          notFoundContent={app ? list.loading ? <Spin size="small" /> : "暂无其他任务" : "请先选择应用"}
        />
      </Form.Item>
      <Form.Item
        name="depMode"
        label="触发条件"
        style={{ marginBottom: downstream.length > 0 ? undefined : 0 }}
        extra={revertLink("depMode") ?? (hasUpstream ? undefined : "请先选择上游任务")}
      >
        <ChoiceList options={DEP_MODES} disabled={!hasUpstream || reverted.includes("depMode")} />
      </Form.Item>
      {downstream.length > 0 && (
        <Form.Item label="下游任务" style={{ marginBottom: 0 }}>
          <div className="faint">{downstream.map((d) => d.name).join("、")}</div>
        </Form.Item>
      )}
    </>
  );
}
