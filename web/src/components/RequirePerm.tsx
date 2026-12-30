import type { ReactNode } from "react";
import { Link, Navigate } from "react-router-dom";
import { Result, Spin } from "antd";
import { useAuthStore } from "@/stores";
import { useCan } from "@/hooks/useCan";

interface Props {
  /** 进这一页要有的功能；不给就登录了就能进 */
  perm?: string;
  /** 只有管理员能进 */
  admin?: boolean;
  children: ReactNode;
}

/** 按登录账号的权限决定这一页给不给他看。菜单里已经看不到没权限的页面，这里是直接敲地址时兜底。 */
export default function RequirePerm({ perm, admin, children }: Props) {
  const { can, isAdmin, pages } = useCan();
  const ok = admin ? isAdmin : perm ? can(perm) : true;
  if (ok) return <>{children}</>;
  return (
    <Result
      status="403"
      title="没有权限"
      subTitle={admin ? "只有管理员能打开这一页。" : "这个账号不能打开这一页。需要的话，请管理员在「用户管理」的菜单权限里给它勾上。"}
      extra={<Link to={pages[0]?.path ?? "/password"}>回到{pages[0]?.title ?? "修改密码"}</Link>}
    />
  );
}

/** 首页：跳到这个账号能打开的第一个页面。账号资料还没取到时先等一下，免得跳错。 */
export function HomeRedirect() {
  const token = useAuthStore((s) => s.access_token);
  const user = useAuthStore((s) => s.user);
  const { pages } = useCan();
  if (!token) return <Navigate to="/login" replace />;
  // 升级前留在浏览器里的旧资料没有角色这一栏：容器会去重新取，这里等它回来
  if (!user || typeof user.role !== "string") {
    return (
      <div className="page-loading">
        <Spin />
      </div>
    );
  }
  return <Navigate to={pages[0]?.path ?? "/password"} replace />;
}
