import { App as AntdApp, ConfigProvider, theme as antdTheme } from "antd";
import zhCN from "antd/locale/zh_CN";
import { RouterProvider } from "react-router-dom";
import router from "./router";
import { ThemeProvider, useThemeContext } from "./contexts/ThemeContext";

// antd 主题随全局主题切换：深空深色 / 云白浅色
function ThemedApp() {
  const { isDark } = useThemeContext();

  return (
    <ConfigProvider
      locale={zhCN}
      theme={{
        algorithm: isDark ? antdTheme.darkAlgorithm : antdTheme.defaultAlgorithm,
        token: isDark
          ? {
              colorPrimary: "#2457F5",
              borderRadius: 8,
              // 暗色基调向深空蓝靠拢
              colorBgContainer: "#0d1a2e",
              colorBgElevated: "#10203a",
              colorBgLayout: "#060d1a",
              colorBorder: "rgba(36, 87, 245, 0.25)",
              colorBorderSecondary: "rgba(36, 87, 245, 0.14)",
              colorText: "#eaf1fe",
              colorTextSecondary: "rgba(234, 241, 254, 0.65)",
            }
          : {
              colorPrimary: "#2457F5",
              borderRadius: 8,
              colorBgLayout: "#f5f7fb",
            },
      }}
    >
      <AntdApp>
        <RouterProvider router={router} />
      </AntdApp>
    </ConfigProvider>
  );
}

function App() {
  return (
    <ThemeProvider>
      <ThemedApp />
    </ThemeProvider>
  );
}

export default App;
