import { Avatar, Dropdown, Layout, Menu, type MenuProps, Spin } from "antd";
import {
  BarChartOutlined,
  ClockCircleOutlined,
  ClusterOutlined,
  DashboardOutlined,
  HistoryOutlined,
  KeyOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MoonOutlined,
  ScheduleOutlined,
  SunOutlined,
} from "@ant-design/icons";
import { Outlet, useLocation, useNavigate } from "react-router-dom";
import {Suspense, useEffect, useState, type ReactNode, useRef} from "react";
import { authApi } from "@/api";
import { useAuthStore } from "@/stores";
import { useTheme } from "@/hooks/useTheme";
import "@/pages/console.scss";
import "./container.scss";

const { Header, Sider, Content } = Layout;

// 左侧菜单
const MENU: { key: string; label: string; icon: ReactNode }[] = [
  { key: "/overview", label: "概览", icon: <DashboardOutlined /> },
  { key: "/jobs", label: "任务", icon: <ScheduleOutlined /> },
  { key: "/runs", label: "执行记录", icon: <HistoryOutlined /> },
  { key: "/executors", label: "执行器", icon: <ClusterOutlined /> },
  { key: "/report", label: "报表", icon: <BarChartOutlined /> },
];

function Container() {
  const navigate = useNavigate();
  const location = useLocation();
  const [collapsed, setCollapsed] = useState(false);
  const [openKeys, setOpenKeys] = useState<string[]>([]);
  const { user, access_token, setUser, setLogout } = useAuthStore();
  const { isDark, setTheme } = useTheme();
  const contentRef = useRef<HTMLDivElement>(null);

  // 内容区自己滚动，切换页面后把它拉回顶部
  useEffect(() => {
    contentRef.current?.scrollTo({ top: 0 });
  }, [location.pathname]);

  useEffect(() => {
    if (!access_token || user) return;
    authApi
      .profile()
      .then((p) => setUser(p))
      .catch(() => {});
  }, [access_token, user, setUser]);

  const onMenuClick: MenuProps["onClick"] = (e) => navigate(e.key);

  // 菜单高亮：执行详情归到「执行记录」
  const selectedKey = MENU.find((m) => location.pathname === m.key || location.pathname.startsWith(m.key + "/"))?.key ?? location.pathname;

  const onLogout = async () => {
    try {
      await authApi.logout();
    } catch {
      // 中心那边作废不了也不拦着退出：本地的登录态照清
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
            items={MENU}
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
