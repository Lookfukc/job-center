import { useMemo } from "react";
import { Form, Select, Spin } from "antd";
import { jobsApi } from "@/api";
import { ChoiceList } from "@/components/JobSettingsFields";
import { useFetch } from "@/hooks/useFetch";
import { DEP_MODES, type JobDependency, type JobDownstream, type UnresolvedUpstream } from "@/types";

// 新建任务和编辑任务共用的「任务依赖」分组：上游任务、触发条件和下游任务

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
  // 来自代码的任务在代码中声明的上游任务名（没有声明的传空数组）；手动注册的任务不传
  declared?: string[];
  // 代码中声明、尚未生效的上游任务：上游任务跟代码走时才有
  unresolved?: UnresolvedUpstream[];
  // 新建任务时：该任务在代码中声明的上游任务名；不选上游任务时创建后按代码中的声明连上
  createDeclared?: string[];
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
  declared,
  unresolved = [],
  createDeclared,
}: Props) {
  const form = Form.useFormInstance();
  const picked: string[] = Form.useWatch("upstream", form) ?? [];
  const list = useFetch(() => (app ? jobsApi.list({ app, pageSize: 200 }) : Promise.resolve(null)), [app]);
  // 应用换了、新列表还没回来时不算：此时 data 是上一个应用的任务，不能选作上游
  const busy = !!app && (list.loading || list.stale);

  const options = useMemo(() => {
    const seen = new Map<string, Option>();
    (list.stale ? [] : (list.data?.items ?? [])).forEach((j) => {
      if (j.id !== selfId && j.name !== selfName) {
        seen.set(j.id, { id: j.id, name: j.name, title: j.title ?? "", enabled: j.enabled, missing: j.missing });
      }
    });
    upstream.forEach((u) => {
      if (!seen.has(u.jobId)) seen.set(u.jobId, { id: u.jobId, name: u.name, title: u.title ?? "", enabled: u.enabled, missing: u.missing });
    });
    return [...seen.values()];
  }, [list.data, list.stale, selfId, selfName, upstream]);

  // 上游任务和触发条件各自记录是否在控制台修改过；「恢复代码中的值」一次恢复两项
  const upOverridden = overridden.includes("upstream");
  const modeOverridden = overridden.includes("depMode");
  const depOverridden = upOverridden || modeOverridden;
  const depReverted = reverted.includes("upstream");
  const revertLink =
    depOverridden && !depReverted && onRevert ? (
      <a
        onClick={(e) => {
          e.preventDefault();
          onRevert("upstream");
        }}
      >
        恢复代码中的值
      </a>
    ) : undefined;
  // 在控制台改过上游的来自代码的任务：列出代码中声明的上游，便于对照
  const codeDeclared =
    declared && upOverridden ? <span>代码中声明：{declared.length ? declared.join("、") : "代码中未声明"}</span> : undefined;
  // 上游任务还跟着代码走时：未生效的声明（上游未注册、形成循环依赖）单独提示
  const follows = !!declared && !upOverridden && !depReverted;
  const missing = unresolved.filter((u) => u.reason === "missing").map((u) => u.name);
  const cycles = unresolved.filter((u) => u.reason === "cycle").map((u) => u.name);
  const notes: string[] = [];
  if (depOverridden && !depReverted) {
    if (upOverridden && modeOverridden) notes.push("上游任务和触发条件已在控制台修改，以控制台为准。");
    else if (upOverridden) notes.push("上游任务已在控制台修改，以控制台为准；触发条件仍随代码中的声明。");
    else notes.push("触发条件已在控制台修改，以控制台为准；上游任务仍随代码中的声明。");
  } else if (declared?.length) {
    notes.push("上游任务和触发条件由代码声明，在控制台修改后以控制台为准。");
  }
  const note = notes.length > 0 || (follows && unresolved.length > 0);

  const hasUpstream = picked.length > 0;
  // 新建任务：代码中声明了上游任务而此处尚未选择；选择后以此处所选为准，提示随之消失
  const createNote = !!createDeclared && createDeclared.length > 0 && picked.length === 0;
  const extraNote = note || downstream.length > 0 || createNote;

  return (
    <>
      <div className="form-section">任务依赖</div>
      <Form.Item
        name="upstream"
        label="上游任务"
        extra={
          revertLink || codeDeclared ? (
            <span style={{ display: "flex", gap: 16, flexWrap: "wrap" }}>
              {revertLink}
              {codeDeclared}
            </span>
          ) : (
            "同一个应用的其他任务，最多 20 个"
          )
        }
      >
        <Select
          mode="multiple"
          showSearch
          allowClear
          maxCount={20}
          optionFilterProp="search"
          placeholder={app ? "搜索并选择任务" : "请先选择应用"}
          disabled={!app || depReverted}
          loading={busy}
          options={options.map((o) => ({ value: o.id, search: `${o.title} ${o.name}`, label: optionLabel(o) }))}
          notFoundContent={app ? busy ? <Spin size="small" /> : "暂无其他任务" : "请先选择应用"}
        />
      </Form.Item>
      <Form.Item
        name="depMode"
        label="触发条件"
        style={{ marginBottom: extraNote ? undefined : 0 }}
        extra={hasUpstream ? undefined : "请先选择上游任务"}
      >
        <ChoiceList options={DEP_MODES} disabled={!hasUpstream || depReverted} />
      </Form.Item>
      {note && (
        <Form.Item style={{ marginBottom: downstream.length > 0 ? undefined : 0 }}>
          <div className="faint">
            {notes.map((n) => (
              <div key={n}>{n}</div>
            ))}
            {follows && missing.length > 0 && <div style={{ color: "var(--tl-warn)" }}>未注册：{missing.join("、")}（注册后自动生效）</div>}
            {follows && cycles.length > 0 && <div style={{ color: "var(--tl-warn)" }}>循环依赖：{cycles.join("、")}，不生效</div>}
          </div>
        </Form.Item>
      )}
      {createNote && (
        <Form.Item style={{ marginBottom: 0 }}>
          <div className="faint">代码中声明了上游任务：{createDeclared.join("、")}，不选上游任务时按代码中的声明连上。</div>
        </Form.Item>
      )}
      {downstream.length > 0 && (
        <Form.Item label="下游任务" style={{ marginBottom: 0 }}>
          <div className="faint">{downstream.map((d) => d.name).join("、")}</div>
        </Form.Item>
      )}
    </>
  );
}
