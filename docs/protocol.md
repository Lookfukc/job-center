# job-center 接口协议

本文档是调度中心与执行器（SDK）、控制台之间的约定。Go SDK 和 Java Starter 均按本文档实现；协议变更时先修改本文档，再修改代码。

角色如下：

| 角色 | 说明 |
| --- | --- |
| 中心 | `job-center` 本身。存储任务记录、计算触发时间、下发执行、接收执行结果和日志。 |
| 执行器 | 内嵌于业务程序的 HTTP 服务，由 SDK 提供。接收中心下发的执行，运行任务，向中心上报结果和日志。 |
| 控制台 / 脚本 | 调用管理接口：登录、查看任务、修改设置、手动执行、终止执行。 |

数据流向是固定的：**执行编号由中心生成，触发先持久化再下发，日志由执行器推送**。执行器不主动发起执行，也不决定下一次执行时间。

## 1. 通用约定

**地址**。执行器地址格式为 `host:port`，不带 `http://`，须保证中心可访问（容器内不可填写 `127.0.0.1`）。中心仅使用 HTTP。

**令牌**分为两种，互不通用：

| 令牌 | 位置 | 校验方 | 用途 |
| --- | --- | --- | --- |
| 执行器令牌 | 请求头 `X-Job-Center-Token` | 中心（执行器接口）、执行器（SDK 的 HTTP 服务） | 中心与执行器之间的每个请求 |
| 访问令牌 | 请求头 `Authorization: Bearer <access_token>` | 中心（管理接口） | 控制台和脚本 |

执行器令牌在中心侧设置（环境变量 `JOB_CENTER_EXECUTOR_TOKEN` 或配置文件中的 `executor_token`），至少 16 位；SDK 和 Starter 配置相同的值。

**响应体**为统一的 JSON：

```json
// 成功：HTTP 200
{ "code": 200, "msg": "ok", "data": ... }
// 失败：HTTP 状态码与 code 相同
{ "code": 400, "msg": "请求内容不合法: ..." }
```

`data` 为 `null` 表示接口不返回内容。5xx 响应带 `Retry-After: 5`；401 带 `WWW-Authenticate: Bearer realm="job-center"`。
5xx 的 `msg` 仅为「服务内部错误」，详细信息记录在中心日志中。

**时间**一律使用 RFC 3339（如 `2026-12-24T08:52:01.276Z`）；不存在的时刻为 `null`。

**请求体上限**：管理接口 1 MB；`/api/v1/executor/` 下的接口 16 MB。超出时按 400 处理。

**名称规则**（应用名、任务名相同）：字母、数字、点、下划线、连字符，1–63 位。应用名区分大小写。

## 2. 执行器 → 中心

三个接口均携带 `X-Job-Center-Token`，均位于 `/api/v1/executor` 下。

### 2.1 心跳 `POST /api/v1/executor/heartbeat`

执行器按固定间隔上报，携带其承载的任务清单和该应用的设置。中心用它完成四项处理：记录该实例在线；
应用在线的执行器上报的清单发生变化时（代码中新增任务、删除任务、修改设置），在此同步任务记录；
按清单决定哪些实例可接收某个任务（未上报该任务的实例中没有对应代码，中心不会向其下发）；
按设置决定该应用是否自动注册、时间表所用的时区、执行记录的保留时长。

```json
{
  "app": "orders",
  "address": "10.0.0.5:9001",
  "name": "orders-1",
  "version": "1.0.0",
  "jobs": [
    { "name": "cleanup", "title": "清理临时文件", "cron": "0 3 * * *", "param": "", "timeoutSec": 600 }
  ],
  "settings": { "autoCreate": true, "timezone": "Asia/Shanghai", "retentionDays": 30 }
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `app` | 是 | 应用名 |
| `address` | 是 | 执行器监听的 `host:port`。同一应用内按其区分实例。 |
| `name` | 否 | 实例名，仅用于显示 |
| `version` | 否 | 业务程序的版本，仅用于显示 |
| `jobs` | 否 | 任务清单，每项为一个任务名及其设置（见第 4 节）。空数组或省略表示该实例没有任务。 |
| `settings` | 否 | 该应用的设置，见下文。省略或空对象均表示每项使用默认值 |

**应用设置**归属于每个应用，写在业务程序的配置中，由执行器随心跳上报：Go SDK 的 `auto-create`、`timezone`、`retention-days`，
Java Starter 的 `job-center.auto-create`、`job-center.timezone`、`job-center.retention-days`。中心以**最后收到的一次心跳**为准记录，
因此同一应用的多个实例须配置相同的值。没有执行器上报过心跳的应用（仅在控制台手动注册了任务）使用默认值。

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `autoCreate` | `false` | 执行器已上报而中心中尚无记录的任务是否自动注册（见第 4 节） |
| `timezone` | 空 | 该应用任务的定时表达式按哪个时区计算。填写时区名，如 `Asia/Shanghai`；为空时为 UTC |
| `retentionDays` | `30` | 该应用的执行记录和日志在中心保留的天数，1–3650；`-1` 表示永久保留 |

取值不合法（时区名无法识别、天数越界）时返回 400，本次心跳整体无效。

响应 `data`：

```json
{ "heartbeatSec": 30, "serverTime": "2026-12-24T08:52:01Z" }
```

`heartbeatSec` 为建议的心跳间隔。**超过 90 秒（三倍）未上报时，中心将该实例视为离线**：不再向其下发执行，
正在其上运行的执行记录为失联（`lost`）。

清单中的任务名须合法且不可重复，设置须合法（定时表达式须可解析），否则返回 400，本次心跳整体无效。

### 2.2 推日志 `POST /api/v1/executor/runs/:runId/logs`

执行器在执行过程中分批推送，也可将最后一批放入结果中一并上报（2.3）。

```json
{ "lines": [ { "at": "2026-12-24T08:52:02Z", "level": "info", "message": "开始同步" } ] }
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `lines[].message` | 是 | 日志内容，单行最多 8 KB，超出部分截断 |
| `lines[].level` | 否 | `debug` / `info` / `warn` / `error`；为空时为 `info` |
| `lines[].at` | 否 | 执行器写入该行的时刻；未提供时由中心补为收到的时间 |

