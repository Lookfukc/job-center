import { useEffect, useState } from "react";

// 按间隔触发页面重新渲染，使页面上的相对时间（「3 分钟后」「刚刚」）保持更新。
export function useClock(intervalMs = 5_000) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(id);
  }, [intervalMs]);
  return now;
}
