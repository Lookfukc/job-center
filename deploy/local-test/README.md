# 本地测试

用仓库里的当前源码构建一个镜像，在 Docker 里起一套调度中心。改了代码之后重新跑一遍构建命令，页面上就是新的。
仓库根目录的 `docker-compose.yml` 是部署用的，和这一套互不影响，可以同时开着。

## 目录里有什么

```
deploy/local-test/
├── docker-compose.yml   # 构建镜像、启动容器
├── config/
│   └── config.yaml      # 中心的配置文件；整个 config 目录挂进容器的 /etc/job-center
└── README.md
```

## 准备

- 装了 Docker（带 Compose v2）就可以，`docker compose version` 能打印出版本就行。本机不用装 Go 和 Node.js：构建在 Docker 里做，用的是 Dockerfile 里的 Node 22 和 Go 1.25 镜像。
- 18090 端口空闲。被占用时启动前设 `JOB_CENTER_LOCAL_PORT`，换一个端口。
- 第一次构建要下载 npm 包和 Go 模块，默认走国内镜像（构建参数 `GOPROXY`、`NPM_CONFIG_REGISTRY`）；别处的网络见[构建慢或者拉不下来](#构建慢或者拉不下来)。

| 项 | 值 |
| --- | --- |
| 控制台 | <http://127.0.0.1:18090>，只有本机能访问 |
| 管理员 | `admin` / `admin` |
| 执行器接入令牌 | `local-test-executor-token-0001`（接执行器时要用同一个值） |

## 启动

在仓库根目录执行：

```sh
docker compose -f deploy/local-test/docker-compose.yml up -d --build
```

`make local-up` 是同一条命令。第一次要构建控制台页面和 Go 程序，几分钟；之后没改代码时直接用缓存，几秒钟。

看到 `Container job-center-local Started` 后确认一下：

```sh
docker compose -f deploy/local-test/docker-compose.yml ps       # STATUS 是 Up … (healthy)
docker compose -f deploy/local-test/docker-compose.yml logs -f  # 启动日志，Ctrl+C 退出
```

启动日志里有这几行就是起来了（最后一次出现 `成为主实例，开始调度`、`开始监听` 之后没有报错）：

```
level=INFO msg=成为主实例，开始调度
level=INFO msg=开始监听 addr=[::]:8080
```

浏览器打开 <http://127.0.0.1:18090>，用 `admin` / `admin` 登录。

## 接一个执行器试试

仓库里带了一个最小的 Go 例子 `sdk/go/example`（两个任务：`tick` 每 10 秒跑一次，`greet` 只能手动执行）。在本机上把它跑起来，连到这套中心：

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

PowerShell 里一个变量一行：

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

- 执行器在本机、中心在容器里：`JOB_CENTER_EXECUTOR_ADVERTISE` 写成 `host.docker.internal:9700`，中心回调时才能从容器里找到本机。`docker-compose.yml` 里的 `extra_hosts` 就是给这个名字用的。
- `JOB_CENTER_AUTO_CREATE=true`：例子报上来的两个任务自动建档，不用去页面上点「创建」。十几秒后刷新「执行记录」页，能看到 `tick` 的记录在一条条增加。
- `JOB_CENTER_TIMEZONE=Asia/Shanghai` 是这个应用的时区，报给中心之后在「执行器」页的应用列表里看得到。按时刻触发的任务，几点几分指的就是这个时区的时间。
- 在「任务」页对 `greet` 点「立即执行」，参数里随便填个名字，它才会跑。
- Ctrl+C 停掉例子。中心那边约 90 秒（三个心跳间隔）没收到心跳，「执行器」页上这个实例变成离线。

## 改了东西之后

| 改了什么 | 要做什么 |
| --- | --- |
| Go 代码或控制台页面 | 再跑一遍启动命令（带 `--build`）。构建完容器会自动换成新的，数据保留 |
| `config/config.yaml` | `docker compose -f deploy/local-test/docker-compose.yml restart`。改了就生效，不用重新构建 |
| `docker-compose.yml` | `docker compose -f deploy/local-test/docker-compose.yml up -d`，容器会按新的设置重建 |

## 常用命令

下面的命令都带 `-f deploy/local-test/docker-compose.yml`。嫌长的话先进到那个目录（`cd deploy/local-test`），后面的命令就不用带 `-f` 了。

| 要做什么 | 命令 |
| --- | --- |
| 构建并启动 | `docker compose up -d --build` |
| 看状态 | `docker compose ps` |
| 看日志 | `docker compose logs -f --tail 100` |
| 重启 | `docker compose restart` |
| 停掉（数据保留） | `docker compose stop` |
| 停掉并删掉容器 | `docker compose down` |
| 从头来过（任务、执行记录、在页面上改过的密码都清掉） | `docker compose down -v` |

`make local-up`、`make local-down` 是「构建并启动」「停掉并删掉容器」。

## 配置文件

`config/config.yaml` 的项和部署用的配置文件一模一样，只有五项，每一项的含义见仓库根目录的 `config.example.yaml`。
`address` 固定是 `:8080`，不要改：对外的端口由 `docker-compose.yml` 的端口映射决定（`127.0.0.1:18090`）。

自动建档、时区、执行记录保留天数、日志级别是每个应用自己的设置，写在业务程序的执行器配置里，随心跳报给中心。
比如上面例子用的 `JOB_CENTER_AUTO_CREATE=true`、`JOB_CENTER_TIMEZONE=Asia/Shanghai`；写在配置文件里的写法见 Go SDK、Java Starter 各自的 README。

## 构建慢或者拉不下来

构建时的两个下载源是构建参数，启动前设成所在网络能访问的：

```sh
GOPROXY=https://proxy.golang.org,direct NPM_CONFIG_REGISTRY=https://registry.npmjs.org/ \
docker compose -f deploy/local-test/docker-compose.yml up -d --build
```

改了这两个值之后，Docker 会重新执行下载那几步，要再等一会儿。

基础镜像 `node:22-alpine`、`golang:1.25-alpine` 从 Docker Hub 拉。拉不下来时给 Docker 配上镜像加速地址，或者先手动拉下来：`docker pull node:22-alpine && docker pull golang:1.25-alpine`。