响应 `data`：`{ "accepted": 10, "dropped": false }`。`accepted` 为接收的行数；
一次执行最多保存 20000 行，超出部分不保存，`dropped` 为 `true`。执行结束后推送的日志同样接收（未超上限时）。
执行编号不存在时返回 404。

### 2.3 报结果 `POST /api/v1/executor/runs/:runId/report`

```json
{
  "status": "success",
  "result": "同步了 128 条",
  "error": "",
  "startedAt": "2026-12-24T08:52:02Z",
  "finishedAt": "2026-12-24T08:52:05Z",
  "logs": [ { "message": "完成" } ]
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `status` | 是 | 仅可为 `success` 或 `failed` |
| `result` | 否 | 结果摘要，最多 64 KB，超出部分截断 |
| `error` | 否 | 失败原因，最多 4 KB。`failed` 但未提供时，中心记录「执行失败（执行器未说明原因）」 |
| `startedAt` / `finishedAt` | 否 | 执行器记录的开始、结束时刻；未提供时使用中心已知的时间 |
| `logs` | 否 | 最后一批日志，格式同 2.2 |

响应 `data`：`{ "applied": true, "status": "success" }`。

`applied` 表示中心是否采纳本次上报。**以先到达者为准**：中心已为该次执行记录结果（超时终止、实例失联、人工终止）时，
迟到的上报不被采纳，`status` 为中心记录的状态。仅失联（`lost`）例外——迟到的结果即为最终结果，会被采纳，但不再触发重试。

执行编号不存在时返回 404。

## 3. 中心 → 执行器

这三个接口由 **SDK 在业务程序里实现**。地址是执行器心跳时报的 `address`，路径不带 `/api/v1` 前缀。
每个请求均携带 `X-Job-Center-Token`，执行器须校验：不匹配时返回 401。请求体为 JSON。

| 执行器的应答 | 中心的处理 |
| --- | --- |
| 2xx | 已接收 |
| 404（`/run/:runId/status`） | 执行器无法识别该次执行，通常为重启过 → 该次执行记为 `lost` |
| 4xx（下发时） | 未送达 → 记为 `failed`，按重试设置处理 |
| 5xx、超时（中心等待 10 秒）、连接断开 | 无法确定是否送达 → 记为 `lost`，不重试 |

### 3.1 下发执行 `POST /run`

```json
{
  "runId": "50d37236ba29b4f6efc635a5032bcd22",
  "app": "smoke",
  "jobName": "hello",
  "param": "from-code",
  "timeoutSec": 30,
  "attempt": 0,
  "triggeredAt": "2026-12-24T08:52:00.123456789Z",
  "shardIndex": 0,
  "shardTotal": 3
}
```

| 字段 | 说明 |
| --- | --- |
| `runId` | 执行编号，32 位十六进制。上报结果、推送日志、查询状态均使用该字段。 |
| `app` / `jobName` | 应用名、任务名。执行器按这两个字段定位要执行的方法。 |
| `param` | 任务参数，按原值传给任务；空串表示无参数。 |
| `timeoutSec` | 单次执行的最长秒数；`0` 表示不限制。 |
| `attempt` | `0` 表示首次执行，`1`、`2`… 表示第几次重试。 |
| `triggeredAt` | 中心创建该次执行记录的时刻 |
| `shardIndex` / `shardTotal` | 仅分片广播时携带（见第 4 节）：当前是第几片（从 `0` 起）、本次共分几片。按原值传给任务，由任务决定每一片处理哪部分数据。其他路由策略没有这两个字段 |

执行器的职责：**校验令牌 → 接收该次执行并立即返回 2xx → 在后台运行 → 上报结果**。不要在应答中等待任务完成。
响应体可省略；提供时须为 JSON。同一 `runId` 重复收到时（网络重试不会发生，但须防范）按已接收处理，不要重复执行。

### 3.2 终止执行 `POST /kill`

```json
{ "runId": "1ecea068d5477782c27bf42b79ba706d" }
```

要求执行器终止一次仍在运行的执行：取消其上下文，可中断时中断。已结束或无法识别的执行均返回 2xx，无需返回 404。
终止后执行器无需再上报结果——中心已将该次执行记为 `killed`，上报也不会被采纳。

### 3.3 查状态 `GET /run/:runId/status`

中心在无法确定一次执行的状态时查询：执行超过超时时间仍未上报结果、执行器长时间没有消息。返回执行器**此刻所知**的状态：

```json
{ "status": "running", "result": "", "error": "", "startedAt": "2026-12-24T08:52:02Z", "finishedAt": "" }
```

`status` 为 `running` / `success` / `failed`。已结束的执行按实际结果填写——中心用它补全该次执行的记录
（因此执行器须在内存中保留一段短时间的结果，上报后不可立即清除）。无法识别时返回 404。

## 4. 任务设置

任务由「应用名 + 任务名」唯一确定。设置有两个来源：**代码中的声明**（随心跳上报）和**控制台中的修改**。
实际生效的是代码声明叠加控制台修改；在控制台修改过的项不再跟随代码，直到在控制台撤销（`revert`）。

| 字段 | 类型 | 取值 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 见名称规则 | 任务名，不可修改 |
| `title` | string | 最多 127 字 | 控制台显示的名称；为空时显示任务名 |
| `description` | string | 最多 2000 字 | 说明 |
| `cron` | string | 最多 127 字符 | 定时表达式，见下文。**为空表示不定时，仅支持手动执行。** |
| `param` | string | — | 任务参数，执行时按原值下发 |
| `timeoutSec` | int | 0–86400 | 单次执行的最长秒数；0 表示不限制 |
| `blockStrategy` | string | `serial` / `discard` / `cover` / `merge`，默认 `serial` | 上一次尚未完成、下一次触发时间已到时：排队等待 / 丢弃本次 / 终止上一次并立即执行 / 合并（见下文） |
| `routeStrategy` | string | `first` / `round` / `failover` / `shard`，默认 `first` | 多个实例在线时的下发目标：每次均下发给排在最前的实例 / 轮流 / 优先下发给最近成功过的实例，自该次成功之后失败过或失联的实例排在其后 / 分片广播，每个实例各执行一片（见下文） |
| `retryCount` | int | 0–10，默认 0 | 失败后的重试次数 |
| `retryIntervalSec` | int | 0–3600 | 每次重试前的等待秒数 |

**合并（`merge`）**：排队等待的执行最多保留一条。已有执行在排队时，新的触发不另行记录，而是并入排队中的执行，以最新一次为准：
触发时间、参数、操作人均替换为最新一次触发的值，不产生新的执行记录（`POST /jobs/:id/run` 按原值返回并入后的执行，带 `merged: true`）。
正在运行的执行不受影响，完成后仅补跑一次。重试的触发不参与合并，始终单独记录一条。

**分片广播（`shard`）**：每次触发时，上报了该任务的每个在线实例各执行一片。每一片是一条普通的执行记录（触发方式相同，
各有独立的状态、日志和结果），下发时携带 `shardIndex`、`shardTotal`。片号按在线实例的顺序分配。重试保持原来的片号和片数，
仅重试失败的片，下发给当时仍在线的实例。实例数变化后，下一次触发按新的实例数重新分配。
没有在线实例时记为 `failed`，原因为「应用没有在线的执行器」。阻塞策略按整个任务计算：阻塞策略为排队的任务上一批仍有分片在运行时，新的触发同样排队。

**定时表达式**的格式与 Spring 的 `@Scheduled`、xxl-job 相同：5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周），
也支持 `@every 30s`、`@hourly`、`@daily`。按该应用的时区计算（心跳里的 `settings.timezone`，未填写时为 UTC）；
要为单个任务指定时区，在表达式前加 `CRON_TZ=Asia/Shanghai `。

示例：`*/1 * * * *` 每分钟；`0 3 * * *` 每天 3 点；`*/10 * * * * *` 每 10 秒；`0 0 9 * * 1-5` 工作日 9 点。

**自动注册**：该应用启用自动注册（心跳里的 `settings.autoCreate` 为 `true`，默认关闭）时，清单中有而库中没有的任务自动注册，
按代码声明运行，可在控制台修改设置。未启用时，清单仅用于标识已上报但未注册的任务，须在控制台手动注册之后才会运行。

## 5. 一次执行的流程

```
触发 ──► queued ──► running ──► success
                     │    └────► failed ──► （按设置重试：新的执行，attempt+1）
                     └────► killed          （超时终止、人工终止、cover 策略）
                     └────► lost            （失联；迟到的结果会被采纳）
        ├──► skipped                       （discard 策略；排队中的任务被删除、停用或代码中已删除）
        └──► 并入排队中的那一条             （merge 策略：不新增记录，以最新一次为准）
