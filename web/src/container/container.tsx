import { Avatar, Dropdown, Layout, Menu, type MenuProps, Spin } from "antd";
import {
  ApartmentOutlined,
  BarChartOutlined,
  BellOutlined,
  ClockCircleOutlined,
  ClusterOutlined,
  DashboardOutlined,
  FileTextOutlined,
  HistoryOutlined,
  KeyOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MoonOutlined,
  ScheduleOutlined,
  SettingOutlined,
  SunOutlined,
  TeamOutlined,
} from "@ant-design/icons";
import { Outlet, useLocation, useNavigate } from "react-router-dom";
import {Suspense, useEffect, useState, type ReactNode, useRef} from "react";
import { authApi } from "@/api";
import { useAuthStore } from "@/stores";
import { useCan } from "@/hooks/useCan";
import { useTheme } from "@/hooks/useTheme";
import { PERM_PAGES, perm } from "@/perms";
import "@/pages/console.scss";
import "./container.scss";

const { Header, Sider, Content } = Layout;

// 菜单项的图标。菜单项定义在 perms.ts 中，按登录用户的权限筛选。
const ICONS: Record<string, ReactNode> = {
  overview: <DashboardOutlined />,
  jobs: <ScheduleOutlined />,
  dependencies: <ApartmentOutlined />,
  runs: <HistoryOutlined />,
  executors: <ClusterOutlined />,
  alerts: <BellOutlined />,
  "alert-settings": <SettingOutlined />,
  report: <BarChartOutlined />,
  audit: <FileTextOutlined />,
};

function Container() {
  const navigate = useNavigate();
  const location = useLocation();
  const [collapsed, setCollapsed] = useState(false);
  const [openKeys, setOpenKeys] = useState<string[]>([]);
  const { user, access_token, setUser, setLogout } = useAuthStore();
  const { isDark, setTheme } = useTheme();
  const { can, isAdmin } = useCan();
  const contentRef = useRef<HTMLDivElement>(null);

  // 当前用户可访问的页面
  const usersItem = { key: "/users", label: "用户管理", icon: <TeamOutlined /> };
  const menu: { key: string; label: string; icon: ReactNode }[] = PERM_PAGES.filter((p) => can(perm(p.key, "view"))).flatMap((p) => {
    const item = { key: p.path, label: p.title, icon: ICONS[p.key] };
    return isAdmin && p.key === "report" ? [item, usersItem] : [item];
  });

  // 内容区独立滚动，切换页面后滚动回顶部
  useEffect(() => {
    contentRef.current?.scrollTo({ top: 0 });
  }, [location.pathname]);

  useEffect(() => {
    // 升级前保留在浏览器中的资料没有角色字段：重新获取
    if (!access_token || (user && typeof user.role === "string")) return;
    authApi
      .profile()
      .then((p) => setUser(p))
      .catch(() => {});
  }, [access_token, user, setUser]);

  const onMenuClick: MenuProps["onClick"] = (e) => navigate(e.key);

  // 菜单高亮：执行详情归属于「执行记录」
  const selectedKey = menu.find((m) => location.pathname === m.key || location.pathname.startsWith(m.key + "/"))?.key ?? location.pathname;

  const onLogout = async () => {
    try {
      await authApi.logout();
    } catch {
      // 中心无法作废令牌时也不阻止退出：本地登录状态照常清除
    }
    setLogout();
    navigate("/login", { replace: true });
  };

  return (
    <Layout className="container-layout">
      <Header className="container-header">
        <div className="header-left">
          <span className="logo-mark">
            <ClockCircleOutlined />
          </span>
          <span className="logo-text">调度中心</span>
        </div>
        <div className="header-right">
          {/* 主题切换 */}
          <button
            className="theme-toggle"
            title={isDark ? "切换到浅色" : "切换到深色"}
            aria-label={isDark ? "切换到浅色" : "切换到深色"}
            onClick={() => setTheme(isDark ? "light" : "dark")}
          >
            {isDark ? <SunOutlined /> : <MoonOutlined />}
          </button>
          <Dropdown
            trigger={["click"]}
            placement="bottomRight"
            menu={{
              items: [
                {
                  key: "password",
                  icon: <KeyOutlined />,
                  label: "修改密码",
                  onClick: () => navigate("/password"),
                },
                { type: "divider" },
                { key: "logout", icon: <LogoutOutlined />, label: "退出登录", onClick: onLogout },
              ],
            }}
          >
            <div className="header-user">
              <Avatar size={28} className="header-avatar">
                {(user?.userName || "?").charAt(0).toUpperCase()}
              </Avatar>
              <span>{user?.userName || "管理员"}</span>
            </div>
          </Dropdown>
        </div>
      </Header>
      <Layout>
        <Sider
          className="container-sider"
          theme={isDark ? "dark" : "light"}
          collapsible
          collapsed={collapsed}
          onCollapse={setCollapsed}
          width={200}
          trigger={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
        >
          <Menu
            theme={isDark ? "dark" : "light"}
            mode="inline"
            selectedKeys={[selectedKey]}
            openKeys={openKeys}
            onOpenChange={setOpenKeys}
            items={menu}
            onClick={onMenuClick}
          />
        </Sider>
        <Content className="container-content">
          <Suspense fallback={<div className="page-loading"><Spin /></div>}>
            <Outlet key={location.pathname} />
          </Suspense>
        </Content>
      </Layout>
    </Layout>
  );
}

export default Container;
