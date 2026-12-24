import { useEffect, useMemo, useState } from "react";
import { Alert, Button, Form, Input } from "antd";
import { ClockCircleOutlined, LockOutlined, MoonOutlined, SunOutlined, UserOutlined } from "@ant-design/icons";
import { useLocation, useNavigate } from "react-router-dom";
import dayjs from "dayjs";
import { authApi } from "@/api";
import { errorMessage } from "@/api/request";
import { useTheme } from "@/hooks/useTheme";
import { useAuthStore } from "@/stores";
import "./index.scss";

type Kind = "ok" | "warn" | "fail";

// 一根柱子：at 是距 0 点的分钟数
interface Bar {
  at: number;
  height: number;
  kind: Kind;
}

const DAY = 24 * 60;

// 刻度条上的柱子。只是示意「一天里任务陆陆续续地跑」，不是真实数据：
// 用固定的种子生成，每次打开都一样。
function makeBars(): Bar[] {
  let seed = 20261224;
  const next = () => {
    seed = (seed * 1664525 + 1013904223) >>> 0;
    return seed / 4294967296;
  };
  const bars: Bar[] = [];
  for (let at = 14; at < 1428 && bars.length < 110; ) {
    const kind: Kind = next() < 0.82 ? "ok" : next() < 0.6 ? "warn" : "fail";
    bars.push({ at, height: 12 + Math.round(next() * 36), kind });
    // 每隔一阵连着来几下：一批任务同时到点
    if (next() < 0.22) {
      for (let i = 1; i <= 2 && bars.length < 110; i++) {
        bars.push({ at: at + i, height: 12 + Math.round(next() * 28), kind: "ok" });
      }
      at += 2;
    }
    at += 6 + Math.round(next() * 20);
  }
  return bars;
}

const BARS = makeBars();
const HOURS = [0, 4, 8, 12, 16, 20, 24];

// 每秒走一次的表：刻度条上的「现在」跟着它走
function useClock() {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(new Date()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  return now;
}

function Login() {
  const navigate = useNavigate();
  const location = useLocation();
  const { isDark, setTheme } = useTheme();
  const loggedIn = useAuthStore((s) => s.isAuthenticated());
  const setTokens = useAuthStore((s) => s.setTokens);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const now = useClock();

  // 登录完回原来的页面；只认站内的路径
  const from = useMemo(() => {
    const f = new URLSearchParams(location.search).get("from");
    return f && f.startsWith("/") && !f.startsWith("//") ? f : "/overview";
  }, [location.search]);

  useEffect(() => {
    if (loggedIn) navigate(from, { replace: true });
  }, [loggedIn, from, navigate]);

  const onFinish = async (values: { userName: string; password: string }) => {
    setLoading(true);
    setError("");
    try {
      const tokens = await authApi.login({ userName: values.userName, password: values.password });
      setTokens(tokens);
      navigate(from, { replace: true });
    } catch (err) {
      setError(errorMessage(err, "登录失败"));
    } finally {
      setLoading(false);
    }
  };

  const minuteOfDay = now.getHours() * 60 + now.getMinutes() + now.getSeconds() / 60;
  const pct = (at: number) => `${Math.min(99.4, Math.max(0.4, (at / DAY) * 100))}%`;
  const time = dayjs(now).format("HH:mm:ss");
  const toggleTheme = (
    <button
      type="button"
      className="login-theme"
      title={isDark ? "切换到浅色" : "切换到深色"}
      aria-label={isDark ? "切换到浅色" : "切换到深色"}
      onClick={() => setTheme(isDark ? "light" : "dark")}
    >
      {isDark ? <SunOutlined /> : <MoonOutlined />}
    </button>
  );

  return (
    <div className="login">
      <section className="login-ink">
        <div className="login-brand">
          <span className="login-mark">
            <ClockCircleOutlined />
          </span>
          <span className="login-brand-name">Job Center</span>
          <span className="login-brand-sub">调度中心</span>
        </div>

        <div className="login-hero">
          <h1 className="login-title">
            到点就跑，
            <br />
            <span>每一次都有据可查。</span>
          </h1>
          <p className="login-lead">任务在代码里声明，在页面上管理。定时、重试、路由、日志，都记在同一处。</p>

          <div className="login-rail" aria-hidden="true">
            <div className="login-rail-grid">
              {HOURS.slice(0, -1).map((h) => (
                <i key={h} />
              ))}
            </div>
            <div className="login-rail-bars">
              {BARS.map((b, i) => (
                <i
                  key={i}
                  className={`login-bar ${b.kind}${b.at > minuteOfDay ? " is-future" : ""}`}
                  style={{ left: pct(b.at), height: b.height, "--i": i } as React.CSSProperties}
                />
              ))}
            </div>
            <div className="login-rail-now" style={{ left: pct(minuteOfDay) }}>
              <span>{dayjs(now).format("HH:mm")}</span>
            </div>
            <div className="login-rail-hours">
              {HOURS.map((h, i) => (
                <span key={h} className={i === 0 ? "first" : i === HOURS.length - 1 ? "last" : undefined} style={{ left: `${(h / 24) * 100}%` }}>
                  {String(h).padStart(2, "0")}
                </span>
              ))}
            </div>
          </div>

          <ul className="login-legend">
            <li>
              <i className="ok" />
              成功
            </li>
            <li>
              <i className="warn" />
              重试
            </li>
            <li>
              <i className="fail" />
              失败
            </li>
            <li className="login-rail-cap">一天的执行分布 · 示意</li>
          </ul>
        </div>

        <div className="login-foot">
          <span className="login-clock">
            本地时间 <b>{time}</b>
          </span>
          {toggleTheme}
        </div>
      </section>

      <section className="login-paper">
        <div className="login-box">
          <h2 className="login-h2">登录</h2>
          <p className="login-h2sub">用管理员账号进入调度中心</p>

          {error && <Alert className="login-error" type="error" showIcon message={error} role="alert" />}

          <Form layout="vertical" requiredMark={false} onFinish={onFinish} disabled={loading} autoComplete="on">
            <Form.Item name="userName" label="用户名" rules={[{ required: true, whitespace: true, message: "请输入用户名" }]}>
              <Input prefix={<UserOutlined />} placeholder="用户名" autoComplete="username" size="large" autoFocus />
            </Form.Item>
            <Form.Item name="password" label="密码" rules={[{ required: true, message: "请输入密码" }]}>
              <Input.Password prefix={<LockOutlined />} placeholder="密码" autoComplete="current-password" size="large" />
            </Form.Item>
            <Button className="login-submit" type="primary" htmlType="submit" size="large" block loading={loading}>
              登录
            </Button>
          </Form>

          <p className="login-note">只有管理员能登录。登录状态只保留到关掉这个标签页。</p>
        </div>
      </section>
    </div>
  );
}

export default Login;