```

| 状态 | 含义 | 是否可变 |
| --- | --- | --- |
| `queued` | 已创建，尚未下发（在排队，或未到重试时间） | 是 |
| `running` | 已下发给执行器 | 是 |
| `success` / `failed` | 执行器已上报结果 | 否 |
| `killed` | 已终止 | 否 |
| `lost` | 失联：下发后未收到应答、执行器重启、实例离线 | 迟到的结果会被采纳 |
| `skipped` | 该次触发未执行 | 否 |

**触发方式**（`trigger`）：`cron` 定时触发；`manual` 手动执行（在控制台发起，带操作人 `operator`，可携带一次性参数，不修改任务设置）；`retry` 失败重试。
分片广播的一次触发会分成多份执行，它们的 `trigger` 相同，以 `shardIndex` 区分。

以下为中心的行为，执行器无需配合，但编写 SDK 时须知：

- 触发先持久化：先写入 `queued` 记录，再下发给执行器。中心每一拍（1 秒）最多创建 500 条到点触发的执行记录、下发 200 次执行，
  剩余部分在下一拍继续处理；同时执行的数量不设上限。
- 排队中的执行在任务被删除、停用，或者在线的执行器均不再上报该任务时，记为 `skipped`。
- 应用没有在线的执行器，或者在线的实例均未上报该任务（代码中已删除，或者新旧版本并存时旧实例尚未重启）：
  该次执行记为 `failed`，原因中写明具体情形；任务配置了重试时按重试设置再次尝试，届时实例恢复后即可执行。
- 执行超过 `timeoutSec` 仍未上报结果：中心先保留 30 秒宽限，再向执行器查询一次状态，仍在运行则终止，
  记为 `killed`（原因「执行超时，已终止」），并发送 `/kill`。
- 中心随时可能查询状态（`GET /run/:runId/status`）：不限制超时的执行，下发 5 分钟后开始每隔 30 秒查询一次。
- 仅中心的主实例负责调度和看门狗；多个中心实例共用一个数据库时，通过数据库中的锁选举主实例。

## 6. 管理接口

均位于 `/api/v1` 下，除登录和刷新令牌外均须携带 `Authorization: Bearer <access_token>`。
带 `page` 的接口：`page` 从 1 开始、最大 100000；`pageSize` 默认 20、范围 1–200。返回的 `data` 为
`{ "items": [...], "total": 100, "page": 1, "pageSize": 20 }`。

用户分为**管理员**和**普通用户**（见 6.5）。普通用户受所配置的菜单权限和应用权限限制：

- 未勾选的菜单权限返回 403，`msg` 中说明缺少的权限项。
- 查询类接口（`/apps`、`/instances`、`/jobs`、`/runs`、`/stats/runs`、导出日志）仅覆盖其可见的应用。
- 参数中的 `app`，或地址指向的任务、执行，不在其可见的应用范围内时返回 403（`没有权限访问应用 xxx`）。

管理员不受限制。

### 6.1 登录

| 接口 | 请求体 | 说明 |
| --- | --- | --- |
| `POST /auth/login` | `{ "userName", "password" }` | 返回 `access_token`、`refresh_token`、`token_type`（`Bearer`）、`expires_in`（秒）和用户信息（结构见下文）。用户被停用时返回 403 |
| `POST /auth/refresh` | `{ "refresh_token" }` | 获取一对新令牌 |
| `POST /auth/logout` | `{ "refresh_token" }` | 使该刷新令牌失效 |
| `GET /auth/profile` | — | 当前登录的用户 |
| `PUT /auth/password` | `{ "oldPassword", "newPassword" }` | 修改密码；修改后所有已登录的控制台均失效 |

用户信息：`{ "id", "userName", "role", "enabled", "permissions", "apps", "createdAt", "updatedAt" }`。
`role` 为 `admin`（管理员）或 `user`（普通用户）；`permissions` 为已勾选的菜单权限编号，`apps` 为应用权限（可查看的应用），管理员的这两个字段均为空数组（不受限制）。

用户名不区分大小写。用户名和密码仅要求非空且不含空白字符，长度和字符不限（用户名最长 63 字节，为存储列的宽度）。
访问令牌有效期 2 小时，刷新令牌 7 天。密码错误不限制尝试次数。

### 6.2 总览

| 接口 | 参数 | `data` |
| --- | --- | --- |
| `GET /system/info` | — | `version`、`goVersion`、`startedAt`、`serverTime`、`dbDriver`、`leader` |
| `GET /apps` | — | 数组，每项 `{ app, instances, jobs, reported, registered, latestBeat, autoCreate, timezone, retentionDays }`：在线实例数、库中的任务数、在线实例上报的任务数、其中已注册的数量、最近一次心跳，以及该应用的设置（随心跳上报，见 2.1；`retentionDays` 已填充为默认值 30，永久保留为 `-1`） |
| `GET /instances` | `app`、`live=true` | 数组，最近有心跳的排在前面，最多 1000 个。每项 `{ app, address, name, version, jobs, live, registered, lastBeat }` |
| `DELETE /instances` | `app`、`address`（都必填） | 移除一个**离线**的实例：删除该实例的记录及其上报的任务清单，任务记录和执行记录不受影响。实例仍在线时返回 409（下一次心跳会重新出现，须先停止执行器），实例不存在时返回 404。执行器之后仍上报心跳时会重新注册 |
| `POST /instances/cleanup` | 请求体 `{ "app" }`（可省） | 移除全部离线的实例；提供 `app` 时仅移除该应用的实例。执行器更换地址重启、容器重建后，旧地址的实例会一直保留在列表中，可用此接口一次清除。`data` 为 `{ "removed": 移除的数量 }` |
| `GET /reported` | `app`（必填） | 应用在线实例上报的任务清单（合并去重）。每项为任务设置加 `registered`（已注册时另有 `jobId`）和 `from`（上报它的实例）。应用不在线时为空数组。 |

`/apps`、`/instances` 对普通用户仅返回其可见的应用。

### 6.3 任务

| 接口 | 请求体 / 参数 | 说明 |
| --- | --- | --- |
| `GET /jobs` | `app`、`keyword`（任务名或标题中包含的关键字）、`enabled`、`page`、`pageSize` | 分页列出任务 |
| `POST /jobs` | `{ "app", "name", ...可选的初始设置 }` | 创建任务（手动注册）。已存在时返回 409。 |
| `GET /jobs/:id` | — | 任务详情 |
| `PUT /jobs/:id` | 要修改的项，如 `{ "cron": "0 4 * * *", "timeoutSec": 120 }` | 修改设置。**未提供的项不变**；提供 `""` 或 `0` 表示恢复为「未指定」。与代码声明相同的值不计为控制台修改。 |
| `PUT /jobs/:id/enabled` | `{ "enabled": false }` | 启用或停用。停用时排队中的执行记为 `skipped`。 |
| `POST /jobs/:id/revert` | — | 撤销控制台中修改过的设置，恢复为代码声明。没有修改过的项时返回 400。 |
| `POST /jobs/:id/run` | 可选 `{ "param": "一次性参数", "withDeps": false }` | 立即执行一次。任务已停用，或在线的执行器均不再上报该任务时返回 400。`withDeps` 为 `true` 时，本次执行成功后继续触发下游任务 |
| `DELETE /jobs/:id` | — | 删除任务。正在执行的执行不中断；排队中的执行记为 `skipped`。该任务的依赖关系同时删除 |
| `GET /apps/:app/dependencies` | `app`（必填） | 应用的任务依赖图：`{ "nodes": [{ "jobId", "name", "title", "enabled", "missing", "cron", "lastStatus", "lastRunId" }], "edges": [{ "from", "to", "mode" }] }`。仅包含存在依赖关系的任务；`from` 为上游任务编号，`to` 为下游任务编号，`mode` 为下游的触发条件 |

`id` 为任务编号，正整数，接口中以字符串传递。

任务详情（`jobs.View`）：

```json
{
  "id": "1", "app": "orders", "name": "cleanup", "title": "清理临时文件", "description": "",
  "cron": "0 3 * * *", "param": "", "timeoutSec": 600,
  "blockStrategy": "serial", "routeStrategy": "first", "retryCount": 0, "retryIntervalSec": 0,
  "enabled": true, "missing": false, "fromCode": true, "changed": ["cron"],
  "depMode": "all", "upstream": [{ "jobId": "7", "name": "export", "title": "导出订单", "enabled": true, "missing": false }],
  "downstream": [{ "jobId": "12", "name": "notify" }],
  "nextTrigger": "2026-12-25T03:00:00+08:00", "lastTrigger": null, "lastStatus": "", "lastFinished": null,
  "created": "2026-12-24T08:51:10Z", "updated": "2026-12-24T08:51:10Z"
}
```

`missing`：在线的执行器均不再上报该任务（代码中已删除，或者应用未启动——未启动时无法区分，因此不据此删除任务记录）。
`fromCode`：任务来自心跳清单（自动注册）。`changed`：在控制台修改过的项的名称，**仅任务详情返回**，列表接口不返回。
`lastStatus`：最近一次执行的状态，未执行过时为空串。

**立即执行**不会将停用的任务改为启用，也不要求任务有定时表达式。应用当前没有在线的执行器时同样可发起：
执行记录照常创建，由调度在下发时记为 `failed`，原因为「应用没有在线的执行器」。

**任务依赖**。创建或修改任务时可提供 `upstream`（上游任务编号数组，最多 20 个）和 `depMode`（触发条件：`all` 为全部上游执行成功后触发，默认；`any` 为任一上游执行成功即触发）。
修改时未提供 `upstream` 则保持不变，提供 `[]` 则清空。上游任务须与本任务在同一应用，不能依赖自身，不允许形成循环，否则返回 400。

- 上游执行成功后，下游的执行以 `dep`（依赖触发）方式创建，并带 `depRunId`（上游执行的编号）。下游无需配置定时表达式。
- 上游执行失败、失联或被终止且不再重试时，下游记为 `skipped`，原因为「上游未成功: 上游任务名」。上游仍将重试时，等重试结束后再判定。
- 下游已停用或代码中已删除时不触发。
- 修改上游任务列表后，仅此后上游的执行成功才会触发；之前的成功不再触发。
- 手动执行默认只触发该任务；`withDeps` 为 `true` 时，成功后同样触发下游。

### 6.4 执行

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /runs` | `jobId`、`app`、`jobName`、`status`、`trigger`、`from`、`to`、`page`、`pageSize` | 执行记录，按时间倒序。`from`、`to` 限定触发时刻的范围（RFC 3339：含 `from`、不含 `to`），可只提供其中一个 |
| `GET /stats/runs` | `from`（必填）、`to`、`tzOffset` | 一段时间内的执行统计，按触发时刻计算，重试的每次各计一次。含 `from`、不含 `to`，均为 RFC 3339；`to` 未提供时为当前时间。`tzOffset` 为时区相对 UTC 偏移的分钟数（东八区填写 480），小时按该偏移归类，未提供时按 0。单次最长 366 天、一百万次执行，超出时返回 400。`data` 为 `{ "total", "byStatus": { "success": 12, … }, "avgMs", "maxMs", "timed", "hours": [{ "at": "2026-12-29T01:00:00Z", "byStatus": { … } }], "jobs": [{ "jobId", "app", "name", "total", "success", "failed", "running", "avgMs", "maxMs" }] }`：`hours` 每小时一项，`at` 为该小时的起始时刻；`jobs` 每个任务一行，按次数降序，最多 1000 行；耗时仅统计有开始和结束时刻的执行，`timed` 为计入的次数 |
| `GET /runs/:runId` | — | 一次执行的详情 |
| `GET /runs/:runId/logs` | `after`（上一次获取的最后一行的行号，默认 0）、`limit`（默认 500，1–5000） | 日志，按写入顺序。`data` 为 `{ "items": [{ "seq", "at", "level", "message" }], "next" }`：`next` 非 0 表示可能还有后续，下一次从 `after=next` 继续获取；0 表示已获取完毕。 |
| `GET /runs/:runId/log.txt` | — | 该次执行的全部日志，下载为一个文本文件（非统一响应体）。开头为以 `#` 分隔的执行信息，随后每行一条日志，格式为「时刻 级别 内容」，末尾为结果和错误。时刻按该应用的时区书写 |
| `GET /logs/export` | `GET /runs` 的筛选条件，另加 `from`、`to`（RFC 3339，按触发时刻，含 `from`、不含 `to`） | 按条件将执行日志打包为 zip 下载。其中每次执行一个文本文件，格式同 `log.txt`，位于 `应用/任务名/触发时刻-执行编号.log`；根目录下有一份 `manifest.json`（导出时间、条件、执行次数、日志行数）。单次最多 20000 次执行、1000000 行日志，超出时返回 400。没有符合条件的执行时，zip 中仅有 `manifest.json` |
| `POST /runs/:runId/kill` | 可选 `{ "reason": "任务已无需执行" }` | 终止一次尚未结束的执行：记为 `killed` 并通知执行器。已结束的执行按原值返回。 |
| `POST /runs/delete` | `{ "ids": ["执行编号", …] }`，1–500 个 | 删除执行记录及其日志。只能删除已结束的执行；含未结束的执行时整批不删除，返回 400 |
| `POST /runs/clear` | `{ "app", "jobId", "jobName", "status", "trigger", "from", "to" }`，均可省略 | 按条件删除已结束的执行记录，`data` 为 `{ "deleted", "skipped" }`：删除的条数、因未结束而保留的条数 |

