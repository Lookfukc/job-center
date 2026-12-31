# 本地测试

使用仓库中的当前源码构建镜像，在 Docker 中启动一套调度中心。修改代码后重新执行一次构建命令，控制台即为最新版本。
仓库根目录的 `docker-compose.yml` 用于部署，与本套环境互不影响，可同时运行。

## 目录内容

```
deploy/local-test/
├── docker-compose.yml   # 构建镜像、启动容器
├── config/
│   └── config.yaml      # 中心的配置文件；整个 config 目录挂载为容器的 /etc/job-center
└── README.md
```

## 准备

- 仅需安装 Docker（含 Compose v2），`docker compose version` 能输出版本号即可。本机无需安装 Go 和 Node.js：构建在 Docker 中完成，使用 Dockerfile 中的 Node 22 和 Go 1.25 镜像。
- 18090 端口空闲。端口被占用时在启动前设置 `JOB_CENTER_LOCAL_PORT` 更换端口。
- 首次构建须下载 npm 包和 Go 模块，默认使用国内镜像（构建参数 `GOPROXY`、`NPM_CONFIG_REGISTRY`）；其他网络环境见[构建缓慢或无法拉取镜像](#构建缓慢或无法拉取镜像)。

| 项 | 值 |
| --- | --- |
| 控制台 | <http://127.0.0.1:18090>，仅本机可访问 |
| 管理员 | `admin` / `admin` |
| 执行器令牌 | `local-test-executor-token-0001`（接入执行器时须使用相同的值） |

## 启动

在仓库根目录执行：

```sh
docker compose -f deploy/local-test/docker-compose.yml up -d --build
```

`make local-up` 为同一条命令。首次须构建控制台和 Go 程序，耗时数分钟；之后未修改代码时直接使用缓存，耗时数秒。

看到 `Container job-center-local Started` 后执行以下命令确认：

```sh
docker compose -f deploy/local-test/docker-compose.yml ps       # STATUS 为 Up … (healthy)
docker compose -f deploy/local-test/docker-compose.yml logs -f  # 启动日志，Ctrl+C 退出
```

启动日志中出现以下几行即表示启动成功（最后一次出现 `成为主实例，开始调度`、`开始监听` 之后没有错误）：

```
level=INFO msg=成为主实例，开始调度
level=INFO msg=开始监听 addr=[::]:8080
```

在浏览器中打开 <http://127.0.0.1:18090>，使用 `admin` / `admin` 登录。

## 接入执行器

仓库中包含一个最小的 Go 示例 `sdk/go/example`（两个任务：`tick` 每 10 秒执行一次，`greet` 仅支持手动执行）。在本机运行该示例并连接到本套中心：

```sh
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

- 执行器位于本机、中心位于容器内：`JOB_CENTER_EXECUTOR_ADVERTISE` 须填写 `host.docker.internal:9700`，中心回调时才能从容器内访问本机。`docker-compose.yml` 中的 `extra_hosts` 用于解析该名称。
- `JOB_CENTER_AUTO_CREATE=true`：示例上报的两个任务自动注册，无需在控制台点击「创建」。约十几秒后刷新「执行记录」页面，可见 `tick` 的记录逐条增加。
- `JOB_CENTER_TIMEZONE=Asia/Shanghai` 为该应用的时区，上报中心后可在「执行器」页面的应用列表中查看。按时刻触发的任务，其时刻均指该时区的时间。
- 在「任务」页面对 `greet` 点击「立即执行」，在参数中填写任意名称后才会执行。
- 按 Ctrl+C 停止示例。中心约 90 秒（三个心跳间隔）未收到心跳后，「执行器」页面上该实例变为离线。

## 修改后的操作

| 修改内容 | 操作 |
| --- | --- |
| Go 代码或控制台 | 重新执行启动命令（带 `--build`）。构建完成后容器自动更新，数据保留 |
| `config/config.yaml` | `docker compose -f deploy/local-test/docker-compose.yml restart`。重启后生效，无需重新构建 |
| `docker-compose.yml` | `docker compose -f deploy/local-test/docker-compose.yml up -d`，容器按新设置重建 |

## 常用命令

以下命令均带 `-f deploy/local-test/docker-compose.yml`。也可先进入该目录（`cd deploy/local-test`），后续命令无需带 `-f`。

| 操作 | 命令 |
| --- | --- |
| 构建并启动 | `docker compose up -d --build` |
| 查看状态 | `docker compose ps` |
| 查看日志 | `docker compose logs -f --tail 100` |
| 重启 | `docker compose restart` |
| 停止（数据保留） | `docker compose stop` |
| 停止并删除容器 | `docker compose down` |
| 重置（清除任务、执行记录以及在控制台修改过的密码） | `docker compose down -v` |

`make local-up`、`make local-down` 分别对应「构建并启动」「停止并删除容器」。

## 配置文件

`config/config.yaml` 的配置项与部署用配置文件相同，共五项，各项含义见仓库根目录的 `config.example.yaml`。
`address` 固定为 `:8080`，请勿修改：对外端口由 `docker-compose.yml` 的端口映射决定（`127.0.0.1:18090`）。

自动注册、时区、执行记录保留天数、日志级别属于各应用自身的设置，写在业务程序的执行器配置中，随心跳上报中心。
例如上述示例使用的 `JOB_CENTER_AUTO_CREATE=true`、`JOB_CENTER_TIMEZONE=Asia/Shanghai`；配置文件中的写法见 Go SDK、Java Starter 各自的 README。

## 构建缓慢或无法拉取镜像

构建时的两个下载源为构建参数，启动前设置为所在网络可访问的地址：

```sh
GOPROXY=https://proxy.golang.org,direct NPM_CONFIG_REGISTRY=https://registry.npmjs.org/ \
docker compose -f deploy/local-test/docker-compose.yml up -d --build
```

修改这两个值后，Docker 会重新执行下载步骤，须再次等待一段时间。

基础镜像 `node:22-alpine`、`golang:1.25-alpine` 从 Docker Hub 拉取。无法拉取时为 Docker 配置镜像加速地址，或先手动拉取：`docker pull node:22-alpine && docker pull golang:1.25-alpine`。
