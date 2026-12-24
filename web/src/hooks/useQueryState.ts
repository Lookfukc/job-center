import { useCallback } from "react";
import { useSearchParams } from "react-router-dom";

/**
 * 筛选条件放在地址栏里：刷新、后退、把链接发给别人都不会丢。
 * 返回当前的查询参数，和改参数的函数：给值就是改，给 null 或空串就是删掉。
 * 改动不进浏览器历史（按后退不会一步步退回每个筛选条件）。
 */
export function useQueryState(): [URLSearchParams, (patch: Record<string, string | null | undefined>) => void] {
  const [params, setParams] = useSearchParams();

  const patch = useCallback(
    (next: Record<string, string | null | undefined>) => {
      setParams(
        (prev) => {
          const p = new URLSearchParams(prev);
          Object.entries(next).forEach(([k, v]) => {
            if (v === null || v === undefined || v === "") p.delete(k);
            else p.set(k, v);
          });
          return p;
        },
        { replace: true },
      );
    },
    [setParams],
  );

  return [params, patch];
}
