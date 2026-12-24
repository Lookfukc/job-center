import { useState } from "react";
import { Alert, App, Button, Form, Input } from "antd";
import { KeyOutlined, LockOutlined } from "@ant-design/icons";
import { useNavigate } from "react-router-dom";
import { authApi } from "@/api";
import { errorMessage } from "@/api/request";
import { useAuthStore } from "@/stores";

interface Values {
  oldPassword: string;
  newPassword: string;
  confirm: string;
}

function ChangePassword() {
  const navigate = useNavigate();
  const { message } = App.useApp();
  const userName = useAuthStore((s) => s.user?.userName);
  const setLogout = useAuthStore((s) => s.setLogout);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  const onFinish = async (v: Values) => {
    setLoading(true);
    setError("");
    try {
      await authApi.changePassword(v.oldPassword, v.newPassword);
      // 改完密码所有登录都失效，直接回登录页
      setLogout();
      message.success("密码已修改，请用新密码重新登录");
      navigate("/login", { replace: true });
    } catch (err) {
      setError(errorMessage(err, "修改失败"));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">修改密码</h1>
          <p className="page-sub">当前账号 {userName || "—"}</p>
        </div>
      </div>

      <div className="panel form-card">
        <div className="panel-body">
          {error && <Alert className="notice" type="error" showIcon message={error} />}

          <Form layout="vertical" requiredMark={false} onFinish={onFinish} disabled={loading}>
            <Form.Item name="oldPassword" label="旧密码" rules={[{ required: true, message: "请输入旧密码" }]}>
              <Input.Password prefix={<LockOutlined />} autoComplete="current-password" />
            </Form.Item>

            <Form.Item
              name="newPassword"
              label="新密码"
              dependencies={["oldPassword"]}
              hasFeedback
              rules={[
                { required: true, whitespace: true, message: "新密码不能为空" },
                ({ getFieldValue }) => ({
                  validator: (_, v: string) =>
                    !v || v === getFieldValue("oldPassword") ? Promise.resolve() : Promise.reject(new Error("新密码要和旧密码不一样")),
                }),
              ]}
            >
              <Input.Password prefix={<KeyOutlined />} autoComplete="new-password" placeholder="不能为空，不能有空格" />
            </Form.Item>

            <Form.Item
              name="confirm"
              label="确认新密码"
              dependencies={["newPassword"]}
              hasFeedback
              rules={[
                { required: true, message: "再输一次新密码" },
                ({ getFieldValue }) => ({
                  validator: (_, v: string) =>
                    !v || v === getFieldValue("newPassword") ? Promise.resolve() : Promise.reject(new Error("两次输入的新密码不一样")),
                }),
              ]}
            >
              <Input.Password prefix={<KeyOutlined />} autoComplete="new-password" />
            </Form.Item>

            <div className="form-actions">
              <Button type="primary" htmlType="submit" loading={loading}>
                保存
              </Button>
            </div>
            <p className="form-hint">改完之后所有登录都会失效，需要用新密码重新登录。</p>
          </Form>
        </div>
      </div>
    </div>
  );
}

export default ChangePassword;
