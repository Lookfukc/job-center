import type { ReactNode } from "react";
import { Link, Navigate } from "react-router-dom";
import { Result, Spin } from "antd";
import { useAuthStore } from "@/stores";
import { useCan } from "@/hooks/useCan";

interface Props {
  /** 进入该页面所需的功能权限；不指定则登录后即可访问 */
  perm?: string;
  /** 仅管理员可访问 */
  admin?: boolean;
  children: ReactNode;
}

/** 按登录用户的权限决定是否显示该页面。无权限的页面已不在菜单中显示，此处用于直接输入地址访问时的权限校验。 */
export default function RequirePerm({ perm, admin, children }: Props) {
  const { can, isAdmin, pages } = useCan();
  const ok = admin ? isAdmin : perm ? can(perm) : true;
  if (ok) return <>{children}</>;
  return (
    <Result
      status="403"
      title="没有权限"
      subTitle={admin ? "仅管理员可访问该页面。" : "当前用户无权访问该页面。如需访问，请管理员在「用户管理」的菜单权限中勾选。"}
      extra={<Link to={pages[0]?.path ?? "/password"}>返回{pages[0]?.title ?? "修改密码"}</Link>}
    />
  );
}

/** 首页：跳转到当前用户可访问的第一个页面。用户资料尚未加载时先等待，避免跳转错误。 */
export function HomeRedirect() {
  const token = useAuthStore((s) => s.access_token);
  const user = useAuthStore((s) => s.user);
  const { pages } = useCan();
  if (!token) return <Navigate to="/login" replace />;
  // 升级前保留在浏览器中的资料没有角色字段：容器组件会重新获取，此处等待其返回
  if (!user || typeof user.role !== "string") {
    return (
      <div className="page-loading">
        <Spin />
      </div>
    );
  }
  return <Navigate to={pages[0]?.path ?? "/password"} replace />;
}