两个下载接口同样需要访问令牌，因此无法通过浏览器地址栏直接访问：须携带 `Authorization` 发起请求，再将响应保存为文件。

执行详情（`runs.View`）：

```json
{
  "id": "50d37236ba29b4f6efc635a5032bcd22", "jobId": "1", "app": "smoke", "jobName": "hello",
  "trigger": "cron", "attempt": 0, "status": "success", "address": "127.0.0.1:19181",
  "param": "from-code", "timeoutSec": 30, "operator": "", "shardIndex": 0,
  "triggered": "2026-12-24T08:52:00Z", "started": "2026-12-24T08:52:01Z", "finished": "2026-12-24T08:52:01Z",
  "result": "ok", "error": "", "logLines": 1
}
```

重试的执行带 `retryOf`（上一次执行的编号）。`shardIndex` 为第几片（从 `0` 起），`shardTotal` 为本次共分几片，
非分片广播的执行没有 `shardTotal`。`merged` 仅在「立即执行」的返回中出现：该次触发已并入排队中的执行。
依赖触发的执行带 `depRunId`（上游执行的编号）。`trigger` 为 `cron`（定时触发）、`manual`（手动执行）、`retry`（失败重试）或 `dep`（依赖触发）。
失败原因记录在 `error` 中；`killed`、`lost`、`skipped` 的 `error` 为中心填写的原因。

