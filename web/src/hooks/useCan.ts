import { useMemo } from "react";
import { useAuthStore } from "@/stores";
import { canUser, isAdminUser, PERM_PAGES, perm } from "@/perms";

/** 当前登录用户的权限。can(功能编号) 决定按钮是否显示；pages 为其可访问的页面。 */
export function useCan() {
  const user = useAuthStore((s) => s.user);
  return useMemo(
    () => ({
      user,
      isAdmin: isAdminUser(user),
      can: (id: string) => canUser(user, id),
      pages: PERM_PAGES.filter((p) => canUser(user, perm(p.key, "view"))),
    }),
    [user],
  );
}
