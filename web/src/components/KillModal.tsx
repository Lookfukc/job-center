import { useEffect, useState } from "react";
import { Alert, App, Input, Modal } from "antd";
import { runsApi } from "@/api";
import { errorMessage } from "@/api/request";
import type { RunView } from "@/types";

interface Props {
  run: RunView | null;
  onClose: () => void;
  // 终止成功后调用，外面用来刷新列表
  onDone: () => void;
}

// 终止一次还在排队或还在跑的执行。原因会记在这条执行上。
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
      message.error(errorMessage(e, "没终止成"));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      title="终止这次执行？"
      open={!!run}
      onCancel={onClose}
      okText="终止"
      okButtonProps={{ danger: true }}
      cancelText="算了"
      confirmLoading={submitting}
      onOk={kill}
      destroyOnHidden
    >
      <div className="form-stack">
        {run?.status === "running" && (
          <Alert
            type="warning"
            showIcon
            message="正在跑的任务会被打断：执行器取消它，任务自己的清理逻辑能不能做完，要看任务怎么写的。"
          />
        )}
        <div className="faint">
          <span className="mono">{run?.id.slice(0, 12)}</span> · {run?.app} / {run?.jobName}
        </div>
        <div>
          <div className="field-label" style={{ marginBottom: 6 }}>
            原因（会记在这条执行上，可以不填）
          </div>
          <Input.TextArea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} placeholder="比如：参数填错了" />
        </div>
      </div>
    </Modal>
  );
}
