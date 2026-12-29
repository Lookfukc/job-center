# job-center

[![CI](https://github.com/Lookfukc/job-center/actions/workflows/ci.yml/badge.svg)](https://github.com/Lookfukc/job-center/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Lookfukc/job-center)](https://github.com/Lookfukc/job-center/releases)
[![Go SDK](https://img.shields.io/github/v/release/Lookfukc/job-center/sdk/go?label=go%20sdk)](https://github.com/Lookfukc/job-center/tree/sdk/go)
[![Java Starter](https://img.shields.io/maven-central/v/io.github.lookfukc/job-center-spring-boot-starter)](https://central.sonatype.com/artifact/io.github.lookfukc/job-center-spring-boot-starter)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

轻量的定时任务调度中心，Go 写的，自带控制台。任务在业务程序的代码里声明（像 Spring 的 `@Scheduled`），
什么时候跑、超时多久、失败重试几次都写在一处，启动后自动登记到调度中心；在页面上能看到每个任务的执行记录和日志，也能临时改设置、手动执行、终止执行。

- **代码即配置**：任务和设置一起声明在代码里，不用在页面上一个个建。想调 cron、加超时，在页面上改完立即生效，不用发版。
- **两种语言的接入方式**：Spring Boot 用 starter，`@JobCenterJob` 标在方法上；Go 用 SDK，一个结构体登记一个函数。两边功能对等。
- **实例多、任务多也够用**：应用有多个实例时，任务可以轮流发、优先发给上次成功的那个，也可以一次让每个实例各跑一片（分片广播）。上一次还没跑完又到点了，可以排队、丢弃、覆盖，或者只留最后一次（合并）。中心自己也能跑多份。
- **一个可执行文件**：控制台、管理接口、执行器接口在同一个端口。部署时必须给的只有执行器接入令牌，其余都有默认值。数据可以放 SQLite、MySQL 或 PostgreSQL，换一种只要改一行。
- **中心不依赖任何中间件**：没有 MQ、没有 etcd，数据库之外什么都不用装。

```
        ┌────────────┐  心跳（任务清单、应用设置）  ┌──────────────────┐
        │            │ ─────────────────────────▶│                  │
        │  业务程序   │                           │    调度中心       │◀── 浏览器打开控制台
        │ + 执行器    │ ◀─────────────────────────│  （调度 + 存储）   │
        │            │  到点了：下发执行、问下落    │                  │
        └────────────┘  ─────────────────────────▶│                  │
                                       日志、结果   └──────────────────┘
```

- [工作方式](#工作方式)
- [部署](#部署)
- [配置](#配置)
- [接入业务程序](#接入业务程序)
- [时区](#时区)
- [控制台](#控制台)
- [本地测试](#本地测试)
- [反向代理](#反向代理)
- [目录结构](#目录结构)
- [参与开发](#参与开发)
- [发布新版本](#发布新版本)

## 工作方式

1. 业务程序启动后向调度中心报心跳，带上自己声明的任务清单和这个应用的设置（时区这些）。默认 30 秒一次。
2. 中心把任务清单记下来。代码里声明了、中心里还没有的任务，可以自动建档，也可以在页面上点一下「创建」。
3. 到了 cron 指定的时间，中心把执行下发给这个应用的一个在线实例，业务程序里的执行器调用你写的函数。
4. 执行过程中的日志分批报给中心。结束后中心记下结果；失败了按任务的重试设置再来。
5. 执行器进程挂了、网络断了，中心发现后把这次执行标成「失联」，不会留下永远「执行中」的记录。

设置在两个地方都能写：代码里是默认值，页面上改过的项优先，随时能在页面上撤掉回到代码里的值。

中心可以同时跑多份（共用一个数据库），调度只由其中一份来做，它挂了别的在 30 秒内自动接上。这时数据库要用 MySQL 或 PostgreSQL，SQLite 只能给一份中心用。各台机器的时钟要保持同步（走 NTP）：谁当主实例、同一次到点登记几遍，都是按各台机器自己的时钟和数据库一起判的。

## 部署

镜像发布在 GitHub 的容器仓库：`ghcr.io/lookfukc/job-center`。用自己的 `docker run` 或者 compose 文件把它启动起来，把配置项给上就行。

### 运行它需要的三样东西

| 要给的 | 怎么给 |
| --- | --- |
| 端口 | 把容器的 `8080` 映射出来。控制台页面、管理接口、执行器接入接口都在这一个端口上，业务程序也要能访问到它 |
| 数据目录 | 挂一个卷到 `/data`。任务档案、执行记录、日志、管理员账号都在里面，换版本、重建容器不会丢。换成 MySQL、PostgreSQL 之后这些都在那个库里，这个卷里就没什么东西了 |
| 配置项 | 用环境变量给（`docker run` 的 `-e`，或者 compose 的 `environment`）。**执行器接入令牌是必填的**，其余不写就用默认值 |

机器上装好 Docker 就行。

### 配置项

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `JOB_CENTER_EXECUTOR_TOKEN` | **没有，必填** | 执行器接入令牌，至少 16 位的随机字符。业务程序连中心时要带同一个值。生成一个：`openssl rand -hex 16` |
| `JOB_CENTER_DATABASE` | `sqlite:///data/job-center.db` | 数据库地址。不写就是 SQLite，文件在上面挂的数据目录里，不用另外装数据库。用 MySQL、PostgreSQL 时的写法见[数据库](#数据库) |
| `JOB_CENTER_ADMIN_USER` | `admin` | 管理员用户名。数据库里还没有管理员时（第一次启动），用它创建第一个 |
| `JOB_CENTER_ADMIN_PASSWORD` | `admin` | 管理员密码。不能为空、不能带空白字符 |
| `JOB_CENTER_ADDRESS` | `:8080` | 容器里的监听地址，固定 8080。想换个端口访问，改端口映射就行，不用动它 |
| `JOB_CENTER_PUBLIC_URL` | 空 | 中心对外的访问地址，比如 `http://192.168.1.10:1080`。设了之后启动日志里「控制台」那一行打印的就是它。容器里的中心不知道宿主机的地址和映射过去的端口，不设就只打印地址怎么拼 |

全部配置项和它们的意思见[配置](#配置)。

### 用 docker run

```sh
docker pull ghcr.io/lookfukc/job-center:0.4.0

docker run -d \
  --name job-center \
  --restart unless-stopped \
  -p 8080:8080 \
  -e JOB_CENTER_EXECUTOR_TOKEN='<至少 16 位的令牌>' \
  -v job-center-data:/data \
  ghcr.io/lookfukc/job-center:0.4.0
```

`-e` 那一行是必须给的。数据库不用给：默认是 SQLite，文件在数据卷里，不用另外装数据库。想用 MySQL 或 PostgreSQL，多加一行 `-e JOB_CENTER_DATABASE`，值写成对应的地址（要先建库，地址里的主机怎么写见[数据库](#数据库)）。下面两种各写一行，按用的那个写：

```sh
  -e JOB_CENTER_DATABASE='mysql://job_center:密码@host.docker.internal:3306/job_center?charset=utf8mb4' \
  -e JOB_CENTER_DATABASE='postgres://job_center:密码@host.docker.internal:5432/job_center?sslmode=disable' \
```

其余配置项都是可选的，要多给一项就多加一行 `-e`。

### 写进自己的 compose 文件

把下面这一段加到你自己的 `docker-compose.yml` 里，和别的服务放在一起：

```yaml
services:
  job-center:
    image: ghcr.io/lookfukc/job-center:0.4.0
    container_name: job-center
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      JOB_CENTER_EXECUTOR_TOKEN: "<至少 16 位的令牌>"
      # 数据库地址，可不写。不写就是下面这个地址：SQLite，文件在下面的数据卷里。
      # 用 MySQL、PostgreSQL 时把值换成对应的地址，主机写数据库的服务名或容器名，见「数据库」一节
      JOB_CENTER_DATABASE: "sqlite:///data/job-center.db"
      # 下面两项可选，不写用默认值
      # JOB_CENTER_ADMIN_PASSWORD: "<自己的密码>"
    volumes:
      - job-center-data:/data

volumes:
  job-center-data:
```

文件里已经有 `volumes:` 这一段的话，把 `job-center-data:` 加到它下面就行，不要重复写。

业务程序也在这个 compose 文件里时，它配置里的中心地址可以直接写 `http://job-center:8080`（服务名）。

仓库根目录的 [`docker-compose.yml`](docker-compose.yml) 是一份写好的完整版（多了健康检查和日志大小限制），想直接用或者抄一段都可以。

### 启动之后

1. **确认起来了**：`docker logs job-center`（compose 启动的用 `docker compose logs`）。能看到 `job-center 启动` 和 `开始监听` 两行就是正常的。容器一直在重启，就是配置项有问题，日志的最后一行写着原因，最常见的是令牌没给、令牌不够 16 位。

   日志里「控制台」那一行：容器里的中心只知道自己的 8080 端口，不知道宿主机的地址和映射过去的端口，所以默认打印的是地址怎么拼。想让它直接打印能用的地址，启动时加 `-e JOB_CENTER_PUBLIC_URL='http://机器的地址:端口'`。

2. **登录**：浏览器打开 `http://机器的地址:端口映射前面的端口`。映射是 `8080:8080` 就是 `http://机器的地址:8080`；是 `1080:8080` 就是 `http://机器的地址:1080`。账号 `admin`，密码 `admin`。
3. **接入业务程序**：在业务程序的配置文件里写上中心地址、应用名、令牌，见[接入业务程序](#接入业务程序)。想先看一眼效果，可以在自己电脑上跑[中心自带的示例执行器](#运行中心自带的示例执行器)。

### 改了配置之后

改完 `-e` 的值或者 compose 里的 `environment`，重新启动一次就生效：`docker run` 启动的，先 `docker rm -f job-center`，再用同样的命令跑一遍；compose 启动的，改完执行 `docker compose up -d`，它会按新的配置重建容器。数据在数据卷里，不会丢。

- **换了执行器接入令牌**：所有业务程序的配置也要换成新令牌并重启，否则它们的心跳会被拒绝。
- **换了管理员用户名或密码**：只在库里一个管理员都没有时才生效。已经启动过的，改密码请到页面上。
- **换了数据库地址**：等于换了一个空的库，原来库里的数据不会跟过去。

### 日常维护

```sh
docker logs -f --tail 100 job-center            # 看日志
docker stop job-center && docker start job-center   # 停止、再启动
```

**备份数据**：把数据卷里的内容打成一个包。卷的名字：`docker run` 启动的就是 `job-center-data`；compose 启动的前面带项目名（`<项目名>_job-center-data`，用 `docker volume ls` 能看到）。

```sh
docker run --rm -v job-center-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/job-center-data-$(date +%F).tgz -C /data .
```

**恢复**：先停掉中心，把包解开回数据卷，再启动：

```sh
docker stop job-center
docker run --rm -v job-center-data:/data -v "$PWD":/backup alpine \
  sh -c 'rm -rf /data/* && tar xzf /backup/job-center-data-日期.tgz -C /data'
docker start job-center
```

用 MySQL、PostgreSQL 时按它们自己的方式备份，中心这边没有别的东西要备。

**升级**：换成新版本的镜像再启动。新版本第一次启动时会自己把表结构补齐，不用手工做任何事。

```sh
docker pull ghcr.io/lookfukc/job-center:<新版本号>
docker rm -f job-center
# 用和第一次一样的 docker run 命令再跑一遍，镜像版本换成新的
```

**卸载**：

```sh
docker rm -f job-center                 # 删容器，数据留着
docker volume rm job-center-data        # 连数据一起删，所有记录清空，找不回来
```

### 不用 Docker：直接运行可执行文件

到 [Releases](https://github.com/Lookfukc/job-center/releases) 下载对应平台的压缩包，解开后只有一个可执行文件，里面已经带着控制台页面：

```sh
tar xzf job-center_0.4.0_linux_amd64.tar.gz
JOB_CENTER_EXECUTOR_TOKEN='<至少 16 位的令牌>' ./job-center
```

令牌必须给。数据库不用给：默认是 SQLite，地址里写的是相对路径时，文件按启动目录算，上面这条命令的库文件在启动目录下的 `data/job-center.db`。用 MySQL、PostgreSQL 时再加上 `JOB_CENTER_DATABASE`，写法见[数据库](#数据库)。要长期运行，把启动命令交给 systemd 之类的进程管理器，环境变量写在它的配置里。

<details>
<summary>配置写在文件里，而不是环境变量</summary>

照仓库里的 [`config.example.yaml`](config.example.yaml) 写一份 `config.yaml`，启动时用 `-c` 指定它；用 Docker 时把它挂成容器里的 `/etc/job-center/config.yaml`，中心启动时会自己找到。
配置文件里的项和环境变量一一对应，见[配置](#中心的配置)。两样都给时环境变量优先。

</details>

### 常见问题

<details>
<summary>镜像拉不下来</summary>

`ghcr.io` 访问不了时，在能访问的机器上拉取后搬过来：

```sh
docker pull ghcr.io/lookfukc/job-center:0.4.0
docker save ghcr.io/lookfukc/job-center:0.4.0 | gzip > job-center.tar.gz
# 拷到服务器上之后
docker load < job-center.tar.gz
```

也可以把它推到自己的镜像仓库，启动时用自己的地址。

</details>

<details>
<summary>容器一直在重启</summary>

看日志的最后一行（`docker logs job-center --tail 100`），常见的几种：

| 日志里说 | 怎么办 |
| --- | --- |
| `必须设置 executor_token` 或 `executor_token 至少 16 位` | `JOB_CENTER_EXECUTOR_TOKEN` 没给，或者不够 16 位 |
| `admin_password 不合法` | 密码是空的，或者里面带了空格、换行 |
| `database 取值非法` | 数据库地址的开头要是 `sqlite://`、`mysql://` 或 `postgres://` |
| 连不上数据库 | 地址、账号、密码不对，或者数据库没允许这个机器访问 |

</details>

<details>
<summary>页面能打开，但业务程序一直不出现在「执行器」里</summary>

- 业务程序的配置里，中心地址（`server`）要是业务程序**能访问到**的地址。业务程序也在 Docker 里时，`localhost` 指的是它自己所在的容器。
- 令牌要和 `JOB_CENTER_EXECUTOR_TOKEN` 完全一样。
- 执行器监听的地址（`advertise`）要是**中心能访问到**的地址：业务程序在 Docker 里、中心在宿主机上时，不能写 `127.0.0.1`，要写容器名或宿主机在 Docker 网络里的地址。

看业务程序的启动日志，连不上时它会一直报原因。

</details>

<details>
<summary>任务到了点却没有执行</summary>

- 任务是停用状态，或者代码里已经删掉了这个任务（列表里有「代码里没有」标记）。
- 这个应用没有在线的实例，或者在线的实例没有上报这个任务（看「执行器」页）。
- 时区不对：定时表达式按应用的时区算，没写时区就是 UTC。比如写了 `0 0 2 * * *` 又没配时区，跑的是 UTC 的凌晨 2 点，不是北京时间的。在业务程序的配置里写上 `timezone`，见[时区](#时区)。

「执行记录」页里能看到每一次执行的下落：没下发出去的会标成失败或已跳过，并写明原因。

</details>

<details>
<summary>忘记管理员密码</summary>

管理员账号只在库里一个管理员都没有时才按配置创建。把数据卷删掉再启动，中心就会按配置里的账号重建，代价是任务档案和执行记录也一起清空。

只想改密码、不想丢数据：直接更新库里 `admins` 表的密码哈希（bcrypt）。

</details>

## 配置

配置分两处，各管各的：

| 配什么 | 写在哪 |
| --- | --- |
| 中心自己：监听地址、数据库、管理员账号、执行器接入令牌 | 中心的 `docker-compose.yml`（环境变量），或者一份配置文件 |
| 业务程序怎么连中心：中心在哪、我是哪个应用、令牌 | 业务程序自己的配置文件里的 `job-center` 段 |
| 每个应用在中心那边的设置：自动建档、时区、记录保留天数、日志级别 | 同上，和连接配置写在一起，随心跳报给中心 |

业务程序的配置写在它自己的配置文件里：Go 用 YAML、TOML 或 JSON，Spring 用 `application.yml`。写法见[接入业务程序](#接入业务程序)。

### 中心的配置

| 项（环境变量） | 配置文件里 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `JOB_CENTER_EXECUTOR_TOKEN` | `executor_token` | **没有默认值** | 执行器接入令牌，至少 16 位。执行器连中心、中心回调执行器，都要带上它 |
| `JOB_CENTER_DATABASE` | `database` | `sqlite://data/job-center.db` | 数据库地址。不写就是启动目录下的 SQLite 文件，要跑多份中心时换成 MySQL 或 PostgreSQL。写法见[数据库](#数据库) |
| `JOB_CENTER_ADMIN_USER` | `admin_user` | `admin` | 管理员用户名。库里一个管理员都没有时（第一次启动），用它创建第一个 |
| `JOB_CENTER_ADMIN_PASSWORD` | `admin_password` | `admin` | 管理员密码。不能为空、不能带空白字符 |
| `JOB_CENTER_ADDRESS` | `address` | `:8080` | 监听地址。容器里固定 8080，换端口改 Compose 的端口映射就行 |
| `JOB_CENTER_PUBLIC_URL` | `public_url` | 空 | 中心对外的访问地址，只在启动日志里打印。端口映射不是 8080、或者前面有反向代理时写上 |

**执行器接入令牌是必填的**，其余五项不写就用默认值。配置写在环境变量或者配置文件里都行，两样都给时环境变量优先。

中心自己的日志固定是 info 级别的文本，用 `docker compose logs` 看。访问令牌 2 小时过期，页面会自动续，不用管。

### 应用的设置

每一项都是可选的，写在**业务程序的执行器配置**里，和「中心在哪」写在一起：

| 项 | Go 里的键 | Spring 里的属性 | 默认 | 说明 |
| --- | --- | --- | --- | --- |
| 自动建档 | `auto-create` | `job-center.auto-create` | `false` | 执行器上报了、中心里还没有的任务，自动建档。没开就在控制台的「执行器」页点「创建」 |
| 时区 | `timezone` | `job-center.timezone` | `UTC` | 这个应用的定时表达式按哪个时区算，比如 `Asia/Shanghai`。见[时区](#时区) |
| 记录保留天数 | `retention-days` | `job-center.retention-days` | `30` | 中心给这个应用的执行记录和日志留多少天，过了就清。`-1` 一直留着 |
| 日志级别 | `log-level` | `job-center.log-level` | `info` | 任务执行时的日志报哪些级别到中心：`debug`、`info`、`warn`、`error` 及更严重的 |

这些设置**按应用生效**，同一个应用的各个实例要配成一样，中心以最近一次心跳为准。
控制台「执行器」页的应用清单里，能看到每个应用现在生效的是哪几个值。

### 数据库

`database`（`JOB_CENTER_DATABASE`）不写就是 SQLite：库文件在启动目录下的 `data/job-center.db`（容器里就是数据卷里的 `/data/job-center.db`），什么都不用准备。只跑一份中心时这样就够用，任务照样可以分给多台机器上的执行器去跑。

要跑多份调度中心（一份停了，别的接着调度），这几份中心**必须共用同一个数据库**，这时换成 MySQL 或 PostgreSQL：每份中心各用一个 SQLite 文件的话，它们互相不知道对方，同一个任务会被每一份各触发一遍。用 MySQL 或 PostgreSQL 要做两件事：先把地址写对，再建一个库和账号。

#### 地址怎么写

```text
sqlite:///data/job-center.db                                   SQLite，不用另装数据库，文件在上面挂的数据目录里。也可以写相对路径：sqlite://data/job-center.db
mysql://用户:密码@主机:3306/job_center?charset=utf8mb4          MySQL，库名后面可以带驱动的参数
postgres://用户:密码@主机:5432/job_center?sslmode=disable        PostgreSQL
```

地址分四段：`类型://用户:密码@主机:端口/库名`，后面可以带参数。

- 密码里有 `@`、`:`、`/` 这些字符不用转义，按字面写。
- MySQL 建议带上 `charset=utf8mb4`。`parseTime`、`loc` 不用带，时间在库里存的是整数。
- PostgreSQL 的 `sslmode=disable` 表示不加密连接。数据库要求加密连接时，换成 `sslmode=require`。
- 换数据库地址就是换到一个空的库，原来库里的数据不会跟过去。

#### 主机写什么

中心跑在容器里，主机要是**容器里连得到**的地址。容器里的 `localhost`、`127.0.0.1` 指的是容器自己，连不到装着 Docker 的那台机器上的数据库。

| 数据库在哪 | 主机写什么 |
| --- | --- |
| 装在运行 Docker 的那台机器上，没有放在容器里 | `host.docker.internal` |
| 是一个容器，和中心在同一个 Docker 网络里 | 那个容器的名字。同一个 compose 文件里的服务默认就在同一个网络里，写服务名，比如 `mysql` |
| 是一个容器，但不在中心的网络里 | 先把它接进中心的网络，再按上一行写 |
| 在另一台机器上 | 那台机器的 IP 或域名 |
| 想和中心放在同一个容器里 | 不行，镜像里只有中心这一个程序 |

端口一律写数据库**容器里的**端口（MySQL `3306`，PostgreSQL `5432`），不是映射到机器上的那个。

**装在本机上，没放在容器里**

下面两行是两种数据库各自的写法，按用的那个写一行：

```sh
  -e JOB_CENTER_DATABASE='mysql://job_center:密码@host.docker.internal:3306/job_center?charset=utf8mb4' \
  -e JOB_CENTER_DATABASE='postgres://job_center:密码@host.docker.internal:5432/job_center?sslmode=disable' \
```

Windows、macOS 上的 Docker Desktop 自带 `host.docker.internal` 这个名字。Linux 上没有，`docker run` 时要多加一行（Docker 20.10 及以上）：

```sh
  --add-host=host.docker.internal:host-gateway \
```

数据库那边也要允许从别的地址连进来，因为它看到的来源是 Docker 网段的地址，不是本机：

- MySQL：账号允许的来源写 `%`（下面建账号的语句就是这样）。MySQL 只监听 `127.0.0.1` 时，把配置里的 `bind-address` 改成 `0.0.0.0` 再重启。
- PostgreSQL：`listen_addresses` 设成 `*`，`pg_hba.conf` 里加一行 `host all all 0.0.0.0/0 scram-sha-256`。这表示哪个地址都能连，但要密码；只想让内网连，就把 `0.0.0.0/0` 换成内网网段。旧版本的 PostgreSQL 把 `scram-sha-256` 换成 `md5`。

**是同一个 compose 文件里的一个服务**

同一个 compose 文件里的服务互相用服务名访问。加上数据库那一段，中心的地址里主机写 `mysql`：

```yaml
services:
  job-center:
    image: ghcr.io/lookfukc/job-center:0.4.0
    environment:
      JOB_CENTER_EXECUTOR_TOKEN: "<至少 16 位的令牌>"
      JOB_CENTER_DATABASE: "mysql://job_center:密码@mysql:3306/job_center?charset=utf8mb4"
    # 端口、数据卷照上面「写进自己的 compose 文件」那一段写

  mysql:
    image: mysql:8.0
    # 让 MySQL 自己建的那个库是 utf8mb4 的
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

MySQL 的官方镜像会按这几个环境变量把库和账号建好，这一种情况不用再执行 SQL。用 PostgreSQL 的话，把 `mysql` 这一段换成下面这样，中心的地址相应写成 `postgres://job_center:密码@postgres:5432/job_center?sslmode=disable`：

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

**是一个已经存在的容器，但不在中心的网络里**

先看数据库容器在哪个网络，启动中心时把中心放进同一个网络。中心已经在跑的话，带着新的数据库地址重建一次：

```sh
docker inspect <数据库容器> --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}}{{"\n"}}{{end}}'

docker run ... --network <上面查到的网络> \
  -e JOB_CENTER_DATABASE='mysql://用户:密码@<数据库容器名>:3306/job_center?charset=utf8mb4' \
  ...
```

#### 先建库和账号

表不用建：中心启动时自己建表，升级版本时自己改表结构，一共八张（`admins`、`sessions`、`instances`、`app_settings`、`jobs`、`job_runs`、`run_logs`、`locks`）。要做的只是建一个空库，再给一个能建表的账号。上面 compose 那一种，数据库镜像已经代劳了；别的情况在数据库里执行下面的 SQL。

MySQL：

```sql
CREATE DATABASE job_center CHARACTER SET utf8mb4;
CREATE USER 'job_center'@'%' IDENTIFIED BY '你的密码';
GRANT ALL PRIVILEGES ON job_center.* TO 'job_center'@'%';
```

- `CHARACTER SET utf8mb4` 不能省。任务名称、日志里有中文和表情，别的字符集存不下。MySQL 5.7 的默认字符集是 latin1，不写它，建出来的库就是 latin1 的。
- `'%'` 表示哪个地址都能用它连。中心在容器里，它连过去用的是容器的地址，写成 `localhost` 就连不上。
- 最后一句给的权限正好是中心要用的全部：建表、改表、删表、读写。

PostgreSQL：

```sql
CREATE USER job_center WITH PASSWORD '你的密码';
CREATE DATABASE job_center OWNER job_center;
```

账号是这个库的 owner，建表、改表、读写的权限就都有了。库的编码要是 `UTF8`，PostgreSQL 的官方镜像和常见的安装包默认都是。

#### 支持的版本

| 数据库 | 版本 |
| --- | --- |
| MySQL | 5.7 及以上 |
| PostgreSQL | 13 及以上 |

MySQL 5.6 及以下不能用：有一张表的唯一索引在 utf8mb4 下超过了它们的长度上限，建表会失败。

## 接入业务程序

业务程序里写三样东西：中心在哪、我是哪个应用、令牌是什么，写在业务程序自己的配置文件里。

### Spring Boot

依赖（JDK 11 及以上，Spring Boot 2.1 到 4.2）：

```xml
<dependency>
    <groupId>io.github.lookfukc</groupId>
    <artifactId>job-center-spring-boot-starter</artifactId>
    <version>0.4.0</version>
</dependency>
```

`application.yml` 里加上一段：

```yaml
job-center:
  server: http://job-center:8080       # 中心的地址
  app: orders                          # 这个程序叫什么，同一个程序的各个实例要一样
  token: 一串至少 16 位的字符           # 和中心的 JOB_CENTER_EXECUTOR_TOKEN 是同一个值
  timezone: Asia/Shanghai              # 可选：定时表达式按北京时间算
  auto-create: true                    # 可选：代码里的任务自动建档，不用去页面上点「创建」
```

方法上标一个注解就是任务：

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

页面上能看到每次执行的日志、结果和失败原因，可以手动执行、终止、临时改参数和 cron。
完整说明见 [sdk/java/README.md](sdk/java/README.md)。

### Go

依赖（Go 1.21 及以上，只依赖标准库）：

```sh
go get github.com/Lookfukc/job-center/sdk/go@latest
```

程序自己的配置文件里加一段。YAML：

```yaml
job-center:
  server: http://job-center:8080
  app: orders
  token: 和中心一样的执行器接入令牌
  timezone: Asia/Shanghai          # 可选：定时表达式按北京时间算
  auto-create: true                # 可选：代码里的任务自动建档
```

TOML：

```toml
[job-center]
server = "http://job-center:8080"
app = "orders"
token = "和中心一样的执行器接入令牌"
timezone = "Asia/Shanghai"
auto-create = true
```

JSON 也行。用程序自己的配置库读文件，把解析出来的那一段交给 SDK，再登记任务：

```go
type File struct {
    JobCenter map[string]any `yaml:"job-center"` // TOML 的话把标签写成 `toml:"job-center"`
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
        log.Fatal(err) // 配置缺了或者写错了，在这里报出来
    }
    log.Fatal(jobcenter.Run())
}

// 登记任务：设置写在代码里。可以集中放一个文件，也可以放到各自的业务包里。
func init() {
    jobcenter.MustRegister(jobcenter.Job{
        Name:    "cleanup",
        Title:   "清理临时文件",
        Cron:    "0 3 * * *",
        Param:   "/tmp/app",
        Timeout: 10 * time.Minute,
        Run: func(ctx context.Context) (string, error) {
            jobcenter.Logger(ctx).Info("开始清理", "目录", jobcenter.Param(ctx)) // 日志在页面上看得到
            n, err := clean(ctx, jobcenter.Param(ctx))
            if err != nil {
                return "", err // 返回 error 就是这次执行失败
            }
            return fmt.Sprintf("删了 %d 个文件", n), nil // 返回的这句话是执行结果
        },
    })
}
```

`server` 写业务程序能访问到的中心地址：`http://中心的机器:8080`；在同一个 Docker 网络里可以写服务名 `http://job-center:8080`。

SDK 里任务的执行超时、并发策略、重试次数、路由到哪个实例，都能在代码里设，也能在页面上改。完整说明见 [sdk/go/README.md](sdk/go/README.md)。

### 任务设置在哪里生效

- **代码里**：每个任务的 cron、超时、重试、路由、阻塞策略，以及上面这个应用级的 `timezone`。这是默认值。
- **页面上**：改过的项优先，随时能在页面上撤掉回到代码里的值。代码里删掉的任务，在列表里会标成「代码里没有」，停止定时执行。

### 运行中心自带的示例执行器

仓库的 `sdk/go/example` 是一个能直接跑的示例程序，登记了两个任务。它用环境变量给配置：

```sh
JOB_CENTER_SERVER=http://127.0.0.1:8080 \
JOB_CENTER_APP=demo \
JOB_CENTER_EXECUTOR_TOKEN=和中心一样的执行器接入令牌 \
go run ./sdk/go/example
```

跑起来之后控制台的「执行器」页会出现 `demo` 这个应用，任务页里可以手动执行它的任务。

## 时区

定时表达式按**应用自己的时区**计算。这个时区写在业务程序的执行器配置里（`timezone`），随心跳报给中心；没写就是 UTC。
同一个中心下的不同应用可以各用各的时区。中心的容器用什么时区、`TZ` 变量设成什么，都不影响任务什么时候跑。

要给单个任务指定时区，在表达式前面加上 `CRON_TZ=时区名 `（注意后面有个空格）：

| 表达式 | 含义 |
| --- | --- |
| `0 0 2 * * *` | 应用时区的每天凌晨 2 点。没配时区就是 UTC 的 2 点 |
| `CRON_TZ=Asia/Shanghai 0 0 2 * * *` | 北京时间每天凌晨 2 点，不管应用配的是什么时区 |
| `0 0 9 * * MON-FRI` | 应用时区的工作日早上 9 点 |

页面上的时间（执行记录的触发时刻、日志的时间这些）按浏览器自己的时区显示。下载的日志文件和导出的包里，时间按这个应用的时区写。

## 控制台

浏览器打开中心的地址，用管理员账号登录（默认 `admin` / `admin`）。

| 页面 | 能做什么 |
| --- | --- |
| 概览 | 最近 24 小时的执行分布、需要留意的任务（最近还在失败的、代码里已经没有的）、最近的执行、接下来要跑的 |
| 任务 | 按应用筛选、搜索。改设置（抽屉里改，只提交动过的项，每一项都能单独撤回代码里的值）、启用停用、立即执行、删除。代码里声明了、中心里还没有的，在这里创建 |
| 执行记录 | 按应用、任务、状态、触发方式筛选。按筛选条件导出日志：选一个日期范围，打成 zip 下载（每次执行一个文本文件，外带一份清单） |
| 执行详情 | 实时日志（按级别过滤、复制），下载这一次执行的全部日志，错误和结果，这次执行的详细信息（实例、参数、触发人这些） |
| 执行器 | 应用清单（带每个应用的时区、自动建档、记录保留天数）、实例、上报的任务。没建档的任务可以直接创建；离线的实例可以移除，也可以一键清理 |

## 本地测试

`deploy/local-test/` 里是一套用当前源码构建、在本机运行的文件：compose、配置、说明文档。
改了代码之后重新构建，页面上就是新的。控制台开在 <http://127.0.0.1:18090>。
步骤见 [deploy/local-test/README.md](deploy/local-test/README.md)。

只在开发时改页面：`cd web && npm install && npm run dev`，页面从 <http://localhost:5173> 打开，接口请求转给本机 8080 上的中心。
调度中心不在 8080 上时，用环境变量 `JOB_CENTER_URL` 指过去。

## 反向代理

中心只有一个端口，页面和接口都在上面，直接转发即可：

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 300s;
}
```

`proxy_read_timeout` 给大一点：导出日志这种请求要等一会儿。中心不读取 `X-Forwarded-For` 这类请求头，登录记录里的来源地址会是反向代理的地址。

执行器（业务程序）也要能访问到中心，它们用的是同一个端口上的 `/run`、`/status` 这些接口。业务程序走公网时，把中心放在内网、让它们走内网地址。

## 目录结构

```text
job-center/
├── main.go                 启动入口
├── internal/
│   ├── api/                HTTP 接口（控制台用的管理接口、执行器用的接入接口）
│   ├── apps/               应用的设置（随心跳报上来的）
│   ├── auth/               管理员账号和登录令牌
│   ├── config/             配置
│   ├── console/            控制台页面的嵌入
│   ├── executor/           中心调执行器的客户端
│   ├── jobs/               任务：登记、心跳、路由
│   ├── model/              数据库表
│   ├── runs/               执行：下发、结果、日志
│   ├── schedule/           定时表达式
│   ├── scheduler/          调度循环（只有主实例在跑）
│   └── store/              数据库连接和建表
├── web/                    控制台页面（React + Ant Design）
├── sdk/go/                 Go SDK
├── sdk/java/               Java Starter
├── deploy/local-test/      本地测试用的 compose 和配置
├── docs/protocol.md        执行器接入协议
├── Dockerfile
├── docker-compose.yml      部署用的
└── config.example.yaml     配置文件的样例
```

## 参与开发

```sh
git clone https://github.com/Lookfukc/job-center.git
cd job-center
make            # 构建页面（web/）和中心的可执行文件（bin/job-center）
```

| 命令 | 做什么 |
| --- | --- |
| `make test` | 中心的全部测试 |
| `make sdk-test` | Go SDK 的全部测试 |
| `make java-test` | Java Starter 的全部测试 |
| `make sdk-e2e`、`make java-e2e` | 端到端测试：真的把中心跑起来，让两个 SDK 的示例程序连上去跑一轮 |
| `make dev` | 起开发用的中心（数据在 `./data`）。启动前要先给一个执行器接入令牌，见下面 |
| `make docker` | 构建镜像 |

开发中心时不用每次都构建页面：先起一个中心（Windows 上写 `$env:JOB_CENTER_EXECUTOR_TOKEN`）：

```sh
JOB_CENTER_EXECUTOR_TOKEN=至少16位的令牌 make dev
cd web && npm install && npm run dev
```

页面从 <http://localhost:5173> 打开，接口请求转给本机 8080 上的中心。

提交前把三个部分的测试都跑一遍。Go 代码用 `gofmt` 格式化，前端用 `npm run lint`。

## 发布新版本

| 发什么 | 做法 |
| --- | --- |
| 调度中心（镜像与可执行文件） | 把 `main.go` 里的版本号和 `docker-compose.yml` 里的镜像版本改成新的，打 `vX.Y.Z` 标签并推送，GitHub Actions 自动构建并挂到 Release 上 |
| Go SDK | 打 `sdk/go/vX.Y.Z` 标签并推送，之后就能 `go get github.com/Lookfukc/job-center/sdk/go@vX.Y.Z` |
| Java Starter | 改 `sdk/java/pom.xml` 里的版本号和 `scm` 地址，打 `sdk/java/vX.Y.Z` 标签并推送，再执行 `make java-release` 发布到 Maven Central |

## 许可证

[Apache-2.0](LICENSE)
