// 生产构建入口（npm run build 会调用它）。
//
// 为什么不直接跑 vite build：esbuild 在 Windows 上会把比较大的中间结果写进系统临时目录，
// 读完立刻删掉。杀毒软件正在扫描那个文件时删除会失败，整个构建报
//   [vite:esbuild-transpile] remove C:\...\Temp\esbuild-...: Access is denied.
// 而且连着试几次都一样。把临时目录换到项目自己的 node_modules/.tmp 就稳定了。
// 其它系统上这样做没有副作用。
import { spawnSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";

const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const tmp = path.join(webRoot, "node_modules", ".tmp");
mkdirSync(tmp, { recursive: true });

// 直接用 node 跑 vite 的入口文件，绕开 Windows 上不能直接执行的 .cmd 包装脚本
const require = createRequire(import.meta.url);
const viteBin = path.join(path.dirname(require.resolve("vite/package.json")), "bin", "vite.js");

const result = spawnSync(process.execPath, [viteBin, "build"], {
  cwd: webRoot,
  stdio: "inherit",
  env: { ...process.env, TMPDIR: tmp, TEMP: tmp, TMP: tmp },
});

if (result.error) throw result.error;
if ((result.status ?? 1) !== 0) process.exit(result.status ?? 1);

// vite 清空输出目录时会连仓库里那个占位文件一起删掉，补回去，不然提交里会出现一条删除。
import { closeSync, openSync } from "node:fs";
const keep = path.join(webRoot, "..", "internal", "console", "dist", ".gitkeep");
try {
  closeSync(openSync(keep, "a"));
} catch {
  // 写不进去就算了：只影响工作区状态，不影响页面
}
