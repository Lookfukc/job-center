// 这个文件只为了让 Go 的 ./... 不往 web/node_modules 里找 Go 包（有的 npm 包会带 Go 代码）。
// 控制台是 TypeScript 工程，不用 Go 编译。
module job-center/web

go 1.21
