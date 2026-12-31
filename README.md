# job-center

[![CI](https://github.com/Lookfukc/job-center/actions/workflows/ci.yml/badge.svg)](https://github.com/Lookfukc/job-center/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Lookfukc/job-center)](https://github.com/Lookfukc/job-center/releases)
[![Go SDK](https://img.shields.io/github/v/release/Lookfukc/job-center/sdk/go?label=go%20sdk)](https://github.com/Lookfukc/job-center/tree/sdk/go)
[![Java Starter](https://img.shields.io/maven-central/v/io.github.lookfukc/job-center-spring-boot-starter)](https://central.sonatype.com/artifact/io.github.lookfukc/job-center-spring-boot-starter)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

轻量的定时任务调度中心，使用 Go 编写，自带控制台。任务在业务程序代码中声明（类似 Spring 的 `@Scheduled`），
触发时间、超时时长、失败重试次数集中定义，启动后自动注册到调度中心；在控制台可查看每个任务的执行记录和日志，也可临时修改设置、手动执行、终止执行。

- **代码即配置**：任务与设置一同在代码中声明，无需在控制台逐个创建。调整定时表达式、增加超时等修改在控制台保存后立即生效，无需发版。
- **两种语言的接入方式**：Spring Boot 使用 starter，在方法上标注 `@JobCenterJob`；Go 使用 SDK，一个结构体注册一个函数。两者功能对等。
- **支持多实例、多任务**：应用有多个实例时，任务可轮流下发、优先下发给上次成功的实例，也可让每个实例各执行一个分片（分片广播）。上一次尚未结束又到触发时间时，可排队、丢弃、覆盖，或只保留最后一次（合并）。中心自身也可多实例部署。
- **单个可执行文件**：控制台、管理接口、执行器接口使用同一端口。部署时仅执行器令牌为必填项，其余均有默认值。数据可存储于 SQLite、MySQL 或 PostgreSQL，切换只需修改一行配置。
- **中心不依赖任何中间件**：无需 MQ、etcd，除数据库外无需安装其他组件。
- **内置告警和指标**：任务连续失败、执行器全部离线时，发送告警到企业微信、飞书、钉钉或邮箱；`/metrics` 提供执行、排队、耗时、告警指标，接入 Prometheus 后可用于绘图和告警。

```
        ┌────────────┐  心跳（任务清单、应用设置）  ┌──────────────────┐
        │            │ ─────────────────────────▶│                  │
        │  业务程序   │                           │    调度中心       │◀── 浏览器打开控制台
        │ + 执行器    │ ◀─────────────────────────│  （调度 + 存储）   │
        │            │  按计划下发执行、查询状态    │                  │
        └────────────┘  ─────────────────────────▶│                  │
                                       日志、结果   └──────────────────┘
```

- [工作方式](#工作方式)
- [部署](#部署)
- [配置](#配置)
- [接入业务程序](#接入业务程序)
- [时区](#时区)
- [告警](#告警)
- [指标](#指标)
- [控制台](#控制台)
- [本地测试](#本地测试)
- [反向代理](#反向代理)
- [目录结构](#目录结构)
- [参与开发](#参与开发)
- [发布新版本](#发布新版本)

## 工作方式

1. 业务程序启动后向调度中心上报心跳，附带声明的任务清单和应用设置（时区等）。默认每 30 秒一次。
2. 中心记录任务清单。代码中已声明而中心尚未注册的任务，可自动注册，也可在控制台点击「创建」。
3. 到达定时表达式指定的时间，中心把执行下发给该应用的一个在线实例，业务程序中的执行器调用对应的函数。
4. 执行过程中的日志分批上报到中心。结束后中心记录结果；失败时按任务的重试设置重试。
5. 执行器进程终止或网络中断时，中心检测到后将该次执行标记为「失联」，不会留下长期处于「执行中」的记录。

设置可在两处定义：代码中为默认值，控制台修改过的项优先，可随时在控制台撤销修改、恢复代码中的值。

中心可多实例运行（共用一个数据库），调度仅由其中一个实例（主实例）执行，主实例故障时其余实例在 30 秒内自动接管。此时数据库须使用 MySQL 或 PostgreSQL，SQLite 仅支持单个中心实例。各机器时钟须保持同步（使用 NTP）：主实例的选举、同一触发时间创建执行记录的次数，均依据各机器的时钟和数据库共同判定。

## 部署

镜像发布在 GitHub 容器仓库：`ghcr.io/lookfukc/job-center`。使用 `docker run` 或 compose 文件启动，并传入配置项即可。

### 运行要求

| 项目 | 配置方式 |
| --- | --- |
| 端口 | 映射容器的 `8080` 端口。控制台、管理接口、执行器接口均使用该端口，业务程序须能访问 |
| 数据目录 | 挂载卷到 `/data`。任务档案、执行记录、日志、管理员用户均存储在此，更换版本、重建容器不会丢失。切换为 MySQL、PostgreSQL 后，上述数据存储在数据库中，该卷仅保留少量文件 |
| 配置项 | 通过环境变量传入（`docker run` 的 `-e`，或 compose 的 `environment`）。**执行器令牌为必填项**，其余不设置时使用默认值 |

机器上须已安装 Docker。

### 配置项

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `JOB_CENTER_EXECUTOR_TOKEN` | **无，必填** | 执行器令牌，至少 16 位随机字符。业务程序连接中心时须使用相同的值。生成方式：`openssl rand -hex 16` |
| `JOB_CENTER_DATABASE` | `sqlite:///data/job-center.db` | 数据库地址。不设置时使用 SQLite，文件位于上述挂载的数据目录中，无需另行安装数据库。MySQL、PostgreSQL 的地址格式见[数据库](#数据库) |
| `JOB_CENTER_ADMIN_USER` | `admin` | 管理员用户名。数据库中尚无管理员时（首次启动），使用该值创建第一个管理员 |
| `JOB_CENTER_ADMIN_PASSWORD` | `admin` | 管理员密码。不可为空，不可包含空白字符 |
| `JOB_CENTER_ADDRESS` | `:8080` | 容器内的监听地址，固定为 8080。需要通过其他端口访问时，修改端口映射即可，无需修改该项 |

全部配置项及含义见[配置](#配置)。

### 使用 docker run

```sh
docker pull ghcr.io/lookfukc/job-center:0.7.0

docker run -d \
  --name job-center \
  --restart unless-stopped \
  -p 8080:8080 \
  -e JOB_CENTER_EXECUTOR_TOKEN='<至少 16 位的令牌>' \
  -v job-center-data:/data \
  ghcr.io/lookfukc/job-center:0.7.0
```

`-e` 所在行为必填项。数据库无需指定：默认为 SQLite，文件位于数据卷中，无需另行安装数据库。使用 MySQL 或 PostgreSQL 时，增加一行 `-e JOB_CENTER_DATABASE`，值为对应的地址（须先创建数据库，地址中主机的写法见[数据库](#数据库)）。以下两种各写一行，按实际使用的数据库选择其一：

```sh
  -e JOB_CENTER_DATABASE='mysql://job_center:密码@host.docker.internal:3306/job_center?charset=utf8mb4' \
  -e JOB_CENTER_DATABASE='postgres://job_center:密码@host.docker.internal:5432/job_center?sslmode=disable' \
```

其余配置项均为可选，每增加一项配置，增加一行 `-e`。

### 写入自定义 compose 文件

将以下内容添加到自定义的 `docker-compose.yml` 中，与其他服务并列：

```yaml
services:
  job-center:
    image: ghcr.io/lookfukc/job-center:0.7.0
    container_name: job-center
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      JOB_CENTER_EXECUTOR_TOKEN: "<至少 16 位的令牌>"
      # 数据库地址，可省略。省略时使用以下地址：SQLite，文件位于下方的数据卷中。
      # 使用 MySQL、PostgreSQL 时将值替换为对应的地址，主机填写数据库的服务名或容器名，见「数据库」一节
      JOB_CENTER_DATABASE: "sqlite:///data/job-center.db"
      # 以下两项可选，不设置时使用默认值
      # JOB_CENTER_ADMIN_PASSWORD: "<自定义密码>"
    volumes:
      - job-center-data:/data

volumes:
  job-center-data:
```

文件中已有 `volumes:` 段时，将 `job-center-data:` 添加到其下即可，不要重复定义。

业务程序也在该 compose 文件中时，其配置中的中心地址可直接填写 `http://job-center:8080`（服务名）。

仓库根目录的 [`docker-compose.yml`](docker-compose.yml) 提供完整配置（包含健康检查和日志大小限制），可直接使用或引用其中片段。

### 启动后

1. **确认启动**：执行 `docker logs job-center`（compose 启动的使用 `docker compose logs`）。日志中出现 `job-center 启动` 和 `开始监听` 两行即为正常。容器持续重启说明配置项有误，日志最后一行为原因，常见原因是未设置令牌、令牌不足 16 位。

2. **登录**：在浏览器打开 `http://机器地址:宿主机端口`。映射为 `8080:8080` 时地址为 `http://机器地址:8080`；为 `1080:8080` 时地址为 `http://机器地址:1080`。用户名 `admin`，密码 `admin`。
3. **接入业务程序**：在业务程序的配置文件中填写中心地址、应用名、令牌，见[接入业务程序](#接入业务程序)。需要预先体验时，可在本机运行[中心自带的示例执行器](#运行中心自带的示例执行器)。

### 修改配置后

修改 `-e` 的值或 compose 中的 `environment` 后，重新启动即可生效：`docker run` 启动的，先执行 `docker rm -f job-center`，再使用相同的命令重新启动；compose 启动的，修改后执行 `docker compose up -d`，容器将按新配置重建。数据保存在数据卷中，不会丢失。

- **更换执行器令牌**：所有业务程序的配置也须更换为新令牌并重启，否则其心跳将被拒绝。
- **更换管理员用户名或密码**：仅在数据库中尚无管理员时生效。已启动过的实例，请在控制台修改密码。
- **更换数据库地址**：等同于切换到一个空库，原数据库中的数据不会迁移。

### 日常维护

```sh
docker logs -f --tail 100 job-center            # 查看日志
docker stop job-center && docker start job-center   # 停止后重新启动
```

**备份数据**：将数据卷中的内容打包。卷名：`docker run` 启动的为 `job-center-data`；compose 启动的带项目名前缀（`<项目名>_job-center-data`，可通过 `docker volume ls` 查看）。

```sh
docker run --rm -v job-center-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/job-center-data-$(date +%F).tgz -C /data .
```

**恢复**：先停止中心，将备份包解压到数据卷，再启动：

```sh
docker stop job-center
docker run --rm -v job-center-data:/data -v "$PWD":/backup alpine \
  sh -c 'rm -rf /data/* && tar xzf /backup/job-center-data-日期.tgz -C /data'
docker start job-center
```

使用 MySQL、PostgreSQL 时按数据库自身的方式备份，中心无需备份其他内容。

**升级**：更换为新版本镜像后重新启动。新版本首次启动时自动补齐表结构，无需人工操作。

```sh
docker pull ghcr.io/lookfukc/job-center:<新版本号>
docker rm -f job-center
# 使用与首次相同的 docker run 命令重新启动，镜像版本替换为新版本
```

**卸载**：

```sh
docker rm -f job-center                 # 删除容器，保留数据
docker volume rm job-center-data        # 同时删除数据，所有记录清空且无法恢复
```

### 无需 Docker：直接运行可执行文件

在 [Releases](https://github.com/Lookfukc/job-center/releases) 下载对应平台的压缩包，解压后仅有一个可执行文件，控制台已内嵌其中：

```sh
tar xzf job-center_0.7.0_linux_amd64.tar.gz
JOB_CENTER_EXECUTOR_TOKEN='<至少 16 位的令牌>' ./job-center
```

令牌为必填项。数据库无需指定：默认为 SQLite，地址为相对路径时，文件相对于启动目录，上述命令的库文件位于启动目录下的 `data/job-center.db`。使用 MySQL、PostgreSQL 时设置 `JOB_CENTER_DATABASE`，格式见[数据库](#数据库)。长期运行时，将启动命令交给 systemd 等进程管理器，环境变量写入其配置。

<details>
<summary>通过配置文件配置，而非环境变量</summary>

参照仓库中的 [`config.example.yaml`](config.example.yaml) 编写 `config.yaml`，启动时用 `-c` 指定；使用 Docker 时将其挂载为容器内的 `/etc/job-center/config.yaml`，中心启动时自动读取。
配置文件中的项与环境变量一一对应，见[配置](#中心的配置)。两者同时提供时环境变量优先。

</details>

### 常见问题

<details>
<summary>无法拉取镜像</summary>

无法访问 `ghcr.io` 时，在可访问的机器上拉取后传输到目标服务器：

```sh
docker pull ghcr.io/lookfukc/job-center:0.7.0
docker save ghcr.io/lookfukc/job-center:0.7.0 | gzip > job-center.tar.gz
# 传输到服务器后
docker load < job-center.tar.gz
```

也可将其推送到自定义镜像仓库，启动时使用自定义地址。

</details>

<details>
<summary>容器持续重启</summary>

查看日志最后一行（`docker logs job-center --tail 100`），常见原因如下：

| 日志内容 | 处理方式 |
| --- | --- |
| `必须设置 executor_token` 或 `executor_token 至少 16 位` | 未设置 `JOB_CENTER_EXECUTOR_TOKEN`，或长度不足 16 位 |
| `admin_password 不合法` | 密码为空，或包含空格、换行 |
| `database 取值非法` | 数据库地址须以 `sqlite://`、`mysql://` 或 `postgres://` 开头 |
| 连不上数据库 | 地址、用户名、密码错误，或数据库未允许该机器访问 |

</details>

<details>
<summary>控制台可访问，但业务程序未出现在「执行器」中</summary>

- 业务程序配置中的中心地址（`server`）须为业务程序**可访问**的地址。业务程序也在 Docker 中时，`localhost` 指其所在容器。
- 令牌须与 `JOB_CENTER_EXECUTOR_TOKEN` 完全一致。
- 执行器监听地址（`advertise`）须为**中心可访问**的地址：业务程序在 Docker 中、中心在宿主机上时，不可填写 `127.0.0.1`，须填写容器名或宿主机在 Docker 网络中的地址。

查看业务程序的启动日志，连接失败时会持续输出原因。

</details>

<details>
<summary>任务到达触发时间却未执行</summary>

- 任务处于停用状态，或代码中已删除该任务（列表中有「代码中已删除」标记）。
- 该应用没有在线实例，或在线实例未上报该任务（查看「执行器」页）。
- 时区不正确：定时表达式按应用的时区计算，未设置时区时为 UTC。例如配置 `0 0 2 * * *` 且未设置时区时，触发时间为 UTC 2:00，而非北京时间。在业务程序的配置中设置 `timezone`，见[时区](#时区)。

在「执行记录」页可查看每次执行的结果：未下发的执行标记为失败或已跳过，并注明原因。

</details>

<details>
<summary>忘记管理员密码</summary>

管理员用户仅在数据库中尚无管理员时按配置创建。删除数据卷后重新启动，中心将按配置重建管理员用户，但任务档案和执行记录将同时清空。

仅需修改密码且需保留数据时：直接更新数据库中 `admins` 表的密码哈希（bcrypt）。

</details>

## 配置

配置按范围分为以下几类：

| 配置内容 | 配置位置 |
| --- | --- |
| 中心自身：监听地址、数据库、管理员用户、执行器令牌 | 中心的 `docker-compose.yml`（环境变量），或配置文件 |
| 业务程序连接中心：中心地址、应用名、令牌 | 业务程序配置文件中的 `job-center` 段 |
| 各应用在中心侧的设置：自动注册、时区、记录保留天数、日志级别 | 同上，与连接配置一同定义，随心跳上报到中心 |

业务程序的配置写在其自身的配置文件中：Go 使用 YAML、TOML 或 JSON，Spring 使用 `application.yml`。格式见[接入业务程序](#接入业务程序)。

### 中心的配置

| 项（环境变量） | 配置文件键 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `JOB_CENTER_EXECUTOR_TOKEN` | `executor_token` | **无默认值** | 执行器令牌，至少 16 位。执行器连接中心、中心回调执行器时均须携带 |
| `JOB_CENTER_DATABASE` | `database` | `sqlite://data/job-center.db` | 数据库地址。不设置时为启动目录下的 SQLite 文件，中心多实例部署时须更换为 MySQL 或 PostgreSQL。格式见[数据库](#数据库) |
| `JOB_CENTER_ADMIN_USER` | `admin_user` | `admin` | 管理员用户名。数据库中尚无管理员时（首次启动），使用该值创建第一个管理员 |
| `JOB_CENTER_ADMIN_PASSWORD` | `admin_password` | `admin` | 管理员密码。不可为空，不可包含空白字符 |
| `JOB_CENTER_ADDRESS` | `address` | `:8080` | 监听地址。容器内固定为 8080，更换端口时修改 Compose 的端口映射即可 |

**执行器令牌为必填项**，其余四项不设置时使用默认值。配置可写在环境变量或配置文件中，两者同时提供时环境变量优先。

中心自身的日志固定为 info 级别的文本，通过 `docker compose logs` 查看。访问令牌 2 小时过期，控制台自动续期，无需处理。

### 应用的设置

每一项均为可选，写在**业务程序的执行器配置**中，与中心地址一同配置：

| 项 | Go 配置键 | Spring 属性 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| 自动注册 | `auto-create` | `job-center.auto-create` | `false` | 执行器已上报、中心尚未注册的任务，自动注册。未开启时在控制台「执行器」页点击「创建」 |
| 时区 | `timezone` | `job-center.timezone` | `UTC` | 该应用的定时表达式所依据的时区，例如 `Asia/Shanghai`。见[时区](#时区) |
| 记录保留天数 | `retention-days` | `job-center.retention-days` | `30` | 中心保留该应用执行记录和日志的天数，超过后清理。`-1` 表示永久保留 |
| 日志级别 | `log-level` | `job-center.log-level` | `info` | 任务执行时上报到中心的日志级别：`debug`、`info`、`warn`、`error` 及更高级别 |

这些设置**按应用生效**，同一应用的各实例须配置为相同值，中心以最近一次心跳为准。
在控制台「执行器」页的应用列表中，可查看每个应用当前生效的值。

### 数据库

`database`（`JOB_CENTER_DATABASE`）不设置时使用 SQLite：库文件位于启动目录下的 `data/job-center.db`（容器中为数据卷内的 `/data/job-center.db`），无需额外准备。仅运行单个中心实例时即可满足需求，任务仍可分发到多台机器上的执行器执行。

调度中心多实例部署（一个实例停止后由其余实例继续调度）时，各中心实例**必须共用同一个数据库**，此时须更换为 MySQL 或 PostgreSQL：若每个中心实例各用一个 SQLite 文件，实例之间互不可见，同一任务会被每个实例各触发一次。使用 MySQL 或 PostgreSQL 需完成两步：正确填写地址，并创建数据库和用户。

#### 地址格式

```text
sqlite:///data/job-center.db                                   SQLite，无需另行安装数据库，文件位于上述挂载的数据目录中。也可使用相对路径：sqlite://data/job-center.db
mysql://用户:密码@主机:3306/job_center?charset=utf8mb4          MySQL，库名后可附带驱动参数
postgres://用户:密码@主机:5432/job_center?sslmode=disable        PostgreSQL
```

地址格式为 `类型://用户:密码@主机:端口/库名`，其后可附带参数。

- 密码中的 `@`、`:`、`/` 等字符无需转义，按字面填写。
- MySQL 建议附带 `charset=utf8mb4`。无需设置 `parseTime`、`loc`，时间在数据库中以整数存储。
- PostgreSQL 的 `sslmode=disable` 表示连接不加密。数据库要求加密连接时，替换为 `sslmode=require`。
- 更换数据库地址等同于切换到一个空库，原数据库中的数据不会迁移。

#### 主机地址

中心运行在容器中时，主机须为**容器内可连接**的地址。容器内的 `localhost`、`127.0.0.1` 指容器自身，无法连接到宿主机上的数据库。

| 数据库位置 | 主机地址 |
| --- | --- |
| 安装在运行 Docker 的机器上，未运行在容器中 | `host.docker.internal` |
| 运行在容器中，与中心处于同一 Docker 网络 | 该容器的名称。同一 compose 文件中的服务默认处于同一网络，填写服务名，例如 `mysql` |
| 运行在容器中，但不在中心的网络内 | 先将其接入中心所在网络，再按上一行填写 |
| 位于另一台机器 | 该机器的 IP 或域名 |
| 与中心运行在同一容器 | 不支持，镜像内仅包含中心程序 |

端口一律填写数据库**容器内的**端口（MySQL `3306`，PostgreSQL `5432`），而非映射到宿主机的端口。

**安装在本机，未运行在容器中**

以下两行分别为两种数据库的写法，按实际使用的数据库选择其一：

```sh
  -e JOB_CENTER_DATABASE='mysql://job_center:密码@host.docker.internal:3306/job_center?charset=utf8mb4' \
  -e JOB_CENTER_DATABASE='postgres://job_center:密码@host.docker.internal:5432/job_center?sslmode=disable' \
```

Windows、macOS 上的 Docker Desktop 内置 `host.docker.internal`。Linux 上不支持，`docker run` 时须增加一行（Docker 20.10 及以上）：

```sh
  --add-host=host.docker.internal:host-gateway \
```

数据库还须允许从其他地址连接，因为数据库看到的来源地址为 Docker 网段，而非本机：

- MySQL：用户允许的来源填写 `%`（下文创建用户的语句即为此设置）。MySQL 仅监听 `127.0.0.1` 时，将配置中的 `bind-address` 修改为 `0.0.0.0` 后重启。
- PostgreSQL：将 `listen_addresses` 设为 `*`，在 `pg_hba.conf` 中增加一行 `host all all 0.0.0.0/0 scram-sha-256`。该配置表示允许任意地址连接，但须提供密码；仅允许内网连接时，将 `0.0.0.0/0` 替换为内网网段。旧版本 PostgreSQL 将 `scram-sha-256` 替换为 `md5`。

**运行在同一个 compose 文件中的一个服务**

同一 compose 文件中的服务通过服务名互相访问。添加数据库服务后，中心地址中的主机填写 `mysql`：

```yaml
services:
  job-center:
    image: ghcr.io/lookfukc/job-center:0.7.0
    environment:
      JOB_CENTER_EXECUTOR_TOKEN: "<至少 16 位的令牌>"
      JOB_CENTER_DATABASE: "mysql://job_center:密码@mysql:3306/job_center?charset=utf8mb4"
    # 端口、数据卷参照上文「写入自定义 compose 文件」一节

  mysql:
    image: mysql:8.0
    # 使 MySQL 自动创建的数据库使用 utf8mb4
    command: --character-set-server=utf8mb4 --collation-server=utf8mb4_unicode_ci
    environment:
      MYSQL_DATABASE: job_center
      MYSQL_USER: job_center
      MYSQL_PASSWORD: "<密码>"
      MYSQL_ROOT_PASSWORD: "<root 密码>"
    volumes:
      - mysql-data:/var/lib/mysql

volumes:
  mysql-data:
```

MySQL 官方镜像会根据上述环境变量自动创建数据库和用户，此种情况无需再执行 SQL。使用 PostgreSQL 时，将 `mysql` 段替换为以下内容，中心地址相应填写为 `postgres://job_center:密码@postgres:5432/job_center?sslmode=disable`：

```yaml
  postgres:
    image: postgres:17
    environment:
      POSTGRES_DB: job_center
      POSTGRES_USER: job_center
      POSTGRES_PASSWORD: "<密码>"
    volumes:
      - postgres-data:/var/lib/postgres/data
```

**运行在已有容器中，但不在中心的网络内**

先查看数据库容器所在的网络，启动中心时将中心加入同一网络。中心已在运行时，使用新的数据库地址重建一次：

```sh
docker inspect <数据库容器> --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}}{{"\n"}}{{end}}'

docker run ... --network <上一步查到的网络名> \
  -e JOB_CENTER_DATABASE='mysql://用户:密码@<数据库容器名>:3306/job_center?charset=utf8mb4' \
  ...
```

#### 创建数据库和用户

无需建表：中心启动时自动建表，升级版本时自动更新表结构，共八张（`admins`、`sessions`、`instances`、`app_settings`、`jobs`、`job_runs`、`run_logs`、`locks`）。只需创建一个空库，并提供一个有建表权限的用户。使用上述 compose 方式时，数据库镜像已自动完成；其他情况在数据库中执行以下 SQL。

MySQL：

```sql
CREATE DATABASE job_center CHARACTER SET utf8mb4;
CREATE USER 'job_center'@'%' IDENTIFIED BY '<密码>';
GRANT ALL PRIVILEGES ON job_center.* TO 'job_center'@'%';
```

- `CHARACTER SET utf8mb4` 不可省略。任务名称、日志包含中文和表情符号，其他字符集无法存储。MySQL 5.7 的默认字符集为 latin1，省略时创建的库为 latin1。
- `'%'` 表示允许任意地址使用该用户连接。中心运行在容器中时，连接来源为容器地址，填写 `localhost` 将无法连接。
- 最后一条语句授予的权限为中心所需的全部权限：建表、改表、删表、读写。

PostgreSQL：

```sql
CREATE USER job_center WITH PASSWORD '<密码>';
CREATE DATABASE job_center OWNER job_center;
```

该用户为数据库的 owner，具备建表、改表、读写权限。数据库编码须为 `UTF8`，PostgreSQL 官方镜像和常见安装包默认均为该编码。

#### 支持的版本

| 数据库 | 版本 |
| --- | --- |
| MySQL | 5.7 及以上 |
| PostgreSQL | 13 及以上 |

不支持 MySQL 5.6 及以下版本：某张表的唯一索引在 utf8mb4 下超过其长度上限，建表会失败。

## 接入业务程序

在业务程序自身的配置文件中填写三项内容：中心地址、应用名、令牌。

### Spring Boot

依赖（JDK 11 及以上，Spring Boot 2.1 至 4.2）：

```xml
<dependency>
    <groupId>io.github.lookfukc</groupId>
    <artifactId>job-center-spring-boot-starter</artifactId>
    <version>0.4.0</version>
</dependency>
```

在 `application.yml` 中添加以下配置：

```yaml
job-center:
  server: http://job-center:8080       # 中心地址
  app: orders                          # 应用名，同一应用的各实例须一致
  token: 至少 16 位的字符串             # 与中心的 JOB_CENTER_EXECUTOR_TOKEN 相同
  timezone: Asia/Shanghai              # 可选：定时表达式按北京时间计算
  auto-create: true                    # 可选：代码中的任务自动注册，无需在控制台点击「创建」
```

在方法上标注注解即定义为任务：

```java
@Component
public class SettlementJobs {

    @JobCenterJob(name = "nightly-settle", cron = "0 0 2 * * *", timeout = "10m")
    public String settle() {
        // ...
        return "OK";
    }
}
```

在控制台可查看每次执行的日志、结果和失败原因，可手动执行、终止、临时修改参数和定时表达式。
完整说明见 [sdk/java/README.md](sdk/java/README.md)。

### Go

依赖（Go 1.21 及以上，仅依赖标准库）：

```sh
go get github.com/Lookfukc/job-center/sdk/go@latest
```

在程序自身的配置文件中添加以下配置。YAML：

```yaml
job-center:
  server: http://job-center:8080
  app: orders
  token: 与中心配置相同的执行器令牌
  timezone: Asia/Shanghai          # 可选：定时表达式按北京时间计算
  auto-create: true                # 可选：代码中的任务自动注册
```

TOML：

```toml
[job-center]
server = "http://job-center:8080"
app = "orders"
token = "与中心配置相同的执行器令牌"
timezone = "Asia/Shanghai"
auto-create = true
```

也可使用 JSON。使用程序自身的配置库读取文件，将解析出的配置段传给 SDK，再注册任务：

```go
type File struct {
    JobCenter map[string]any `yaml:"job-center"` // 使用 TOML 时将标签写为 `toml:"job-center"`
}

func main() {
    data, err := os.ReadFile("config.yaml")
    if err != nil {
        log.Fatal(err)
    }
    var file File
    if err := yaml.Unmarshal(data, &file); err != nil {
        log.Fatal(err)
    }
    if err := jobcenter.Configure(file.JobCenter); err != nil {
        log.Fatal(err) // 配置缺失或错误时在此处报错
    }
    log.Fatal(jobcenter.Run())
}

// 注册任务：设置写在代码中。可集中放在一个文件中，也可分散到各自的业务包中。
func init() {
    jobcenter.MustRegister(jobcenter.Job{
        Name:    "cleanup",
        Title:   "清理临时文件",
        Cron:    "0 3 * * *",
        Param:   "/tmp/app",
        Timeout: 10 * time.Minute,
        Run: func(ctx context.Context) (string, error) {
            jobcenter.Logger(ctx).Info("开始清理", "目录", jobcenter.Param(ctx)) // 日志可在控制台查看
            n, err := clean(ctx, jobcenter.Param(ctx))
            if err != nil {
                return "", err // 返回 error 表示本次执行失败
            }
            return fmt.Sprintf("删了 %d 个文件", n), nil // 返回的字符串为执行结果
        },
    })
}
```

`server` 填写业务程序可访问的中心地址：`http://中心所在主机:8080`；同一 Docker 网络内可填写服务名 `http://job-center:8080`。

SDK 中任务的执行超时、并发策略、重试次数、路由实例均可在代码中设置，也可在控制台修改。完整说明见 [sdk/go/README.md](sdk/go/README.md)。

### 任务设置的生效位置

- **代码中**：每个任务的定时表达式、超时、重试、路由、阻塞策略，以及上述应用级的 `timezone`。这些是默认值。
- **控制台**：修改过的项优先，可随时在控制台撤销修改、恢复代码中的值。代码中已删除的任务，在列表中标记为「代码中已删除」，停止定时执行。

### 运行中心自带的示例执行器

仓库中的 `sdk/go/example` 是可直接运行的示例程序，注册了两个任务，通过环境变量传入配置：

```sh
JOB_CENTER_SERVER=http://127.0.0.1:8080 \
JOB_CENTER_APP=demo \
JOB_CENTER_EXECUTOR_TOKEN=与中心配置相同的执行器令牌 \
go run ./sdk/go/example
```

运行后，控制台「执行器」页显示 `demo` 应用，可在任务页手动执行其任务。

## 时区

定时表达式按**应用自身的时区**计算。该时区写在业务程序的执行器配置中（`timezone`），随心跳上报到中心；未设置时为 UTC。
同一中心下的不同应用可使用各自的时区。中心容器的时区、`TZ` 变量的取值均不影响任务的触发时间。

为单个任务指定时区时，在表达式前添加 `CRON_TZ=时区名 `（注意末尾有一个空格）：

| 表达式 | 含义 |
| --- | --- |
| `0 0 2 * * *` | 应用时区每天 2:00。未设置时区时为 UTC 2:00 |
| `CRON_TZ=Asia/Shanghai 0 0 2 * * *` | 北京时间每天 2:00，与应用配置的时区无关 |
| `0 0 9 * * MON-FRI` | 应用时区工作日 9:00 |

控制台中的时间（执行记录的触发时刻、日志时间等）按浏览器时区显示。下载的日志文件和导出的压缩包中，时间按该应用的时区写入。

## 告警

任务发生异常时发送到群或邮箱：支持企业微信、飞书、钉钉的群机器人及邮件。
设置位于控制台「告警设置」页，存储在中心数据库中，整个中心共用一份，无需修改配置、无需重启，保存后立即生效。

通知以下事件：

| 通知时机 | 说明 |
| --- | --- |
| 任务连续失败 | 连续失败达到设定次数后通知，默认首次失败即通知。任务配置了重试时，仍将重试的那次不计入，重试也失败后才计为一次；结果始终未上报的（失联）也计为失败 |
| 任务恢复 | 已通知失败的任务之后执行成功时，再通知「恢复了」 |
| 执行器全部离线 | 一个应用的执行器全部不在线时通知，恢复在线时再通知一次。可关闭 |

同一事件通知后，默认 30 分钟内不重复；超过该时段仍在失败，再通知一次。每小时最多记录 50 条，「告警记录」页保留 30 天。

### 群机器人

在群中添加机器人，将其 Webhook 地址填写到对应渠道：

| 渠道 | 地址格式 | 获取位置 |
| --- | --- | --- |
| 企业微信 | `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…` | 群聊设置 → 群机器人 → 添加 |
| 飞书 | `https://open.feishu.cn/open-apis/bot/v2/hook/…` | 群设置 → 群机器人 → 添加机器人 |
| 钉钉 | `https://oapi.dingtalk.com/robot/send?access_token=…` | 群设置 → 智能群助手 → 添加机器人 |

飞书、钉钉的机器人可启用「签名校验」：启用后将密钥填写到「签名密钥」中，中心发送消息时附带时间戳和签名。

### 邮件

只需填写三项：发信邮箱、密码（授权码）、收件人。常见邮箱的 SMTP 服务器、端口、加密方式根据发信邮箱自动填写；
自建邮箱，点击「高级设置」填写服务器和端口。

QQ 邮箱、163 邮箱等须先在邮箱设置中开启 SMTP 服务，获取授权码（非登录密码），填写到「密码（授权码）」中；
企业邮箱一般直接使用登录密码。手动填写端口时注意：SSL 使用 465，其余使用 587。

| 邮箱 | SMTP 服务器 | 端口 | 加密方式 |
| --- | --- | --- | --- |
| QQ 邮箱 | `smtp.qq.com` | 465 | SSL |
| 腾讯企业邮 | `smtp.exmail.qq.com` | 465 | SSL |
| 163 邮箱 | `smtp.163.com` | 465 | SSL |
| 126 邮箱 | `smtp.126.com` | 465 | SSL |
| 阿里云邮箱 | `smtp.aliyun.com` | 465 | SSL |
| 阿里企业邮 | `smtp.qiye.aliyun.com` | 465 | SSL |
| Gmail | `smtp.gmail.com` | 587 | STARTTLS |

每个渠道的卡片均有「发送测试」：按当前填写的值发送一条，无需先保存。
密钥和密码保存后不再显示，留空表示不修改。

发送失败的告警（机器人已删除、密码错误等）按 10 秒、30 秒、1 分钟、5 分钟各重试一次，全部失败后记录到「告警记录」中，状态为「发送失败」，鼠标悬停可查看原因。

## 指标

中心在 `/metrics` 提供 Prometheus 格式的指标，接入 Prometheus 后可用于绘图和告警。该地址**无需登录**，与控制台、接口使用同一端口。

**准备工作**：一个 Prometheus 实例。在其配置中添加抓取配置：

```yaml
scrape_configs:
  - job_name: job-center
    metrics_path: /metrics
    static_configs:
      - targets: ["10.0.0.5:8080"] # 中心的地址和端口
```

修改后重启 Prometheus，打开 Status → Targets，`job-center` 显示 UP 即表示已接入。
中心多实例部署时，每个实例都写入 `targets`：执行次数、告警数等指标由各进程分别统计，需由 Prometheus 汇总；任务数、排队数等直接查询数据库，各实例的值相同。

**Grafana**：仓库提供现成的面板 [`docs/grafana-dashboard.json`](docs/grafana-dashboard.json)。在 Grafana 中选择 Dashboards → New → Import，导入该文件，数据源选择 Prometheus。面板包含：每分钟执行次数、成功率、当前未完成的执行、执行耗时（P50 / P95 / P99）、任务数、执行器、告警、调度主实例、请求、进程内存。

### 指标列表

| 指标 | 说明 |
| --- | --- |
| `job_center_runs_total{app, status, trigger}` | 已结束的执行次数，按应用、状态、触发方式分组 |
| `job_center_run_duration_seconds` | 单次执行耗时的分布，按应用。分位数使用 `histogram_quantile` 计算 |
| `job_center_runs_active{app, status}` | 当前未完成的执行：排队中、执行中 |
| `job_center_runs_overdue{app}` | 创建超过一分钟仍未下发的执行数。持续不为 0 说明执行器处理能力不足 |
| `job_center_jobs{app, state}` | 任务数：启用（enabled）、停用（disabled）、代码中已删除（missing） |
| `job_center_executors{app, state}` | 执行器实例数：在线（live）、离线（offline） |
| `job_center_alerts_total{kind, status}` | 记录的告警数，按类型和状态。一条告警记录时计一次 `pending`，每次发送完成后再计一次最终状态 |
| `job_center_alerts_pending`、`job_center_alerts_failed_last_day` | 待发送的告警数；最近 24 小时发送失败的告警数 |
| `job_center_scheduler_leader` | 该实例是否为调度主实例（1 表示是）。所有中心实例的值之和应恰好为 1 |
| `job_center_scheduler_last_tick_seconds` | 主实例最近一次调度距今的秒数。持续增长说明调度阻塞 |
| `job_center_http_requests_total{route, status}` | 已处理的请求数，按路由和状态码类别（2xx、4xx、5xx）分组 |
| `job_center_http_request_duration_seconds` | 请求耗时的分布，按路由 |
| `job_center_db_up`、`job_center_db_connections` | 获取指标时数据库是否可查询；当前数据库连接数 |
| `job_center_build_info`、`job_center_uptime_seconds` | 版本和 Go 版本；运行时长 |
| `go_goroutines`、`go_memstats_*`、`go_gc_runs_total` | Go 运行时指标 |

指标仅包含应用名，不包含任务名：任务数量庞大时，指标数量会随任务数增长。按任务查看成功率、耗时，使用控制台「报表」页。

**两条常用的告警规则**（写在 Prometheus 的规则文件中）：

```yaml
groups:
  - name: job-center
    rules:
      - alert: JobCenterSchedulerStuck
        expr: max(job_center_scheduler_last_tick_seconds) > 30
        for: 1m
        annotations:
          summary: 调度中心已 30 秒未执行调度
      - alert: JobCenterNoLeader
        expr: sum(job_center_scheduler_leader) != 1
        for: 1m
        annotations:
          summary: 调度中心无主实例在调度
```

不需要公开指标时，在反向代理上阻止对 `/metrics` 的访问，或仅允许 Prometheus 所在机器访问（见「反向代理」）。

## 控制台

在浏览器打开中心地址，登录后进入控制台。部署后首次启动创建的用户为管理员（默认 `admin` / `admin`），用户和权限见下文「用户和权限」。

| 页面 | 功能 |
| --- | --- |
| 概览 | 今日概况：0 点至今的执行次数、成功、失败，当前运行中的执行，今日按小时分布，需关注的任务（近期持续失败的、代码中已删除的）、最近的执行、即将触发的执行 |
| 任务 | 按应用筛选、搜索。修改设置（在抽屉中修改，仅提交修改的项，每项可单独恢复代码中的值）、设置上游任务、启用停用、立即执行（可选择触发下游任务）、删除。代码中已声明而中心尚未注册的任务，在此创建 |
| 执行记录 | 按应用、任务、状态、触发方式、时间范围筛选。按筛选条件导出日志：选择日期范围，打包为 zip 下载（每次执行一个文本文件，另附一份清单）。删除所选或按条件清空：仅删除已结束的执行，未结束的须先终止 |
| 执行详情 | 实时日志（按级别过滤、复制），下载该次执行的全部日志，错误和结果，该次执行的详细信息（实例、参数、触发人等） |
| 执行器 | 应用列表（含每个应用的时区、自动注册、记录保留天数）、实例、上报的任务。未注册的任务可直接创建；离线实例可移除，也可一键清理 |
| 依赖关系 | 按应用显示任务之间的依赖图：节点为任务，连线由上游指向下游。点击节点进入任务详情 |
| 告警记录 | 每条通知：时间、类型（任务失败、任务恢复、执行器离线、恢复在线）、内容、状态（待发送、已发送、发送失败）。发送失败的通知，鼠标悬停可查看原因。按类型、状态、时间范围（今天、近 7 天、近 30 天或自选）筛选。删除所选或按条件清空 |
| 告警设置 | 通知条件（连续失败次数、执行器全部离线、静默时间）、通知渠道（企业微信、飞书、钉钉、邮件，每个渠道均可发送测试消息） |
| 报表 | 今天、近 7 天或自选时间范围内：执行次数、成功、失败、已终止、成功率、平均耗时，按小时或按天的分布，每个任务的执行次数、成功率、耗时。点击数字或任务可查看对应的执行记录。分布图右上角的「下载」将该图保存为图片，「导出数据」将整份报表保存为 Excel（汇总、趋势、按任务三张表）。「定时发送」按设定的频率将报表发送到邮箱 |
| 用户管理 | 分页显示，可按用户名搜索。新建、修改、停用、删除用户，重置密码。仅管理员可访问 |
| 操作日志 | 记录操作人、时间、来源地址、调用的接口及结果。按操作人、来源地址、时间范围查询，可导出 Excel |

列表默认每页 12 条，可切换为 24、48、96 条。

### 用户和权限

角色分为两种：**管理员**、**普通用户**。

- 部署后首次启动创建的用户（配置中的 `JOB_CENTER_ADMIN_USER`，默认 `admin`）为管理员，与用户名无关。已部署的实例升级时，数据库中原有的管理员自动保持管理员身份，无需操作。
- 管理员拥有全部权限，可查看全部应用，并可管理用户。
- 普通用户配置三项：菜单权限、应用权限、启停状态。

**菜单权限**按页面勾选，可细化为按钮：

| 页面 | 除查看外可单独勾选的操作 |
| --- | --- |
| 概览、依赖关系、操作日志 | 仅查看 |
| 任务 | 新建、修改、启用停用、手动执行、删除 |
| 执行记录 | 终止、下载日志、导出、删除 |
| 执行器 | 移除实例 |
| 告警记录 | 删除 |
| 报表 | 下载图片、导出数据、定时发送 |
| 告警设置 | 修改、发送测试 |

勾选某个操作时，该页面的「查看」同时勾选。未勾选查看的页面不显示在菜单中，直接输入地址访问时显示「没有权限」；页面中无权限的按钮不显示。直接调用接口时规则相同，见接口文档的「管理接口」。

**应用权限**：普通用户仅能查看勾选给它的应用。任务、执行记录、报表、导出均受此限制，控制台的应用下拉框中仅显示这些应用。未勾选时无法查看任何应用。

其他规则：

- 新建的普通用户默认勾选每个页面的查看、任务的全部操作、执行记录中除删除外的全部操作、报表的下载图片和导出数据；应用权限须手动勾选。
- 停用用户或重置其密码后，其所有登录立即失效。修改菜单权限和应用权限立即生效，该用户无需重新登录。
- 最后一个启用的管理员不可停用、不可删除，也不可改为普通用户。当前登录的用户不可停用、删除自身。
- 用户名不区分大小写；密码仅要求非空且不含空白字符。

### 操作日志

控制台的写操作每次记录一条：操作人、时间、来源地址、调用的接口、请求参数、响应码、耗时。失败的操作同样记录，并附原因。密码、签名密钥仅记录是否提供，不记录明文。保留 90 天。

| 模块 | 记录的操作 |
| --- | --- |
| 账号 | 登录、修改密码 |
| 用户管理 | 新增、修改、删除、重置密码 |
| 任务管理 | 新增、修改、删除、启用、停用、执行、恢复默认设置 |
| 执行记录 | 终止、下载日志、导出日志、删除记录、清空记录 |
| 执行器 | 移除实例、清理离线实例 |
| 告警记录 | 删除记录、清空记录 |
| 告警设置 | 保存设置、发送测试消息 |
| 报表 | 保存定时发送设置、立即发送 |

查询列表、查看详情等读操作不记录。接口为 `GET /api/v1/operation-logs`，字段见接口文档。导出的 Excel 每个工作表 5000 行，超出时自动分到下一个工作表。

从 0.6.x 升级时，原「操作记录」的数据表在启动后删除，其中的记录不迁移。

## 任务依赖

任务可配置上游任务：上游执行成功后，下游自动执行，无需为下游配置定时表达式。

- 在「任务」的修改抽屉中设置「上游任务」和「触发条件」（全部上游成功后触发，或任一上游成功即触发）。上游任务须在同一应用内，最多 20 个，不允许形成循环依赖。
- 上游执行成功后，下游以「依赖触发」方式执行一次。上游失败、失联或被终止时，下游记为「已跳过」，原因为「上游未成功: 上游任务名」。
- 下游已停用或代码中已删除时不触发。
- 手动执行默认只触发该任务；勾选「触发下游任务」后，成功时同样触发下游。
- 「依赖关系」页面按应用显示依赖图；上游失败的连线标为红色。
- 删除任务时，其依赖关系一并删除。

任务依赖目前在控制台中配置，SDK 暂不支持声明依赖。

## 定时发送报表

设置后，中心按设定的频率将执行报表发送到指定邮箱。在控制台「报表」页面点击「定时发送」进行配置，需要「定时发送」权限。

| 发送频率 | 发送时刻 | 报表的统计范围 |
| --- | --- | --- |
| 每天 | 每天 HH:mm | 前一天 00:00 至当天 00:00 |
| 工作日 | 周一至周五的 HH:mm | 前一天 00:00 至当天 00:00 |
| 每周 | 每周指定星期的 HH:mm | 上周一 00:00 至本周一 00:00 |
| 每月 | 每月指定日期的 HH:mm（当月无该日期时为月末） | 上月 1 日 00:00 至本月 1 日 00:00 |
| 每隔 N 小时 | 自 00:00 起每 N 小时（N 为 1–72） | 发送时刻前 N 小时至发送时刻 |

- 统计范围按「统计时区」计算，默认 `Asia/Shanghai`。「应用范围」不选择时统计全部应用。
- 邮件正文为统计汇总和最近失败的执行；附件为 Excel（汇总、趋势、按任务三张工作表），与「导出数据」的内容一致。
- 邮件通过「告警设置」中的邮件渠道发送，须先在其中启用并填写发信邮箱。发送失败的原因显示在「定时发送」窗口中。
- 「立即发送」按已保存的设置发送一次，不受「启用定时发送」开关影响。
- 发送失败不重试，等待下一个发送时刻。部署多个中心实例时，仅主实例执行发送。

## 本地测试

`deploy/local-test/` 提供使用当前源码构建并在本机运行的一套文件：compose、配置、说明文档。
修改代码后重新构建，控制台即显示最新版本。控制台地址为 <http://127.0.0.1:18090>。
步骤见 [deploy/local-test/README.md](deploy/local-test/README.md)。

仅在开发时修改控制台页面：执行 `cd web && npm install && npm run dev`，控制台从 <http://localhost:5173> 打开，接口请求转发到本机 8080 端口的中心。
调度中心不在 8080 端口时，通过环境变量 `JOB_CENTER_URL` 指定。

## 反向代理

中心仅使用一个端口，控制台和接口共用，直接转发即可：

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 300s;
}
```

`proxy_read_timeout` 须设置较大的值：导出日志等请求耗时较长。中心不读取 `X-Forwarded-For` 等请求头，登录记录中的来源地址为反向代理的地址。

执行器（业务程序）也须能访问中心，使用同一端口上的 `/run`、`/status` 等接口。业务程序经公网访问时，将中心部署在内网，并使其通过内网地址访问。

## 目录结构

```text
job-center/
├── main.go                 启动入口
├── internal/
│   ├── alert/              告警：通知条件、通知渠道
│   ├── api/                HTTP 接口（控制台的管理接口、执行器接口）
│   ├── apperr/             接口返回给调用方的错误
│   ├── apps/               应用设置（随心跳上报）
│   ├── audit/              操作日志
│   ├── auth/               用户、权限、访问令牌
│   ├── config/             配置
│   ├── console/            控制台页面嵌入
│   ├── executor/           中心调用执行器的客户端
│   ├── jobs/               任务：注册、心跳、路由
│   ├── logging/            日志
│   ├── metrics/            供 Prometheus 抓取的指标
│   ├── model/              数据库表
│   ├── respond/            接口响应格式
│   ├── runs/               执行：下发、结果、日志、统计
│   ├── schedule/           定时表达式
│   ├── scheduler/          调度循环（仅主实例运行）
│   └── store/              数据库连接和建表
├── web/                    控制台页面（React + Ant Design）
├── sdk/go/                 Go SDK
├── sdk/java/               Java Starter
├── deploy/local-test/      本地测试的 compose 和配置
├── docs/protocol.md        执行器接入协议、管理接口
├── docs/grafana-dashboard.json   Grafana 面板
├── Dockerfile
├── docker-compose.yml      部署用
└── config.example.yaml     配置文件示例
```

## 参与开发

```sh
git clone https://github.com/Lookfukc/job-center.git
cd job-center
make            # 构建页面（web/）和中心的可执行文件（bin/job-center）
```

| 命令 | 说明 |
| --- | --- |
| `make test` | 中心的全部测试 |
| `make sdk-test` | Go SDK 的全部测试 |
| `make java-test` | Java Starter 的全部测试 |
| `make sdk-e2e`、`make java-e2e` | 端到端测试：实际启动中心，由两个 SDK 的示例程序连接并执行一轮 |
| `make dev` | 启动开发用中心（数据位于 `./data`）。启动前须先设置执行器令牌，见下文 |
| `make docker` | 构建镜像 |

开发中心时无需每次构建页面：先启动一个中心（Windows 上使用 `$env:JOB_CENTER_EXECUTOR_TOKEN`）：

```sh
JOB_CENTER_EXECUTOR_TOKEN=至少16位的令牌 make dev
cd web && npm install && npm run dev
```

控制台从 <http://localhost:5173> 打开，接口请求转发到本机 8080 端口的中心。

提交前运行三个部分的全部测试。Go 代码使用 `gofmt` 格式化，前端使用 `npm run lint`。

## 发布新版本

| 发布内容 | 发布方式 |
| --- | --- |
| 调度中心（镜像与可执行文件） | 将 `main.go` 中的版本号和 `docker-compose.yml` 中的镜像版本更新为新版本，创建 `vX.Y.Z` 标签并推送，GitHub Actions 自动构建并附加到 Release |
| Go SDK | 创建 `sdk/go/vX.Y.Z` 标签并推送，之后即可 `go get github.com/Lookfukc/job-center/sdk/go@vX.Y.Z` |
| Java Starter | 修改 `sdk/java/pom.xml` 中的版本号和 `scm` 地址，创建 `sdk/java/vX.Y.Z` 标签并推送，再执行 `make java-release` 发布到 Maven Central |

## 许可证

[Apache-2.0](LICENSE)
