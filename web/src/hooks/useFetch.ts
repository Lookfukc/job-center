import { useCallback, useEffect, useRef, useState } from "react";
import { errorMessage } from "@/api/request";

interface Options<T> {
  /** 自动刷新的间隔（毫秒）；不指定则不自动刷新 */
  interval?: number;
  /** 仅在返回真时才自动刷新（例如数据仍为「执行中」）；每次获取新数据后都会重新判断 */
  poll?: (data: T | null) => boolean;
}

// 请求一次接口数据，可按间隔自动刷新。loading 仅在尚无数据时为真：自动刷新时页面不闪烁。
// deps 变化时重新请求（如筛选条件）；fetcher 每次渲染均可传入新的函数。
export function useFetch<T>(fetcher: () => Promise<T>, deps: unknown[], opts: Options<T> = {}) {
  const fetcherRef = useRef(fetcher);
  fetcherRef.current = fetcher;

  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [tick, setTick] = useState(0);

  const refresh = useCallback(() => setTick((t) => t + 1), []);

  useEffect(() => {
    let alive = true;
    fetcherRef
      .current()
      .then((d) => {
        if (!alive) return;
        setData(d);
        setError("");
      })
      .catch((err) => {
        if (alive) setError(errorMessage(err, "加载失败"));
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick]);

  // 每次请求完成（tick 变化）后间隔 interval 再请求下一次；poll 返回假时停止
  const { interval, poll } = opts;
  const on = !!interval && (!poll || poll(data));
  useEffect(() => {
    if (!on || !interval) return;
    const id = window.setTimeout(refresh, interval);
    return () => window.clearTimeout(id);
  }, [on, interval, tick, refresh]);

  return { data, error, loading, refresh };
}
