import { App as AntdApp, ConfigProvider, theme as antdTheme } from "antd";
import type { ThemeConfig } from "antd";
import zhCN from "antd/locale/zh_CN";
import { RouterProvider } from "react-router-dom";
import router from "./router";
import { ThemeProvider, useThemeContext } from "./contexts/ThemeContext";

// antd 的配色跟着全局主题走：深空深色 / 云白浅色。
// 这里的取值和 container.scss 里的 --tl-* 变量是同一套，改一处要同时改另一处。

const FONT =
  '-apple-system, BlinkMacSystemFont, "Segoe UI", "Noto Sans SC", Roboto, "Helvetica Neue", Arial, sans-serif, "Apple Color Emoji", "Segoe UI Emoji"';

const light: ThemeConfig = {
  token: {
    colorPrimary: "#2457F5",
    colorInfo: "#2457F5",
    borderRadius: 8,
    fontFamily: FONT,
    colorBgLayout: "#f4f6fa",
    colorBgContainer: "#ffffff",
    colorBgElevated: "#ffffff",
    colorText: "#1c2534",
    colorTextSecondary: "#5b6b82",
    colorTextTertiary: "#9aa6b8",
    colorBorder: "#dfe5ee",
    colorBorderSecondary: "#e8ecf2",
  },
  components: {
    Table: {
      headerBg: "transparent",
      headerColor: "#5b6b82",
      headerSplitColor: "transparent",
      headerBorderRadius: 12,
      cellPaddingBlock: 9,
      cellPaddingInline: 16,
      cellFontSize: 13,
      borderColor: "#eef1f6",
      rowHoverBg: "#f5f7fb",
    },
    Form: { verticalLabelPadding: "0 0 6px", labelColor: "#5b6b82" },
    Tooltip: { colorBgSpotlight: "#0f172a" },
    Pagination: { itemBg: "transparent" },
  },
};

const dark: ThemeConfig = {
  token: {
    colorPrimary: "#5b7cff",
    colorInfo: "#5b7cff",
    borderRadius: 8,
    fontFamily: FONT,
    colorBgLayout: "#070d18",
    colorBgContainer: "#0e1a2e",
    colorBgElevated: "#13223a",
    colorText: "#e8eefb",
    colorTextSecondary: "#93a4c0",
    colorTextTertiary: "#5d6f8d",
    colorBorder: "rgba(148, 163, 184, 0.24)",
    colorBorderSecondary: "rgba(148, 163, 184, 0.12)",
  },
  components: {
    Table: {
      headerBg: "transparent",
      headerColor: "#93a4c0",
      headerSplitColor: "transparent",
      headerBorderRadius: 12,
      cellPaddingBlock: 9,
      cellPaddingInline: 16,
      cellFontSize: 13,
      borderColor: "rgba(148, 163, 184, 0.1)",
      rowHoverBg: "rgba(148, 163, 184, 0.07)",
    },
    Form: { verticalLabelPadding: "0 0 6px", labelColor: "#93a4c0" },
    Tooltip: { colorBgSpotlight: "#1c2a47" },
    Pagination: { itemBg: "transparent" },
  },
};

function ThemedApp() {
  const { isDark } = useThemeContext();

  return (
    <ConfigProvider
      locale={zhCN}
      theme={{
        ...(isDark ? dark : light),
        algorithm: isDark ? antdTheme.darkAlgorithm : antdTheme.defaultAlgorithm,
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
