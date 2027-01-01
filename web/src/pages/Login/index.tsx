import { useEffect, useMemo, useState } from "react";
import type { CSSProperties } from "react";
import { Alert, Button, Form, Input } from "antd";
import { ClockCircleOutlined, LockOutlined, MoonOutlined, SunOutlined, UserOutlined } from "@ant-design/icons";
import { useLocation, useNavigate } from "react-router-dom";
import dayjs from "dayjs";
import { authApi } from "@/api";
import { errorMessage } from "@/api/request";
import { useClock } from "@/hooks/useClock";
import { useTheme } from "@/hooks/useTheme";
import { useAuthStore } from "@/stores";
import "./index.scss";

const DAY = 24 * 60;
const WEEKDAYS = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];

// 24 小时表盘画在 400×400 的 viewBox 里：圆心 (200, 200)，外圈半径 186
const C = 200;
const R = 186;
const TAU = Math.PI * 2;

// 一天里的第几分钟，写成 15h 08m
function duration(mins: number): string {
  return `${Math.floor(mins / 60)}h ${String(Math.floor(mins % 60)).padStart(2, "0")}m`;
}

// 「一天里的第几分钟」落在半径 r 的圆周上的点。00:00 在正上方，顺时针走。
function polar(mins: number, r: number): { x: number; y: number } {
  const a = (mins / DAY) * TAU - Math.PI / 2;
  return { x: C + Math.cos(a) * r, y: C + Math.sin(a) * r };
}

// 表盘：96 道刻度、三圈参考线、已经过去的弧、指向「现在」的针、四个整点数字，中间是时间
function Dial({ now, minuteOfDay }: { now: Date; minuteOfDay: number }) {
  const circumference = TAU * R;
  const len = (minuteOfDay / DAY) * circumference;
  const tip = polar(minuteOfDay, R);
  const handFrom = polar(minuteOfDay, 84);
  const handTo = polar(minuteOfDay, 168);
  const time = dayjs(now).format("HH:mm");
  const sec = dayjs(now).format("ss");
  const pct = ((minuteOfDay / DAY) * 100).toFixed(1);

  return (
    <div className="login-dial">
      <svg viewBox="0 0 400 400" className="login-dial-svg" role="img" aria-label={`现在是 ${time}:${sec}`}>
        {/* 每 15 分钟一道刻度，整点的更长更亮 */}
        {Array.from({ length: 96 }, (_, i) => {
          const at = (i / 96) * DAY;
          const major = i % 4 === 0;
          const p1 = polar(at, major ? 171 : 180);
          const p2 = polar(at, R);
          return <line key={i} className={major ? "tick major" : "tick"} x1={p1.x} y1={p1.y} x2={p2.x} y2={p2.y} />;
        })}
        <circle className="ring outer" cx={C} cy={C} r={R} />
        <circle className="ring inner" cx={C} cy={C} r={166} />
        <circle className="ring core" cx={C} cy={C} r={80} />

        {/* 今天已经过去的时间：外圈上亮着的一段弧，从 00:00 画到「现在」 */}
        <circle
          className="arc"
          cx={C}
          cy={C}
          r={R}
          transform={`rotate(-90 ${C} ${C})`}
          style={{ strokeDasharray: `${len} ${circumference}`, "--len": `${len}px` } as CSSProperties}
        />
        <line className="hand" x1={handFrom.x} y1={handFrom.y} x2={handTo.x} y2={handTo.y} />
        <circle className="tip" cx={tip.x} cy={tip.y} r={4} />

        {[0, 6, 12, 18].map((h) => {
          const p = polar(h * 60, 150);
          return (
            <text key={h} className="label" x={p.x} y={p.y} textAnchor="middle" dominantBaseline="central">
              {String(h).padStart(2, "0")}
            </text>
          );
        })}

        <text className="t-time" x={C} y={C + 4} textAnchor="middle">
          {time}
          <tspan className="t-sec" dx="5">
            :{sec}
          </tspan>
        </text>
        <text className="t-date" x={C} y={C + 24} textAnchor="middle" dominantBaseline="central">
          {dayjs(now).format("MM-DD")} {WEEKDAYS[now.getDay()]}
        </text>
        <text className="t-pct" x={C} y={C + 44} textAnchor="middle" dominantBaseline="central">
          今日已过 <tspan className="t-pct-n">{pct}%</tspan>
        </text>
      </svg>
    </div>
  );
}

function Login() {
  const navigate = useNavigate();
  const location = useLocation();
  const { isDark, setTheme } = useTheme();
  const loggedIn = useAuthStore((s) => s.isAuthenticated());
  const setTokens = useAuthStore((s) => s.setTokens);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const now = new Date(useClock(1000));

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

  // 表盘和读数全部由本地时钟算出来
  const minuteOfDay = now.getHours() * 60 + now.getMinutes() + now.getSeconds() / 60;
  const offset = -now.getTimezoneOffset();
  const tz = `UTC${offset < 0 ? "-" : "+"}${String(Math.floor(Math.abs(offset) / 60)).padStart(2, "0")}:${String(Math.abs(offset) % 60).padStart(2, "0")}`;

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
          <div className="login-instrument">
            <Dial now={now} minuteOfDay={minuteOfDay} />
            <dl className="login-readout">
              <div>
                <dt>已过</dt>
                <dd>{duration(minuteOfDay)}</dd>
              </div>
              <div>
                <dt>剩余</dt>
                <dd>{duration(DAY - minuteOfDay)}</dd>
              </div>
              <div>
                <dt>时区</dt>
                <dd>{tz}</dd>
              </div>
            </dl>
          </div>
        </div>

        <div className="login-foot">{toggleTheme}</div>
      </section>

      <section className="login-paper">
        <div className="login-box">
          <h2 className="login-h2">登录</h2>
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
        </div>
      </section>
    </div>
  );
}

export default Login;
