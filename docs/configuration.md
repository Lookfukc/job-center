# 配置说明

本文说明调度中心自身的配置项，以及数据库、时区、反向代理、升级与备份的方法。
业务程序中的执行器配置（应用名、中心地址、令牌等）见两个 SDK 的说明：[Go](../sdk/go/README.md)、[Java](../sdk/java/README.md)。

## 中心的配置项

| 配置项 | 环境变量 | 配置文件键 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| 执行器令牌 | `JOB_CENTER_EXECUTOR_TOKEN` | `executor_token` | 无，必填 | 至少 16 位随机字符，可用 `openssl rand -hex 16` 生成；业务程序须填写相同的值 |
| 数据库地址 | `JOB_CENTER_DATABASE` | `database` | `sqlite://data/job-center.db` | 相对路径相对于启动目录，容器中位于数据卷内；多实例部署时须使用 MySQL 或 PostgreSQL，见[数据库](#数据库) |
| 管理员用户名 | `JOB_CENTER_ADMIN_USER` | `admin_user` | `admin` | 仅在首次启动创建管理员时使用 |
| 管理员密码 | `JOB_CENTER_ADMIN_PASSWORD` | `admin_password` | `admin` | 不可为空，不可包含空白字符；之后在控制台的用户管理中修改 |
| 监听地址 | `JOB_CENTER_ADDRESS` | `address` | `:8080` | 格式为 `:8080` 或 `127.0.0.1:8080`；容器内固定为 8080，更换端口时修改端口映射即可 |

配置可以写在环境变量或配置文件中，两者都有时环境变量优先。

- 配置文件参照 [`config.example.yaml`](../config.example.yaml) 编写，启动时用 `-c` 指定。
- 不带 `-c` 时，依次查找启动目录下的 `config.yaml` 和 `/etc/job-center/config.yaml`；使用 Docker 时挂载后一个路径。
- 其它以 `JOB_CENTER_` 开头的变量中心不读取。

## 应用的设置

以下设置写在业务程序的执行器配置中，随心跳上报到中心，按应用生效。

- 同一应用的各实例须配置为相同的值，中心以最近一次心跳为准。
- 当前生效的值可以在控制台「执行器」页查看。

| 设置 | Go 配置键 | Spring 属性 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| 自动注册 | `auto-create` | `job-center.auto-create` | `false` | 执行器已上报、中心尚未注册的任务自动注册；未开启时须在控制台「执行器」页点击「创建」 |
| 时区 | `timezone` | `job-center.timezone` | `UTC` | 该应用的定时表达式所用的时区，如 `Asia/Shanghai`，见[时区](#时区) |
| 记录保留天数 | `retention-days` | `job-center.retention-days` | `30` | 中心保留该应用执行记录和日志的天数，超过后清理；`-1` 表示永久保留 |
| 日志级别 | `log-level` | `job-center.log-level` | `info` | 任务日志发送到中心的最低级别：`debug`、`info`、`warn`、`error`；仅在业务程序中生效，不随心跳上报 |

## 数据库

未设置数据库地址时使用 SQLite，无需额外准备，但仅支持单个中心实例。
多实例部署时，各实例须共用一个 MySQL 或 PostgreSQL。

### 地址格式

```text
sqlite:///data/job-center.db
mysql://用户:密码@主机:3306/job_center?charset=utf8mb4
postgres://用户:密码@主机:5432/job_center?sslmode=disable
```

- 格式为 `类型://用户:密码@主机:端口/库名`，后面可以带参数；密码中的 `@`、`:`、`/` 无需转义。
- MySQL 建议带上 `charset=utf8mb4`，`parseTime`、`loc` 无需设置。
- PostgreSQL 的 `sslmode=disable` 表示不加密，需要加密时使用 `sslmode=require`。
- 更换数据库地址后使用的是新的空库，原数据库中的数据不会迁移。

### 主机地址的填写

中心运行在容器中时，主机须填写容器内可以连接的地址；端口一律填写数据库在容器内的端口，不是映射到宿主机的端口。

| 数据库的位置 | 主机地址 |
| --- | --- |
| 安装在宿主机上，不在容器中 | `host.docker.internal`；Windows、macOS 的 Docker Desktop 自带，Linux 须在 `docker run` 时添加 `--add-host=host.docker.internal:host-gateway`（Docker 20.10 及以上） |
| 与中心在同一个 compose 文件中 | 服务名，如 `mysql`，写法见下文 |
| 在其它容器网络中 | 启动中心时添加 `--network <网络名>`，主机填写数据库容器名（网络名用 `docker inspect <数据库容器>` 查看）；中心已在运行时须重建一次 |
| 在另一台机器上 | 该机器的 IP 或域名；数据库和用户须自行创建，见[创建数据库和用户](#创建数据库和用户) |
| 与中心在同一个容器中 | 不支持，镜像中只有中心程序 |

**数据库安装在本机**时，地址填写 `mysql://job_center:密码@host.docker.internal:3306/job_center?charset=utf8mb4`；
此时数据库看到的来源是 Docker 网段而不是本机，须修改两处：

| 数据库 | 须修改的位置 |
| --- | --- |
| MySQL | 用户允许的来源填写 `%`；MySQL 仅监听 `127.0.0.1` 时，将 `bind-address` 修改为 `0.0.0.0` 后重启 |
| PostgreSQL | `listen_addresses` 设置为 `*`；`pg_hba.conf` 中添加一行 `host all all 0.0.0.0/0 scram-sha-256`（旧版本使用 `md5`）；仅允许内网时，将 `0.0.0.0/0` 替换为内网网段 |

**数据库与中心在同一个 compose 文件中**时，地址填写 `mysql://job_center:密码@mysql:3306/job_center?charset=utf8mb4`。
MySQL 官方镜像会按以下环境变量自动创建库和用户，无需再执行 SQL；`command` 的作用是使用 utf8mb4：

```yaml
  mysql:
    image: mysql:8.0
    command: --character-set-server=utf8mb4 --collation-server=utf8mb4_unicode_ci
    environment:
      MYSQL_DATABASE: job_center
      MYSQL_USER: job_center
      MYSQL_PASSWORD: "<密码>"
      MYSQL_ROOT_PASSWORD: "<root 密码>"
    volumes: ["mysql-data:/var/lib/mysql"]
volumes:
  mysql-data:
```

使用 PostgreSQL 时，将 `mysql` 一段替换为 `image: postgres:17`。
环境变量替换为 `POSTGRES_DB`、`POSTGRES_USER`、`POSTGRES_PASSWORD`，取值相同。
数据卷挂载到 `/var/lib/postgres/data`。
中心地址填写 `postgres://job_center:密码@postgres:5432/job_center?sslmode=disable`。

### 创建数据库和用户

- 无需建表，中心启动时自动建表，升级时自动更新表结构，共十三张。
- 只须创建一个空库和一个有建表权限的用户。
- 使用上述 compose 方式时，数据库镜像会自动创建，无需再执行 SQL；其它情况按以下步骤操作。

MySQL 执行以下三条：

```sql
CREATE DATABASE job_center CHARACTER SET utf8mb4;
CREATE USER 'job_center'@'%' IDENTIFIED BY '<密码>';
GRANT ALL PRIVILEGES ON job_center.* TO 'job_center'@'%';
```

- `CHARACTER SET utf8mb4` 不可省略：任务名、日志中包含中文和表情符号，MySQL 5.7 的默认字符集是 latin1，无法保存。
- `'%'` 表示允许任意地址连接，因为中心在容器中时来源是容器地址。
- 最后一条授予了中心需要的全部权限：建表、改表、删表、读写。

PostgreSQL 执行以下两条，用户创建为库的 owner，具有建表权限：

```sql
CREATE USER job_center WITH PASSWORD '<密码>';
CREATE DATABASE job_center OWNER job_center;
```

数据库编码须为 `UTF8`，官方镜像和常见安装包默认即为该值。

### 支持的版本

| 数据库 | 版本 |
| --- | --- |
| MySQL | 5.7 及以上 |
| PostgreSQL | 13 及以上 |

不支持 MySQL 5.6 及以下：有一张表的唯一索引在 utf8mb4 下超过了它的长度上限，建表会失败。

## 时区

- 定时表达式按应用自己的时区计算，在执行器配置中设置（`timezone`），未设置时为 UTC。
- 同一个中心下不同应用可以使用不同的时区，中心容器的时区、`TZ` 变量均不影响触发时间。
- 为单个任务指定时区：在表达式前添加 `CRON_TZ=时区名 `（末尾带一个空格），例如 `CRON_TZ=Asia/Shanghai 0 0 2 * * *` 表示北京时间每天 2:00。
- 控制台中的时间按浏览器的时区显示，下载的日志和导出包中时间按该应用的时区书写。

## 反向代理

中心只使用一个端口，控制台和接口共用，直接转发即可：

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 300s;
}
```

- `proxy_read_timeout` 须设置得大一些，导出日志这类请求耗时较长。
- `/metrics` 不需要登录，不希望公开时在反向代理上屏蔽该地址。
- 执行器（业务程序）也须能访问中心，使用的也是该端口；业务程序通过公网访问时，建议将中心部署在内网，使其通过内网地址访问。

## 升级与备份

### 修改配置

修改 `-e` 的值或 compose 的 `environment` 后，重启即生效，数据在数据卷中不会丢失。

- `docker run` 启动的：先执行 `docker rm -f job-center`，再用相同的命令启动一次。
- compose 启动的：修改后执行 `docker compose up -d`。
- 更换令牌后，所有业务程序也须更换为新令牌并重启，否则心跳会被拒绝。
- 管理员用户名和密码仅在数据库中尚无管理员时生效，之后在控制台中修改。

### 升级

先拉取新镜像，再删除旧容器，然后用与第一次相同的 `docker run` 命令启动，新版本第一次启动时自动补齐表结构。

```sh
docker pull ghcr.io/lookfukc/job-center:<新版本号>
docker rm -f job-center
```

使用 compose 时，修改镜像版本号后执行 `docker compose up -d`。

### 备份与恢复

将数据卷中的内容打包，卷名为 `job-center-data`（compose 启动的带项目名前缀，用 `docker volume ls` 查看）。

备份：

```sh
docker run --rm -v job-center-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/job-center-data-$(date +%F).tgz -C /data .
```

恢复时先停止中心，将备份包解压到数据卷，再启动：

```sh
docker stop job-center
docker run --rm -v job-center-data:/data -v "$PWD":/backup alpine \
  sh -c 'rm -rf /data/* && tar xzf /backup/job-center-data-日期.tgz -C /data'
docker start job-center
```

- 使用 MySQL、PostgreSQL 时按数据库自身的方式备份，中心没有其它需要备份的内容。
- 删除数据卷会清空全部记录，无法恢复。

## 直接运行可执行文件

在 [Releases](https://github.com/Lookfukc/job-center/releases) 下载对应平台的压缩包，解压后只有一个可执行文件，控制台已内嵌其中：

```sh
tar xzf job-center_0.7.1_linux_amd64.tar.gz
JOB_CENTER_EXECUTOR_TOKEN='<至少 16 位的令牌>' ./job-center
```

- 令牌必填；不指定数据库时使用 SQLite，库文件在启动目录下的 `data/job-center.db`。
- 使用 MySQL、PostgreSQL 时设置 `JOB_CENTER_DATABASE`，见[数据库](#数据库)；配置文件的写法见[中心的配置项](#中心的配置项)。
