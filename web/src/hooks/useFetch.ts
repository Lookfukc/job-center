import { useCallback, useEffect, useRef, useState } from "react";
import { errorMessage } from "@/api/request";

interface Options<T> {
  /** 自动刷新的间隔（毫秒）；不给就不自动刷新 */
  interval?: number;
  /** 只在它返回真的时候才自动刷新（比如数据还在「执行中」）；每次拿到新数据都会再问一遍 */
  poll?: (data: T | null) => boolean;
}

// 取一次接口数据，可以按间隔自动刷新。loading 只在还没有数据的时候为真：自动刷新时页面不闪。
// deps 里的东西变了就重新取（比如筛选条件）；fetcher 每次渲染都可以传一个新的函数。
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

  // 每次取完（tick 变了）隔 interval 再取下一次；poll 说不用刷了就停
  const { interval, poll } = opts;
  const on = !!interval && (!poll || poll(data));
  useEffect(() => {
    if (!on || !interval) return;
    const id = window.setTimeout(refresh, interval);
    return () => window.clearTimeout(id);
  }, [on, interval, tick, refresh]);

  return { data, error, loading, refresh };
}
