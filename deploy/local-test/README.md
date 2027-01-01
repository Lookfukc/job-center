# 本地测试

使用仓库当前源码构建镜像，在 Docker 中启动一套调度中心。
修改代码后重新执行构建命令即可，与根目录用于部署的 `docker-compose.yml` 互不影响。

目录内包含两个文件：`docker-compose.yml`（构建镜像、启动容器）；
`config/config.yaml`（中心配置，共五项，含义见根目录 `config.example.yaml`）。

## 启动

准备：安装 Docker（含 Compose v2），本机无需安装 Go 和 Node.js。
18090 端口被占用时，在启动前设置环境变量 `JOB_CENTER_LOCAL_PORT`。

在仓库根目录执行（`make local-up` 为等效命令），首次构建耗时数分钟，之后未修改代码时直接使用缓存：

```bash
docker compose -f deploy/local-test/docker-compose.yml up -d --build
```

| 项 | 值 |
| --- | --- |
| 控制台 | <http://127.0.0.1:18090>，仅本机可访问，使用 `admin` / `admin` 登录 |
| 执行器令牌 | `local-test-executor-token-0001`，接入执行器时须使用相同的值 |

## 常用操作

表中命令省略了 `-f deploy/local-test/docker-compose.yml`；在 `deploy/local-test` 目录执行时无需附带。

| 操作 | 命令 |
| --- | --- |
| 确认启动 | `docker compose ps` 的 `STATUS` 为 `Up … (healthy)`；日志出现 `成为主实例，开始调度`、`开始监听 addr=[::]:8080`，其后不存在错误 |
| 查看日志 | `docker compose logs -f --tail 100` |
| 修改 Go 代码或控制台后 | 重新执行启动命令（附加 `--build`），容器自动更新，数据保留 |
| 修改 `config/config.yaml` 后 | `docker compose restart`，重启后生效，无需重新构建；`address` 固定为 `:8080`，请勿修改 |
| 修改 `docker-compose.yml` 后 | `docker compose up -d`，容器按新设置重建 |
| 停止（数据保留） | `docker compose stop` |
| 停止并删除容器 | `docker compose down`，与 `make local-down` 相同 |
| 重置 | `docker compose down -v`，清除任务、执行记录以及在控制台修改过的密码 |

## 接入执行器

在 `sdk/go` 目录运行最小示例（`tick` 每 10 秒执行一次，`greet` 仅支持手动执行）：

```bash
cd sdk/go
JOB_CENTER_SERVER=http://127.0.0.1:18090 \
JOB_CENTER_APP=demo \
JOB_CENTER_EXECUTOR_TOKEN=local-test-executor-token-0001 \
JOB_CENTER_EXECUTOR_ADVERTISE=host.docker.internal:9700 \
JOB_CENTER_AUTO_CREATE=true \
JOB_CENTER_TIMEZONE=Asia/Shanghai \
go run ./example
```

PowerShell 中每个变量单独一行：

```powershell
cd sdk\go
$env:JOB_CENTER_SERVER = "http://127.0.0.1:18090"
$env:JOB_CENTER_APP = "demo"
$env:JOB_CENTER_EXECUTOR_TOKEN = "local-test-executor-token-0001"
$env:JOB_CENTER_EXECUTOR_ADVERTISE = "host.docker.internal:9700"
$env:JOB_CENTER_AUTO_CREATE = "true"
$env:JOB_CENTER_TIMEZONE = "Asia/Shanghai"
go run .\example
```

- 中心在容器内，`JOB_CENTER_EXECUTOR_ADVERTISE` 须为 `host.docker.internal:9700`，中心方可访问本机的执行器。
- `JOB_CENTER_AUTO_CREATE=true` 使示例的任务自动注册，稍后刷新「执行记录」可见 `tick` 的记录逐条增加。
- `greet` 须在「任务」页面点击「立即执行」并填写参数后方可执行。
- 按 Ctrl+C 停止示例，约 90 秒后实例显示为离线。

## 构建缓慢或无法拉取镜像

两个下载源为构建参数，启动前设置为所在网络可访问的地址（修改后 Docker 会重新下载）：

```bash
GOPROXY=https://proxy.golang.org,direct NPM_CONFIG_REGISTRY=https://registry.npmjs.org/ \
docker compose -f deploy/local-test/docker-compose.yml up -d --build
```

基础镜像 `node:22-alpine`、`golang:1.25-alpine` 从 Docker Hub 拉取。
无法拉取时为 Docker 配置镜像加速地址，或先手动拉取：
`docker pull node:22-alpine && docker pull golang:1.25-alpine`
