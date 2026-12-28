# job-center

[![CI](https://github.com/Lookfukc/job-center/actions/workflows/ci.yml/badge.svg)](https://github.com/Lookfukc/job-center/actions/workflows/ci.yml)
[![Release](https://github.com/Lookfukc/job-center/actions/workflows/release.yml/badge.svg)](https://github.com/Lookfukc/job-center/actions/workflows/release.yml)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)

定时任务调度中心。到点把任务派给业务程序去跑，每一次执行都有记录、有日志。

- **一个可执行文件**：控制台、管理接口、执行器接口在同一个端口，配置写在一个 YAML 文件里或者用环境变量给。数据可以放 SQLite、MySQL 或 PostgreSQL，换一种只要改一行。
- **任务写在代码里**：时间表、超时、阻塞策略、路由策略、重试次数随程序启动报给中心；页面上可以改，也可以撤掉改动，回到代码里的声明。
- **两套 SDK**：Go SDK 只依赖标准库；Spring Boot Starter 从 JDK 8、Spring Boot 2.1 起可用。
- **每一次执行都有据可查**：先登记再下发，日志边跑边推到中心，失败了按设置重试，超时了自动终止。
- **可以跑多个实例**：共用一个数据库，自动选出一个负责调度，其余只提供页面和接口。

## 工作方式

```
业务程序（执行器）                         调度中心                     浏览器
┌─────────────────────┐               ┌────────────────┐
│ Go SDK              │ ① 心跳        │                │
│ Spring Boot Starter │ ────────────► │                │
│                     │   我是谁、    │   job-center   │ ◄─── 登录
│                     │   我有哪些任务 │                │      管理任务
│                     │ ② 下发执行    │                │      看执行记录和日志
│    按时间表跑任务    │ ◄──────────── │                │
│                     │ ③ 推日志      │                │
│                     │ ────────────► │                │
│                     │ ④ 报结果      │                │
│                     │ ────────────► │                │
└─────────────────────┘               └────────────────┘
```

1. 业务程序启动后向中心报心跳，带上自己声明的任务清单。默认 30 秒一次。
2. 中心按每项任务的时间表算出下一次触发时间。到点了先把这次执行登记进数据库，再发给该应用的一个在线实例。
3. 任务跑的过程中，执行器把日志一批一批推给中心。
4. 任务结束，执行器把结果报给中心。失败了按任务的重试设置再试。

中心不依赖消息队列。执行器和中心之间是 HTTP + JSON，接口见 [docs/protocol.md](docs/protocol.md)，照着它可以写其它语言的 SDK。

## 快速开始

### Docker Compose

```sh
git clone https://github.com/Lookfukc/job-center.git
cd job-center
cp .env.example .env
```

编辑 `.env`，至少填上两项：`JOB_CENTER_ADMIN_PASSWORD`（管理员密码）和 `JOB_CENTER_EXECUTOR_TOKEN`（执行器接入令牌，至少 16 位）。

```sh
docker compose up -d --build
```

打开 <http://127.0.0.1:8080>，用 `.env` 里的管理员账号登录。

想用配置文件：把 `docker-compose.yml` 里的 `environment` 整段删掉，照 [config.example.yaml](config.example.yaml) 写一份 `config.yaml` 放在同一目录，再打开 `volumes` 里写着「配置文件」的那一行。

### 直接用镜像

配置用环境变量传进去，至少给管理员账号、密码和执行器接入令牌三项：

```sh
docker run -d --name job-center \
  -p 8080:8080 \
  -e JOB_CENTER_ADMIN_USER=admin \
  -e JOB_CENTER_ADMIN_PASSWORD='<管理员密码>' \
  -e JOB_CENTER_EXECUTOR_TOKEN='<至少 16 位的令牌>' \
  -v job-center-data:/data \
  --restart unless-stopped \
  ghcr.io/lookfukc/job-center:0.2.1
```

数据库不写就是 SQLite，文件在 `/data` 卷里。要用配置文件，把它挂到 `/etc/job-center/config.yaml`；两样都给时环境变量优先。镜像里不带配置：管理员密码、令牌不打进镜像。镜像标签：`0.2.1` 这样的具体版本、`0.2` 这样的次版本、`latest`。支持 `linux/amd64` 和 `linux/arm64`。

### 下载可执行文件

在 [Releases](https://github.com/Lookfukc/job-center/releases) 里下载对应平台的压缩包（`job-center_<版本>_<系统>_<架构>.tar.gz`，Windows 是 `.zip`），里面是可执行文件和配置样例。解压后：

```sh
cp config.example.yaml config.yaml   # 改好 admin_password、executor_token
./job-center
```

默认监听 8080 端口，不带参数读当前目录的 `config.yaml`。不用配置文件的话，把那两项用环境变量 `JOB_CENTER_ADMIN_PASSWORD`、`JOB_CENTER_EXECUTOR_TOKEN` 传进去也行。

### 从源码构建

需要 Go 1.25 和 Node.js 22。

```sh
git clone https://github.com/Lookfukc/job-center.git
cd job-center
make all      # 构建控制台页面，再编译出 bin/job-center
cp config.example.yaml config.yaml   # 同上
./bin/job-center
```

## 配置

配置写在一份 YAML 文件里，或者用环境变量给；两样都给时环境变量优先。两种写法：

```sh
cp config.example.yaml config.yaml   # 写配置文件：照着改
./job-center -c config.yaml

./job-center                         # 或者只用环境变量（管理员账号、密码、令牌三项必填）
```

不带 `-c` 时先找当前目录的 `config.yaml`，再找 `/etc/job-center/config.yaml`（容器镜像里约定的位置），都没有就只用环境变量。环境变量名是项名换成大写再加 `JOB_CENTER_` 前缀：`admin_password` 对应 `JOB_CENTER_ADMIN_PASSWORD`，`log.level`、`log.format` 对应 `JOB_CENTER_LOG_LEVEL`、`JOB_CENTER_LOG_FORMAT`。Docker 部署一般用环境变量，完整的变量清单见 [.env.example](.env.example)。

[config.example.yaml](config.example.yaml) 带了每一项的注释。全部的项：

| 项 | 默认 | 说明 |
| --- | --- | --- |
| `admin_user` | **必填** | 管理员用户名。数据库里还没有管理员时，用它创建第一个 |
| `admin_password` | **必填** | 管理员密码。不能为空，不能含空白字符 |
| `executor_token` | **必填** | 执行器接入令牌，至少 16 位。每个执行器的 SDK 里配同一个值 |
| `database` | `sqlite://data/job-center.db` | 数据库地址。不写就是启动目录下 `data/job-center.db` 这个 SQLite 文件，容器里是 `/data` 卷。见[数据库](#数据库) |
| `address` | `:8080` | 监听地址。控制台、管理接口、执行器接口都在这个端口上 |
| `timezone` | 服务器的系统时区 | 可不写。时间表按它计算，写时区名，如 `Asia/Shanghai`。容器镜像里系统时区是 UTC，不写就按 UTC 算 |
| `auto_create` | `false` | 执行器上报了而库里没有的任务，是否自动建档。见[自动建档](#自动建档) |
| `retention_days` | `30` | 执行记录和日志保留多少天，过期的自动清理。1–3650 |
| `trust_proxy` | `false` | 放在 Nginx 等反向代理后面时设成 `true`，日志里记的是访客的真实地址 |
| `access_token_ttl` | `2h` | 登录态的有效期，至少 1 分钟 |
| `refresh_token_ttl` | `7d` | 「保持登录」的有效期，不短于上一项，最长 `365d` |
| `log.level` | `info` | `debug`、`info`、`warn`、`error` |
| `log.format` | `text` | `text` 或 `json` |

时长写成 `30m`、`2h`、`7d` 这样。项名写错、同一项写了两遍、值的类型不对，启动时会直接报出来并带上行号，不会悄悄用默认值；环境变量的值写错了，报错里会点名是哪个变量。改了配置要重启进程才生效。

### 数据库

`database` 开头的类型名决定用哪一种，换一种只要改这一行（整项不写就是第一行）：

```yaml
# SQLite：单文件，不用另装数据库。路径可以写绝对的，也可以写相对的（相对于启动时所在的目录）
database: "sqlite:///data/job-center.db"

# MySQL：mysql://用户:密码@主机:3306/库名
database: "mysql://root:password@db-host:3306/job_center?charset=utf8mb4"

# PostgreSQL：postgres://用户:密码@主机:5432/库名
database: "postgres://job_center:secret@db-host:5432/job_center?sslmode=disable"
```

- 用 MySQL、PostgreSQL 时先建好库（`CREATE DATABASE job_center`），账号对它有建表、改表的权限。表结构在启动时自动建好、自动升级，不需要手工执行脚本。
- 从 JDBC 地址搬过来时，JDBC 里常见的 `useUnicode`、`characterEncoding`、`serverTimezone`、`useSSL`、`allowPublicKeyRetrieval` 在这边都不用写：字符集写 `?charset=utf8mb4`；Go 的 MySQL 驱动默认不走 TLS，MySQL 8 的默认认证方式也直接支持；时间在表里按毫秒数存，和时区无关。
- MySQL 的密码里有 `@` `:` `/` 可以直接写。PostgreSQL 的地址是标准的 URL，密码里有 `@` `:` `/` `#` 这类符号时要转义，比如 `@` 写成 `%40`。
- 换数据库不会迁数据：原来在 SQLite 里的任务和执行记录，不会自动出现在新的 MySQL 里。

**从 0.1.0 升级**：`JOB_CENTER_*` 环境变量照旧认，原来怎么部署现在还怎么部署，不用写配置文件。只有数据库从两个变量合成了一个地址：

| 0.1.0 的写法 | 现在的写法 |
| --- | --- |
| `JOB_CENTER_DB_DRIVER=sqlite` 加 `JOB_CENTER_DATA_DIR`（或者都不写） | 都不用写：数据库文件还是数据目录下的 `job-center.db`，接着用原来的数据。0.1.0 用的是别的目录时，写 `JOB_CENTER_DATABASE=sqlite:///那个目录/job-center.db` |
| `JOB_CENTER_DB_DRIVER=mysql` 加 `JOB_CENTER_DB_DSN='用户:密码@tcp(主机:3306)/库名'` | `JOB_CENTER_DATABASE='mysql://用户:密码@主机:3306/库名'` |
| `JOB_CENTER_DB_DRIVER=postgres` 加 `JOB_CENTER_DB_DSN='postgres://…'` | `JOB_CENTER_DATABASE` 填原来那个地址 |
| `TZ=Asia/Shanghai` | 照旧管用；也可以写 `JOB_CENTER_TIMEZONE=Asia/Shanghai` |

想改用配置文件的：把变量名的 `JOB_CENTER_` 前缀去掉换成小写就是项名，`JOB_CENTER_LOG_LEVEL` 是 `log.level`。

**从 0.2.0 升级**：只把镜像换成 0.2.1，配置文件照旧能用，不用改任何东西。想改用环境变量部署的，把挂进去的配置文件拿掉，改用 `-e` 或者 `.env` 传管理员账号、密码和令牌。

## 接入业务程序

业务程序引一个 SDK，把一个函数登记成任务。SDK 在程序里开一个端口（默认 9700）接收中心发来的执行，**这个端口要能被中心访问到**。

### Go

```sh
go get github.com/Lookfukc/job-center/sdk/go@latest
```

```go
import jobcenter "github.com/Lookfukc/job-center/sdk/go"

func main() {
	log.Fatal(jobcenter.Run()) // 启动执行器，一般放在 main 的最后一行
}

// 每加一个任务就是多一段登记。可以集中放一个文件，也可以放到各自的业务包里。
func init() {
	jobcenter.MustRegister(jobcenter.Job{
		Name:    "cleanup",
		Title:   "清理临时文件",
		Cron:    jobcenter.Daily(3, 0), // 每天 3 点；也可以直接写 "0 3 * * *"
		Param:   "/tmp/app",
		Timeout: 10 * time.Minute,
		Run: func(ctx context.Context) (string, error) {
			jobcenter.Logger(ctx).Info("开始清理", "目录", jobcenter.Param(ctx)) // 日志在页面上看得到
			n, err := clean(ctx, jobcenter.Param(ctx))
			if err != nil {
				return "", err // 返回 error 就是这次执行失败
			}
			return fmt.Sprintf("删了 %d 个文件", n), nil
		},
	})
}
```

中心地址、应用名、令牌从环境变量读。执行器在 `jobcenter.Run()` 里才建，在那之前登记的任务到时一并登记上；重名、设置不合法在 `MustRegister` 那一行就 panic，不用等到启动。

```sh
JOB_CENTER_SERVER=http://127.0.0.1:8080 \
JOB_CENTER_APP=my-app \
JOB_CENTER_EXECUTOR_TOKEN='<和中心的 JOB_CENTER_EXECUTOR_TOKEN 是同一个值>' \
./my-app
```

程序里已经有 HTTP 服务、不想再多开一个端口时，可以把执行器的接口挂到现有的路由上。完整用法见 [sdk/go/README.md](sdk/go/README.md)。

### Java（Spring Boot）

```xml
<dependency>
    <groupId>io.github.lookfukc</groupId>
    <artifactId>job-center-spring-boot-starter</artifactId>
    <version>0.1.0</version>
</dependency>
```

```yaml
job-center:
  server: http://127.0.0.1:8080
  app: my-app
  token: 一串至少 16 位的字符
```

```java
@Component
public class ReportJobs {

    @JobCenterJob(name = "report.daily", title = "日报", cron = "0 0 2 * * *", timeoutSec = 600)
    public String daily(JobContext ctx) throws Exception {
        ctx.logger().info("开始生成", "日期", LocalDate.now());
        String path = reportService.generate(ctx.param());
        return path; // 返回值就是执行结果
    }
}
```

支持 JDK 8 到最新版本，Spring Boot 2.1 到 4.2。任务设置在运行时才确定的，可以声明 `JobDefinition` bean。完整用法见 [sdk/java/README.md](sdk/java/README.md)。

### 任务设置

任务是「应用名 + 任务名」唯一确定的。

| 设置 | 说明 |
| --- | --- |
| 时间表 | 5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周），也认 `@every 30s`、`@hourly`、`@daily`。空表示不定时，只能在页面上手工执行。SDK 里有现成的写法：Go 用 `jobcenter.Daily(3, 0)`、`jobcenter.Every(10 * time.Minute)` 和常量 `jobcenter.CronDaily`；Java 用常量 `Crons.DAILY` 和方法 `Crons.daily(3, 0)` |
| 参数 | 执行时原样交给任务，`jobcenter.Param(ctx)` / `ctx.param()` 取到 |
| 超时 | 单次执行的最长时间，到了由执行器取消任务并按失败上报 |
| 阻塞策略 | 上一次还没跑完、下一次又到点了：排队等（默认）、丢弃这一次、终止上一次马上跑 |
| 路由策略 | 应用有多个实例在线时发给谁：固定第一个（默认）、轮流、优先最近成功过的实例 |
| 重试 | 失败后重试几次、每次隔多久 |

时间表按中心所在时区计算。要给单个任务指定时区，在表达式前加 `CRON_TZ=Asia/Shanghai `。

设置写在代码里，随心跳报给中心。在页面上改过的项不再跟代码走，直到在页面上撤掉。

### 自动建档

配置里的 `auto_create` 默认是 `false`：执行器上报的任务清单只用来在页面上显示「上报了但还没建档」，要在页面上登记之后才会运行。设成 `true`，上报的任务自动建档并按代码里的声明运行，页面上仍然可以改。

## 控制台

| 页面 | 内容 |
| --- | --- |
| 概览 | 执行记录、成功、失败、执行中的数量；最近执行按小时的分布图；最近执行的时间线，点一下进入执行详情 |
| 任务 | 按应用、名称、状态筛选；新建、编辑、启停、回退页面上的修改、删除、立即执行 |
| 执行记录 | 按应用、任务、状态、触发方式筛选 |
| 执行详情 | 实时日志，按级别过滤、复制、下载；错误和结果；这次执行的详细信息 |
| 执行器 | 应用清单、实例、上报的任务，没建档的可以直接创建；离线的实例可以移除，也可以一键清理 |

页面跟随系统切换浅色和深色主题。登录后可以在右上角修改密码。

## 运行机制

### 一次执行

```
触发 ──► queued ──► running ──► success
                      │   └────► failed ──► 重试（新的执行，尝试次数加一）
                      ├──► killed            超时终止、人工终止、阻塞策略「覆盖」
                      └──► lost              结果不明；迟到的结果会被采纳
        └──► skipped                        阻塞策略「丢弃」；排队中任务被删除或停用
```

- **先登记再下发**：触发时先往数据库写一条 `queued` 记录，再发给执行器。中心重启不会丢掉已经排上的执行。
- **没有可用的执行器**：应用没有在线实例，或者在线的实例都不再上报这个任务，这次执行记成失败，原因里写明是哪一种。设了重试，届时实例回来就能跑。
- **超时**：超过设置的时间还没报结果，中心留 30 秒宽限，再到执行器那里查一次状态，还在跑就终止，记成 `killed`。
- **结果不明**：发出去了没拿到应答、执行器重启、实例失联，记成 `lost`。执行器稍后把结果补报上来，记录会被更正。
- **终止**：页面上点终止，中心通知执行器取消这次执行。任务代码要响应 ctx 的取消，才能马上停下来。

### 执行器 SDK 做的事

- 心跳默认 30 秒一次，间隔随中心的答复调整。超过三个间隔没报，中心就当这个实例下线了。
- 日志每 2 秒、或者攒够 64 行推一次。一行最多 8 KB，一次执行最多 20000 行。结果最多 64 KB，失败原因最多 4 KB。
- 中心暂时连不上时，日志和结果留在内存里退避重试，最多重试 1 小时。
- 任务 panic（Go）或者抛出异常（Java）算这次执行失败，堆栈写进执行日志，程序不会退出。
- 程序退出时不再接新任务，等正在跑的任务做完，默认最多 10 秒；没跑完的按失败上报。

两件事要任务代码自己保证：

1. **把 ctx 传下去**。等待要挂在 ctx 上，终止和超时才能马上生效。
2. **任务要做幂等**。中心没收到应答时可能把同一次执行再发一遍；重试也是从头再跑一次。

### 多实例

几个中心实例可以共用一个 MySQL 或 PostgreSQL 数据库，对外放在同一个负载均衡后面。实例之间靠数据库里的锁选出一个负责调度，其它的只提供页面和接口。负责调度的实例停掉后，其它的会在 30 秒内接手。

SQLite 适合单实例：数据库是磁盘上的一个文件，没法在多台机器之间共享。

## 部署

### 时区

时间表按 `timezone`（配置文件里的项，或者环境变量 `JOB_CENTER_TIMEZONE`）指定的时区计算，例如 `Asia/Shanghai`。可不写，不写就用服务器自己的系统时区。容器镜像里系统时区是 UTC，不写就按 UTC 算。

### 网络位置

- 执行器要能访问中心的 8080 端口（报心跳、推日志、报结果）。
- 中心要能访问执行器的端口（下发执行、终止、查状态）。执行器在容器里时要把端口映射出来，或者把报给中心的地址写成中心能访问到的那个。

中心跑在 Docker 里、执行器跑在宿主机上时，执行器报给中心的地址写 `host.docker.internal:9700`。

### 反向代理

控制台和管理接口可以放在 Nginx 等反向代理后面，由代理提供 HTTPS。这时把 `trust_proxy`（或 `JOB_CENTER_TRUST_PROXY`）设成 `true`。执行器和中心之间一般走内网地址，不经过代理。

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 300s;
}
```

请求体上限：控制台接口 1 MB，执行器接口 16 MB。代理上的上限不要低于这个数。

### 备份与升级

- 备份数据目录（SQLite）或者数据库（MySQL、PostgreSQL）即可，没有别的状态。
- 升级时换上新的镜像或者可执行文件再启动。表结构自动升级；升级前先备份一次。

## 开发

```sh
make all          # 构建控制台页面并编译出 bin/job-center
make dev          # go run .，起一个开发用的中心
make test         # 调度中心的单元测试
make vet
make sdk-test     # Go SDK 单元测试
make sdk-e2e      # Go SDK 连上真的调度中心跑一遍
make java-package # 构建 Java Starter
make java-test    # Java Starter 的单元测试
make java-e2e     # Java Starter 连上真的调度中心跑一遍
make java-test BOOT_VERSION=3.5.8   # 换一个 Spring Boot 版本
```

开发控制台页面：

```sh
cd web
npm install
npm run dev        # http://localhost:5173，/api 转发到本机 8080 上的调度中心
```

调度中心不在 8080 上时，用环境变量 `JOB_CENTER_URL` 指过去。

### 发布新版本

| 发什么 | 做法 |
|---|---|
| 调度中心（镜像与可执行文件） | 打 `vX.Y.Z` 标签并推送，GitHub Actions 自动构建并挂到 Release 上 |
| Go SDK | 打 `sdk/go/vX.Y.Z` 标签并推送，之后就能 `go get github.com/Lookfukc/job-center/sdk/go@vX.Y.Z` |
| Java Starter | 改 `sdk/java/pom.xml` 里的版本号和 `scm` 地址，打 `sdk/java/vX.Y.Z` 标签并推送，再执行 `make java-release` 发布到 Maven Central |

## 许可证

[Apache License 2.0](LICENSE)
