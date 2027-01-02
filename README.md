# job-center

[![CI](https://github.com/Lookfukc/job-center/actions/workflows/ci.yml/badge.svg)](https://github.com/Lookfukc/job-center/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Lookfukc/job-center)](https://github.com/Lookfukc/job-center/releases)
[![Go SDK](https://img.shields.io/github/v/release/Lookfukc/job-center/sdk/go?label=go%20sdk)](https://github.com/Lookfukc/job-center/tree/sdk/go)
[![Java Starter](https://img.shields.io/maven-central/v/io.github.lookfukc/job-center-spring-boot-starter)](https://central.sonatype.com/artifact/io.github.lookfukc/job-center-spring-boot-starter)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

轻量的定时任务调度中心，使用 Go 编写，自带控制台。
任务在业务程序的代码中声明（类似 Spring 的 `@Scheduled`），程序启动后自动注册到调度中心。

## 功能特性

- 代码即配置：任务和设置写在代码中，启动后自动注册；在控制台修改后立即生效，无需发版。
- 两种语言接入：Spring Boot 在方法上标注 `@JobCenterJob`，Go 注册一个函数即为一个任务。
- 多实例：执行可轮流下发、优先下发给上次成功的实例或按实例分片，上一次未结束时可排队、丢弃、覆盖或合并。
- 告警和指标：连续失败、执行器全部离线时发送通知到企业微信、飞书、钉钉或邮箱；`/metrics` 提供 Prometheus 指标。

```
┌──────────────┐  心跳（任务清单、应用设置）  ┌──────────────────┐
│ 业务程序 + 执行器 │ ─────────────────────────▶ │  调度中心（调度 + 存储）│◀── 浏览器打开控制台
│              │ ◀───────────────────────── │                  │
│              │  下发执行、查询状态、上报日志  │                  │
└──────────────┘  ─────────────────────────▶ └──────────────────┘
```

## 工作方式

1. 业务程序启动后，每隔一段时间（默认 30 秒）向中心发送一次心跳，携带任务清单和应用设置。
2. 中心保存任务清单，代码中已声明但尚未注册的任务可以自动注册，也可以在控制台点击「创建」。
3. 到达定时表达式指定的时间后，中心将执行下发给该应用的一个在线实例，由执行器调用对应的函数。
4. 执行过程中日志分批上报，结束后中心记录结果，失败时按重试设置重试。
5. 执行器进程终止或网络中断时，该次执行记为「失联」，不会长期停留在「执行中」。

多实例部署时，各实例须共用一个 MySQL 或 PostgreSQL 数据库，仅主实例负责调度，主实例故障后其余实例 30 秒内接管。
各机器的时钟须保持同步（使用 NTP）。

## 快速开始

使用 Docker 启动，镜像地址为 `ghcr.io/lookfukc/job-center`。

启动只需以下三项，其余配置项均有默认值，见[配置说明](docs/configuration.md#中心的配置项)：

| 项目 | 必填 | 说明 |
| --- | --- | --- |
| 端口 | 是 | 映射容器的 `8080` 端口，控制台和全部接口均使用该端口 |
| 数据卷 | 需要保存数据时必填 | 挂载到 `/data`，任务、执行记录、日志、用户均保存在此处，重建容器不会丢失 |
| `JOB_CENTER_EXECUTOR_TOKEN` | 是 | 执行器令牌，至少 16 位，可用 `openssl rand -hex 16` 生成，业务程序须填写相同的值 |

启动命令：

```sh
docker run -d \
  --name job-center \
  -p 8080:8080 \
  -e JOB_CENTER_EXECUTOR_TOKEN='<至少 16 位的令牌>' \
  -v job-center-data:/data \
  ghcr.io/lookfukc/job-center:0.7.1
```

使用 compose 时，将以下片段添加到自己的 `docker-compose.yml` 中；文件中已有 `volumes:` 段时，将 `job-center-data:` 添加到其下：

```yaml
services:
  job-center:
    image: ghcr.io/lookfukc/job-center:0.7.1
    ports:
      - "8080:8080"
    environment:
      JOB_CENTER_EXECUTOR_TOKEN: "<至少 16 位的令牌>"
    volumes:
      - job-center-data:/data

volumes:
  job-center-data:
```

仓库中的 [`docker-compose.yml`](docker-compose.yml) 是一份完整的示例，带健康检查和日志大小限制，可以直接使用。

启动之后：

1. 确认启动成功：执行 `docker logs job-center`，日志中出现「开始监听」即表示正常。
2. 登录：浏览器打开 `http://机器地址:8080`，默认用户名和密码均为 `admin`。
3. 接入业务程序：在业务程序的配置中填写中心地址、应用名和令牌，见下一节。

## 接入业务程序

两种语言的规则相同：定时表达式、超时、重试等设置以代码中的值为默认值，在控制台修改过的以控制台为准，可随时撤销。
代码中已删除的任务不再定时执行。

### Spring Boot

支持 JDK 11 及以上，Spring Boot 2.1 至 4.2。

引入依赖 `io.github.lookfukc:job-center-spring-boot-starter:0.6.0`，在 `application.yml` 中填写：

```yaml
job-center:
  server: http://job-center:8080
  app: orders
  token: 至少 16 位的字符串
```

在方法上标注注解即定义了一个任务：

```java
@Component
public class SettlementJobs {
    @JobCenterJob(name = "nightly-settle", cron = "0 0 2 * * *", timeoutSec = 600)
    public String settle() { return "OK"; }
}
```

其余配置项见 [sdk/java/README.md](sdk/java/README.md)。

### Go

引入依赖 `go get github.com/Lookfukc/job-center/sdk/go@latest`，在 `init` 中注册函数即定义了一个任务：

```go
func main() {
    log.Fatal(jobcenter.Run())
}

func init() {
    jobcenter.MustRegister(jobcenter.Job{Name: "cleanup", Title: "清理临时文件", Cron: "0 3 * * *",
        Run: func(ctx context.Context) (string, error) { return "OK", nil }})
}
```

其余配置项见 [sdk/go/README.md](sdk/go/README.md)。

仓库附带一个示例执行器，可以直接运行：

```sh
cd sdk/go
JOB_CENTER_SERVER=http://127.0.0.1:8080 JOB_CENTER_EXECUTOR_TOKEN=<令牌> go run ./example
```

## 功能

### 任务与执行

- 「任务」页：修改设置（每项可以单独恢复为代码中的值）、设置上游任务、启用停用、立即执行、删除。
- 「执行记录」页和执行详情页：按条件筛选、导出日志、删除已结束的执行、查看实时日志和错误。
- 阻塞策略为「排队」时，排队超过 10 分钟仍未下发的执行记为「已跳过」，不计为失败，也不告警。

### 任务依赖

上游任务执行成功后，下游自动执行。
上游须在同一个应用内，最多 20 个。

可以在控制台「任务」的修改抽屉中设置，也可以直接写在代码中：[Go](sdk/go/README.md#任务依赖)、[Java](sdk/java/README.md#任务依赖)。

| 规则 | 说明 |
| --- | --- |
| 触发 | 上游执行成功后，下游自动执行一次；上游失败、被终止或失联时，下游记为「已跳过」 |
| 分片广播的上游 | 各片（含重试）均结束且全部成功时才触发下游 |
| 手动执行 | 默认只执行该任务，勾选「触发下游任务」后，成功时同样触发下游 |
| 未生效的声明 | 上游未注册或互相成环时声明暂不生效，在「依赖关系」页以虚线显示并标出原因，上游注册后自动连接 |
| 代码中的声明 | 在控制台修改过上游任务或触发条件后，修改过的那一项不再跟随代码变化，点击「恢复代码中的值」可以恢复 |
| 删除 | 代码中删除声明后依赖随之断开；删除任务时依赖一并删除 |

### 告警

任务发生异常时发送通知，在控制台「告警设置」页配置，保存后立即生效。

- 渠道：企业微信、飞书、钉钉的群机器人，或邮箱。
- 密钥和密码保存后不再显示，留空表示不修改。
- QQ、163 等邮箱须开启 SMTP 服务，密码处填写授权码。

| 通知时机 | 说明 |
| --- | --- |
| 任务连续失败 | 连续失败达到设定次数后通知（默认首次失败即通知），之后执行成功时再通知一次 |
| 执行器全部离线 | 一个应用的执行器全部不在线时通知，恢复在线时再通知一次，可以关闭 |

### 定时发送报表

在控制台「报表」页点击「定时发送」进行配置，中心按设定的频率将执行报表发送到邮箱，使用「告警设置」中的邮件渠道。
「立即发送」按已保存的设置发送一次，失败不重试。

| 频率 | 发送时刻 | 统计范围 |
| --- | --- | --- |
| 每天、工作日 | 指定时刻，如 08:00；工作日为周一至周五 | 前一天 |
| 每周、每月 | 指定星期几或几号的指定时刻；当月没有该日期时取月末 | 上一周、上个月 |
| 每隔 N 小时 | 自 00:00 起每隔 N 小时，N 为 1–72 | 发送前 N 小时 |

统计范围按「统计时区」计算，默认 `Asia/Shanghai`。

### 控制台与用户权限

| 页面 | 功能 |
| --- | --- |
| 概览、报表 | 今日执行统计和需要关注的任务；执行次数、成功率、耗时，可下载图片、导出 Excel |
| 任务、执行记录、执行详情 | 见[任务与执行](#任务与执行) |
| 执行器 | 管理应用设置（时区、自动注册、记录保留天数）和实例 |
| 依赖关系 | 见[任务依赖](#任务依赖) |
| 告警设置、告警记录 | 见[告警](#告警) |
| 用户管理 | 新建、修改、停用、删除用户，重置密码（仅管理员可用） |
| 操作日志 | 记录控制台的全部写操作，保留 90 天 |

| 角色 | 权限 |
| --- | --- |
| 管理员 | 全部权限，部署后首次启动创建的用户即管理员 |
| 普通用户的菜单权限 | 按页面勾选，可以细化到按钮；未勾选「查看」的页面不显示在菜单中 |
| 普通用户的应用权限 | 仅能查看勾选给它的应用，任务、执行记录、报表、导出均受此限制；未勾选时无法查看任何应用 |
| 新用户的默认权限 | 各页面的查看、任务的全部操作、执行记录中除删除以外的操作、报表的下载和导出 |
| 账号规则 | 用户名不区分大小写；不可停用或删除自己；最后一个启用的管理员不可停用、删除或改为普通用户 |

### 指标

中心在 `/metrics` 提供 Prometheus 格式的指标，不需要登录，指标清单见[管理接口](docs/api.md#指标)。
现成的 Grafana 面板见 [docs/grafana-dashboard.json](docs/grafana-dashboard.json)。

## 常见问题

| 问题 | 处理方法 |
| --- | --- |
| 容器反复重启 | 执行 `docker logs job-center --tail 100`，最后一行为原因；常见为令牌未设置或不足 16 位、数据库地址不正确或无法连接，见[配置说明](docs/configuration.md#数据库) |
| 业务程序未出现在「执行器」页 | 依次检查三处：① 中心地址须为业务程序可访问的地址，业务程序也在 Docker 中时不可填写 `localhost`；② 令牌须与 `JOB_CENTER_EXECUTOR_TOKEN` 完全一致；③ 执行器对外的地址（`advertise`）须为中心可访问的地址；连接失败时业务程序的启动日志会持续输出原因 |
| 到达触发时间却未执行 | 任务已停用，或应用没有在线的执行器；时区不正确时触发时间偏移，未设置时区时按 UTC 计算 |
| 重启后漏掉的执行 | 停机 10 分钟内恢复的补跑一次，超过的不再补跑 |
| 执行一直为「排队」 | 排队超过 10 分钟会记为「已跳过」 |

## 本地开发

`deploy/local-test/` 提供使用当前源码在本机运行的一套文件，步骤见[说明](deploy/local-test/README.md)。

## 参与开发

`make` 构建控制台页面（`web/`）和中心的可执行文件（`bin/job-center`）；Go 代码使用 `gofmt` 格式化，前端使用 `npm run lint`。
提交前运行测试：

| 命令 | 说明 |
| --- | --- |
| `make test` | 中心的全部测试，默认使用 SQLite；CI 另外在 MySQL、PostgreSQL 上各运行一遍 |
| `make sdk-test`、`make java-test` | Go SDK、Java Starter 的全部测试 |
| `make sdk-e2e`、`make java-e2e` | 端到端测试：实际启动一个中心，由两个 SDK 的示例程序连接并执行一轮 |
| `make dev` | 启动开发用的中心，数据位于 `./data`；须先设置令牌：`JOB_CENTER_EXECUTOR_TOKEN=<令牌> make dev` |

在指定的数据库上运行测试时，设置环境变量 `JOB_CENTER_TEST_DATABASE`，取值为 `mysql://…` 或 `postgres://…`。
该操作会清空库中的表，只能指向专门用于测试的库。

### 目录结构

```text
job-center/
├── internal/            中心源码：接口、任务、调度、存储、告警、报表等
├── web/                 控制台页面（React + Ant Design）
├── sdk/go/              Go SDK（example/ 为可运行的示例程序）
└── sdk/java/            Java Starter
```

## 更多文档

| 文档 | 内容 |
| --- | --- |
| [docs/configuration.md](docs/configuration.md) | 全部配置项、数据库、时区、反向代理、升级与备份 |
| [docs/protocol.md](docs/protocol.md) | 执行器接入协议：心跳、下发执行、任务设置、任务依赖的规则 |
| [docs/api.md](docs/api.md) | 管理接口：登录、任务、执行、用户、告警、报表、指标 |
| [sdk/go/README.md](sdk/go/README.md) | Go SDK 的使用说明 |
| [sdk/java/README.md](sdk/java/README.md) | Java Starter 的使用说明 |
| [deploy/local-test/README.md](deploy/local-test/README.md) | 本地测试环境的启动步骤 |
| [CHANGELOG.md](CHANGELOG.md) | 各版本的变化 |

## 许可证

[Apache-2.0](LICENSE)