### 6.5 用户和操作日志

`/users` 下的接口仅**管理员**可调用，普通用户返回 403。

| 接口 | 请求体 | 说明 |
| --- | --- | --- |
| `GET /users` | `page`、`pageSize`；可选 `keyword`（用户名中包含的关键字） | 分页列出用户，按创建时间升序。`data` 为 `{ "items", "total", "page", "pageSize" }`，每项为用户信息（见 6.1） |
| `GET /users/options` | — | 全部用户的用户名和启用状态：`[{ "userName", "enabled" }]`，供下拉框使用 |
| `GET /users/:id` | — | 按编号获取用户，结构与列表中的每一项相同 |
| `POST /users` | `{ "userName", "password", "role", "permissions", "apps" }`，后三项可省 | 新建用户。`role` 未提供时为 `user`。普通用户的 `permissions` 未提供时为默认集合（各页面的查看、任务和执行记录下的全部操作、报表的下载图片和导出数据），`apps` 未提供时为空（无法查看任何应用）。用户名已存在时返回 409 |
| `PUT /users/:id` | 仅携带要修改的项：`password`、`role`、`permissions`、`apps`、`enabled` | 修改用户。提供密码时修改密码，并使该用户的所有登录失效；停用（`enabled: false`）同样如此。仅修改菜单权限和应用权限时，该用户无需重新登录，立即生效 |
| `POST /users/:id/password` | `{ "newPassword" }` | 重置密码，并使该用户的所有登录失效 |
| `DELETE /users/:id` | — | 删除用户。其操作日志保留 |

