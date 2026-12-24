import { Avatar, Dropdown, Layout, Menu, type MenuProps, Spin } from "antd";
import {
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
import { Suspense, useEffect, useState, type ReactNode } from "react";
import { authApi } from "@/api";
import { useAuthStore } from "@/stores";
import TagsBar from "@/components/TagsBar";
import { useTabContextMenu } from "@/hooks/useTabContextMenu";
import { useTheme } from "@/hooks/useTheme";
import "@/pages/console.scss";
import "./container.scss";

const { Header, Sider, Content } = Layout;

// 左侧菜单。页面的标题也从这张表里取。
const MENU: { key: string; label: string; icon: ReactNode }[] = [
  { key: "/overview", label: "概览", icon: <DashboardOutlined /> },
  { key: "/jobs", label: "任务", icon: <ScheduleOutlined /> },
  { key: "/runs", label: "执行记录", icon: <HistoryOutlined /> },
  { key: "/executors", label: "执行器", icon: <ClusterOutlined /> },
];

const TITLES: Record<string, string> = {
  ...Object.fromEntries(MENU.map((m) => [m.key, m.label])),
  "/password": "修改密码",
};

interface TabItem {
  key: string;
  label: string;
  closable?: boolean;
}

const HOME_TAB: TabItem = { key: "/overview", label: "概览", closable: false };

// 路径对应的标签标题：执行详情每一笔一个标签
function titleOf(path: string): string | undefined {
  if (TITLES[path]) return TITLES[path];
  if (/^\/runs\/[^/]+$/.test(path)) return "执行详情";
  return undefined;
}

function Container() {
  const navigate = useNavigate();
  const location = useLocation();
  const [collapsed, setCollapsed] = useState(false);
  const [openKeys, setOpenKeys] = useState<string[]>([]);
  const [tabs, setTabs] = useState<TabItem[]>([HOME_TAB]);
  // 局部刷新：改变它重挂载当前页面组件，不动整个应用
  const [refreshKey, setRefreshKey] = useState(0);
  const { user, access_token, setUser, setLogout } = useAuthStore();
  const { isDark, setTheme } = useTheme();

  useEffect(() => {
    if (!access_token || user) return;
    authApi
      .profile()
      .then((p) => setUser(p))
      .catch(() => {});
  }, [access_token, user, setUser]);

  useEffect(() => {
    const path = location.pathname;
    const title = titleOf(path);
    if (!title) return;
    setTabs((prev) => (prev.some((t) => t.key === path) ? prev : [...prev, { key: path, label: title }]));
  }, [location.pathname]);

  const closeTabs = (keys: string[]) => {
    setTabs((prev) => {
      const next = prev.filter((t) => !keys.includes(t.key));
      // 当前页被关掉时 回到最后一个标签
      if (keys.includes(location.pathname)) {
        navigate(next.length ? next[next.length - 1].key : HOME_TAB.key);
      }
      return next;
    });
  };

  const { menuVisible, menuPosition, showContextMenu, handleMenuClick, hideMenu } = useTabContextMenu(
    [HOME_TAB],
    (key) => closeTabs([key]),
    closeTabs,
    // 右键的标签不是当前页就先切过去（路由切换本身会重挂载） 否则改 key 重挂载当前页
    (tabKey) => {
      if (tabKey !== location.pathname) {
        navigate(tabKey);
      } else {
        setRefreshKey((k) => k + 1);
      }
    },
  );

  // 点击任意处收起右键菜单
  useEffect(() => {
    document.addEventListener("click", hideMenu);
    return () => document.removeEventListener("click", hideMenu);
  }, [hideMenu]);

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
          <span className="logo-sub">Job Center</span>
        </div>
        <div className="header-right">
          {/* 主题切换：深空深色 / 云白浅色 */}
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
          <div className="tab-header">
            <TagsBar
              tabs={tabs}
              activeKey={location.pathname}
              onChange={(key) => navigate(key)}
              onEdit={(target, action) => {
                if (action === "remove") closeTabs([String(target)]);
              }}
              showContextMenu={showContextMenu}
              menuVisible={menuVisible}
              menuPosition={menuPosition}
              onMenuClick={(info) => handleMenuClick(info.key, tabs)}
            />
          </div>
          <Suspense fallback={<div className="page-loading"><Spin /></div>}>
            <Outlet key={`${location.pathname}-${refreshKey}`} />
          </Suspense>
        </Content>
      </Layout>
    </Layout>
  );
}

export default Container;
