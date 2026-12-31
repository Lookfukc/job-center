import { useEffect, useState } from "react";
import { Alert, App, Input, Modal } from "antd";
import { runsApi } from "@/api";
import { errorMessage } from "@/api/request";
import type { RunView } from "@/types";

interface Props {
  run: RunView | null;
  onClose: () => void;
  // 终止成功后调用，供外部刷新列表
  onDone: () => void;
}

// 终止一次待执行或执行中的执行。原因记录在该次执行中。
export function KillModal({ run, onClose, onDone }: Props) {
  const [reason, setReason] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const { message } = App.useApp();

  useEffect(() => {
    if (run) setReason("");
  }, [run]);

  const kill = async () => {
    if (!run) return;
    setSubmitting(true);
    try {
      await runsApi.kill(run.id, reason.trim() || undefined);
      message.success("已终止");
      onDone();
      onClose();
    } catch (e) {
      message.error(errorMessage(e, "终止失败"));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      title="确认终止该次执行？"
      open={!!run}
      onCancel={onClose}
      okText="终止"
      okButtonProps={{ danger: true }}
      cancelText="取消"
      confirmLoading={submitting}
      onOk={kill}
      destroyOnHidden
    >
      <div className="form-stack">
        {run?.status === "running" && (
          <Alert
            type="warning"
            showIcon
            message="执行中的任务会被中断：执行器取消该任务，任务自身的清理逻辑能否完成取决于任务的实现。"
          />
        )}
        <div className="faint">
          <span className="mono">{run?.id.slice(0, 12)}</span> · {run?.app} / {run?.jobName}
        </div>
        <div>
          <div className="field-label" style={{ marginBottom: 6 }}>
            原因（记录在该次执行中，可留空）
          </div>
          <Input.TextArea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} placeholder="例如：参数填写错误" />
        </div>
      </div>
    </Modal>
  );
}