菜单权限编号（控制台页面加动作）：

| 控制台页面 | 菜单权限编号 |
| --- | --- |
| 概览 | `overview:view` |
| 任务 | `jobs:view`、`jobs:create`、`jobs:update`、`jobs:enable`、`jobs:run`、`jobs:delete` |
| 执行记录 | `runs:view`、`runs:kill`、`runs:download_log`、`runs:export`、`runs:delete` |
| 执行器 | `executors:view`、`executors:cleanup` |
| 依赖关系 | `dependencies:view` |
| 报表 | `report:view`、`report:download_image`、`report:export_data`、`report:schedule` |
| 告警记录 | `alerts:view`、`alerts:delete` |
| 告警设置 | `alert-settings:view`、`alert-settings:update`、`alert-settings:test` |
| 操作日志 | `audit:view` |

- 登录、刷新令牌、修改自身密码、`GET /system/info`、`GET /apps` 登录后即可调用；`GET /stats/runs` 具备概览或报表任一页面的「查看」权限即可调用。
- 为普通用户勾选某个页面的任一菜单权限时，该页面的 `view` 自动一并勾选。
- 最后一个启用的管理员不可停用、不可改为普通用户、不可删除，否则返回 400；不可停用或删除当前登录的用户，否则返回 400。
- 部署后首次启动创建的用户为管理员；从旧版本升级时，库中原有的管理员自动保持为管理员。
- 新建普通用户时，默认的菜单权限不含 `runs:delete`、`alerts:delete`、`report:schedule`。

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /operation-logs` | `page`、`pageSize`；可选的筛选：`userName`、`module`、`operation`、`status`（响应码）、`ip`，均为精确匹配；`keyword`（在说明、请求的接口中搜索）；`from`、`to`（RFC 3339，含 `from`、不含 `to`，可只提供其中一个） | 操作日志，按时间倒序。每项 `{ "id", "userId", "userName", "module", "operation", "description", "method", "path", "params", "status", "errorMsg", "ip", "costMs", "createdAt" }`：操作人、模块、操作类型、简要说明、请求方法和路径、请求参数（密码、密钥已在服务端脱敏）、响应码、失败原因、来源地址、耗时（毫秒）。`module` 为 `auth`、`user`、`job`、`run`、`executor`、`alert`、`report` 之一；`operation` 为 `login`、`password`、`create`、`update`、`delete`、`enable`、`disable`、`run`、`kill`、`download`、`export`、`revert`、`remove`、`cleanup`、`test`、`send` 之一。失败的请求同样记录。保留 90 天。0.6.x 的 `GET /audit` 已移除 |

### 6.6 告警

告警设置存储在中心数据库中，整个中心一份：通知条件、通知渠道、各渠道的地址和凭据。

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /alerts/settings` | — | 告警设置。签名密钥和邮箱密码不返回真实值：为空字符串，由 `secretSet`、`passwordSet` 表示库中是否已存储 |
| `PUT /alerts/settings` | 整份设置（见下文） | 覆盖保存。签名密钥、邮箱密码留空表示不修改；更换 Webhook 地址的机器人后，原密钥不再沿用。设置不合法时返回 400，并说明不合法的项 |
| `POST /alerts/test` | `{ "settings": { … }, "channel": "feishu" }` | 按 `settings` 中的值向 `channel` 发送一条测试消息，不保存。`channel` 为 `wecom`、`feishu`、`dingtalk`、`email` 之一，密钥和密码留空时使用库中存储的值。该渠道的地址、凭据不完整时返回 400；发送失败同样返回 400，`msg` 为原因 |
| `GET /alerts/events` | `page`、`pageSize`；可选的筛选：`status`（`pending`、`sent`、`failed`）、`kind`（`fail`、`recover`、`offline`、`online`）、`from`、`to`（RFC 3339，事件发生时刻的范围：含 `from`、不含 `to`） | 告警记录，按时间倒序。保留 30 天 |
| `POST /alerts/events/delete` | `{ "ids": [1, 2] }`，1–500 个 | 删除指定的告警记录 |
| `POST /alerts/events/clear` | `{ "status", "kind", "from", "to" }`，均可省略，含义同 `GET /alerts/events` | 按条件删除告警记录，`data` 为 `{ "deleted" }` |

