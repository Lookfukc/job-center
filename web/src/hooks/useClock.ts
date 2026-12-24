import { useEffect, useState } from "react";

// 每隔一段时间让页面重画一次，页面上的相对时间（「3 分钟后」「刚刚」）才不会停住。
export function useClock(intervalMs = 5_000) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(id);
  }, [intervalMs]);
  return now;
}
