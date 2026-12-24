import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import * as path from "node:path";

// 控制台前端。开发时页面跑在 Vite 上，/api 转发给本机正在运行的调度中心；
// 构建产物直接写进 Go 的内嵌目录（internal/console/dist），由中心一并提供。
export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: { "@": path.resolve(__dirname, "./src") },
  },
  server: {
    port: 5173,
    strictPort: true,
    open: false,
    proxy: {
      "/api": {
        // 中心不在默认地址上时，用环境变量 JOB_CENTER_URL 指过去
        target: process.env.JOB_CENTER_URL || "http://127.0.0.1:8080",
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: path.resolve(__dirname, "../internal/console/dist"),
    emptyOutDir: true,
    // antd 整包打出来单个 chunk 偏大，放宽一点提示阈值
    chunkSizeWarningLimit: 1500,
  },
});