设置（`alerts.Settings`）：

```json
{
  "enabled": true, "failStreak": 1, "executorOffline": true, "silenceMinutes": 30,
  "wecom":    { "enabled": true,  "webhook": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…", "secret": "", "secretSet": false },
  "feishu":   { "enabled": false, "webhook": "", "secret": "", "secretSet": false },
  "dingtalk": { "enabled": true,  "webhook": "https://oapi.dingtalk.com/robot/send?access_token=…", "secret": "", "secretSet": true },
  "email": {
    "enabled": true, "host": "smtp.qq.com", "port": 465, "encryption": "ssl",
    "user": "jc@qq.com", "password": "", "passwordSet": true, "from": "jc@qq.com", "recipients": ["a@example.com"]
  },
  "updatedAt": "2026-12-29T09:00:00Z"
}
```

- `enabled` 为总开关，关闭后不记录任何告警，也不发送任何通知。
- `failStreak`：任务连续失败几次后才通知，`1` 表示首次失败即通知，`0` 表示任务失败不通知。仍将重试的那一次不计入，重试也失败后才计一次。
- `executorOffline`：一个应用的执行器全部离线时通知，恢复在线时再次通知。
- `silenceMinutes`：同一事件通知后，在该分钟数内不重复通知；超过后仍在失败则再通知一次。任务恢复后重新计数。
- 群机器人的地址须以各自固定的前缀开头：企业微信 `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=`、飞书 `https://open.feishu.cn/open-apis/bot/v2/hook/`（国际版为 `https://open.larksuite.com/open-apis/bot/v2/hook/`）、钉钉 `https://oapi.dingtalk.com/robot/send?access_token=`。飞书、钉钉可配置签名密钥，在机器人启用签名校验时使用。
- 邮件的 `encryption` 为 `ssl`（通常为 465 端口）、`starttls`（通常为 587）或 `none`；`port` 未提供时按其推导。`from` 未提供时为邮箱登录账号。

