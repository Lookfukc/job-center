import { useCallback } from "react";
import { useSearchParams } from "react-router-dom";

/**
 * 筛选条件保存在地址栏中：刷新、后退、分享链接后均可保留。
 * 返回当前查询参数和修改参数的函数：设置值表示修改，传递 null 或空串表示删除。
 * 修改不写入浏览器历史（后退不会逐个回到每个筛选条件）。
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