告警记录（`alerts.EventView`）为 `{ "id", "kind", "title", "text", "status", "error", "attempts", "created", "sent" }`。
`kind` 为 `fail`（任务失败）、`recover`（任务恢复）、`offline`（执行器全部离线）、`online`（恢复在线）；`status` 为 `pending`（待发送）、`sent`（已发送）、`failed`（重试之后仍发送失败，原因在 `error`，已尝试的次数在 `attempts`）。
发送失败的按 10 秒、30 秒、1 分钟、5 分钟各重试一次；一小时内最多记录 50 条，超出部分不记录。

### 6.7 报表

报表的统计接口为 `GET /stats/runs`（见 6.3）。定时发送的设置存储在中心数据库中，整个中心一份。

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /report/schedule` | — | 定时发送的设置与发送状态。设置各项之外另含 `nextSendAt`（下一次发送时刻，未启用时为空）、`lastSentAt`、`lastError`（最近一次发送失败的原因）、`updatedAt` |
| `PUT /report/schedule` | 整份设置（见下文） | 整体替换。设置不合法时返回 400，并说明不合法的项；`apps` 中含当前用户无权访问的应用时返回 403 |
| `POST /report/send` | — | 按已保存的设置立即发送一次，不论是否启用。发送失败同样返回 200，原因在 `data.error`；`data` 另含 `subject`、`recipients` |

设置（`report.Settings`）：

```json
{
  "enabled": true, "frequency": "daily", "hour": 9, "minute": 0,
  "weekday": 1, "dayOfMonth": 1, "everyHours": 6,
  "apps": ["order-sync"], "recipients": ["ops@example.com"], "timezone": "Asia/Shanghai"
}
```

- `frequency` 为 `daily`、`workday`、`weekly`、`monthly`、`hourly` 之一。`weekday` 为 1–7（1 为周一），`dayOfMonth` 为 1–31（当月无该日期时取月末），`everyHours` 为 1–72。
- 发送时刻和统计范围按 `timezone`（IANA 名称）计算。`daily`、`workday` 统计前一天，`weekly` 统计上一周（周一至周日），`monthly` 统计上个月，`hourly` 统计发送时刻前 `everyHours` 小时。
- `apps` 为统计的应用范围，为空表示全部应用。`recipients` 为 1–50 个邮箱地址。
- 邮件通过告警设置中的邮件渠道（`alerts.settings.email`）发送。

### 6.8 指标 `GET /metrics`

供 Prometheus 抓取，使用 Prometheus 文本格式。**无需登录**，不在 `/api/v1` 下，与控制台共用同一端口。
指标列表、接入 Prometheus 的方法以及 Grafana 面板见 README 的「指标」一节。

## 7. 状态码

| 状态码 | 触发条件 |
| --- | --- |
| 200 | 成功 |
| 400 | 请求内容不合法：JSON 无法解析、缺少必填项、取值超范围、名称或定时表达式不合法 |
| 401 | 未携带令牌、令牌不正确、令牌过期；或使用了错误种类的令牌。用户被停用后，其原有令牌同样视为无效 |
| 403 | 没有权限：普通用户未勾选该菜单权限，或无权查看该应用；非管理员调用 `/users`；已停用的用户登录 |
| 404 | 地址中的编号不存在 |
| 409 | 冲突：已注册的任务仍存在；用户名已被占用；要移除的实例仍在线 |
| 5xx | 中心内部错误，详细信息记录在日志中 |

执行器接口不接受访问令牌，管理接口不接受执行器令牌，均返回 401。

## 8. 执行器实现清单

编写 SDK（或使用其他语言自行接入）时须做到：

1. 启动时在配置的端口上提供 `/run`、`/kill`、`/run/:runId/status` 三个接口，校验 `X-Job-Center-Token`。
2. 按建议的间隔（`heartbeatSec`）上报心跳，携带**该实例承载的任务清单**、自身地址和该应用的设置（`settings`，可不携带）；进程退出前无需专门通知，中心 90 秒后自动将其视为离线。
3. 收到 `/run`：校验令牌 → 记录该次执行 → 立即返回 2xx → 在后台运行任务。任务按 `app` + `jobName` 定位；找不到对应的任务方法时同样返回 2xx，然后上报 `failed`。
   请求中的 `shardIndex`、`shardTotal` 须可供任务读取（分片广播时每个实例处理一部分数据，以此划分）。
4. 执行过程中分批推送日志（单行最多 8 KB，一次执行最多保存 20000 行），结束时上报结果。推送失败时重试若干次，仍失败则放弃，不要阻塞任务。
5. `timeoutSec` 大于 0 时，执行器也可在超时后自行取消任务并上报 `failed`；即使不取消，中心也会在宽限期后终止。
6. 收到 `/kill`：取消该次执行的上下文。终止后无需再上报结果。
7. `/run/:runId/status` 须能返回最近结束的执行的结果——结果须在内存中至少保留几分钟。
