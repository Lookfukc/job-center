# job-center 接口协议

这份文档是调度中心和执行器（SDK）、控制台之间的约定。Go SDK 和 Java Starter 都按它实现；
以后协议有变，先改这里，再改代码。

三个角色：

| 角色 | 说明 |
| --- | --- |
| 中心 | `job-center` 本身。存任务档案、算触发时间、下发执行、收执行结果和日志。 |
| 执行器 | 嵌在业务程序里的一个 HTTP 服务，由 SDK 提供。收中心的下发，跑任务，把结果和日志推给中心。 |
| 控制台 / 脚本 | 调管理接口：登录、看任务、改设置、手动执行、终止执行。 |

数据的流向是固定的：**执行编号由中心生成，触发先落库再下发，日志由执行器推送**。执行器从不主动发起执行，也不决定下一次什么时候跑。

## 1. 通用约定

**地址**。执行器的地址写成 `host:port`，不带 `http://`，要保证中心能访问到（容器里别写 `127.0.0.1`）。中心只走 HTTP。

**令牌**有两套，互不通用：

| 令牌 | 放哪 | 谁检查 | 用途 |
| --- | --- | --- | --- |
| 执行器接入令牌 | 请求头 `X-Job-Center-Token` | 中心（执行器接口）、执行器（SDK 的 HTTP 服务） | 中心 ↔ 执行器之间的每个请求 |
| 管理员令牌 | 请求头 `Authorization: Bearer <access_token>` | 中心（管理接口） | 控制台和脚本 |

执行器接入令牌在中心那边设（环境变量 `JOB_CENTER_EXECUTOR_TOKEN`，或者配置文件里的 `executor_token`），至少 16 位；
SDK 和 Starter 那边配同一个值。

**响应体**是统一的 JSON：

```json
// 成功：HTTP 200
{ "code": 200, "msg": "ok", "data": ... }
// 失败：HTTP 状态码和 code 是同一个数
{ "code": 400, "msg": "请求内容不合法: ..." }
```

`data` 是 `null` 表示接口不返回内容。5xx 的响应带 `Retry-After: 5`；401 带 `WWW-Authenticate: Bearer realm="job-center"`。
5xx 的 `msg` 只有「服务内部错误」，细节在中心日志里。

**时间**一律 RFC 3339（如 `2026-12-24T08:52:01.276Z`）；没有的时刻是 `null`。

**请求体上限**：管理接口 1 MB；`/api/v1/executor/` 下的接口 16 MB。超了按 400 处理。

**名字的规则**（应用名、任务名相同）：字母、数字、点、下划线、连字符，1–63 位。应用名区分大小写。

## 2. 执行器 → 中心

三个接口都带 `X-Job-Center-Token`，都挂在 `/api/v1/executor` 下。

### 2.1 心跳 `POST /api/v1/executor/heartbeat`

执行器每隔一段时间报一次，带上它承载的任务清单和这个应用的设置。中心用它做四件事：记下这个实例还活着；
应用在线的执行器上报的清单变了（代码里加了任务、删了任务、改了设置），在这里跟上档案；
按清单决定哪些实例能接某个任务（没上报这个任务的实例里没有这段代码，中心不会发给它）；
按设置决定这个应用要不要自动建档、按哪个时区算时间表、执行记录留多久。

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
| `address` | 是 | 执行器自己监听的 `host:port`。同一个应用里按它区分实例。 |
| `name` | 否 | 实例名，只用来显示 |
| `version` | 否 | 业务程序的版本，只用来显示 |
| `jobs` | 否 | 任务清单，每项是一个任务名加它的设置（见第 4 节）。空数组或省略表示这个实例没有任务。 |
| `settings` | 否 | 这个应用的设置，见下。省略、空对象都表示每一项用默认值 |

**应用设置**是每个应用自己的，写在业务程序的配置里，由执行器随心跳报上来：Go SDK 的 `auto-create`、`timezone`、`retention-days`，
Java Starter 的 `job-center.auto-create`、`job-center.timezone`、`job-center.retention-days`。中心按**最后收到的一次心跳**记下它们，
所以同一个应用的几个实例要写成一样的值。没有执行器报过心跳的应用（只在页面上登记了任务）用的是默认值。

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `autoCreate` | `false` | 执行器上报了、而中心里还没有档案的任务，要不要自动建档（见第 4 节） |
| `timezone` | 空 | 这个应用的任务的定时表达式按哪个时区算。写时区名，如 `Asia/Shanghai`；空是 UTC |
| `retentionDays` | `30` | 这个应用的执行记录和日志在中心留多少天，1–3650；`-1` 是一直留着 |

取值不合法（时区名不认识、天数越界）回 400，这次心跳整个不算。

响应 `data`：

```json
{ "heartbeatSec": 30, "serverTime": "2026-12-24T08:52:01Z" }
```

`heartbeatSec` 是建议的心跳间隔。**超过 90 秒（三倍）没报，中心就当这个实例下线了**：不再给它发执行，
正在它上面跑的执行会被记成结果不明（`lost`）。

清单里的任务名要合法、不能重复，设置要合法（定时表达式要能解析），否则回 400，这次心跳整个不算。

### 2.2 推日志 `POST /api/v1/executor/runs/:runId/logs`

执行器在执行过程中分批推，也可以把最后一批放进结果里一起报（2.3）。

```json
{ "lines": [ { "at": "2026-12-24T08:52:02Z", "level": "info", "message": "开始同步" } ] }
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `lines[].message` | 是 | 日志内容，一行最多 8 KB，超出的截掉 |
| `lines[].level` | 否 | `debug` / `info` / `warn` / `error`；空是 `info` |
| `lines[].at` | 否 | 执行器写下这一行的时刻；没有就由中心补成收到的时间 |

响应 `data`：`{ "accepted": 10, "dropped": false }`。`accepted` 是收下的行数；
一次执行最多保存 20000 行，超出的不保存，`dropped` 为 `true`。执行已经结束之后推来的日志照样收（只要没超上限）。
执行编号不存在回 404。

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
| `status` | 是 | 只能是 `success` 或 `failed` |
| `result` | 否 | 结果摘要，最多 64 KB，超出的截掉 |
| `error` | 否 | 失败原因，最多 4 KB。`failed` 而没给时，中心记「执行失败（执行器没有说明原因）」 |
| `startedAt` / `finishedAt` | 否 | 执行器记录的开始、结束时刻；没给就用中心知道的 |
| `logs` | 否 | 最后一批日志，格式同 2.2 |

响应 `data`：`{ "applied": true, "status": "success" }`。

`applied` 说明中心有没有采纳这次上报。**谁先到算谁**：中心已经给这次执行记了结果（超时终止、实例失联、人工终止），
迟到的上报不采纳，`status` 是中心记录的那个状态。只有「结果不明」（`lost`）例外——迟到的结果就是答案，会被采纳，但不会再触发重试。

执行编号不存在回 404。

## 3. 中心 → 执行器

这三个接口由 **SDK 在业务程序里实现**。地址是执行器心跳时报的 `address`，路径不带 `/api/v1` 前缀。
每个请求都带 `X-Job-Center-Token`，执行器要核对：不对的回 401。请求体是 JSON。

| 中心的应答 | 中心怎么理解 |
| --- | --- |
| 2xx | 收下了 |
| 404（`/run/:runId/status`） | 执行器不认识这次执行，多半是重启过 → 这一次记成 `lost` |
| 4xx（下发时） | 没送到 → 记成 `failed`，按重试设置处理 |
| 5xx、超时（中心等 10 秒）、连接断开 | 不知道送没送到 → 记成 `lost`，不重试 |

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
| `runId` | 执行编号，32 位十六进制。报结果、推日志、查状态都用它。 |
| `app` / `jobName` | 应用名、任务名。执行器按这两个找到要跑的方法。 |
| `param` | 任务参数，原样交给任务；空串表示没有。 |
| `timeoutSec` | 单次执行的最长秒数；`0` 是不限制。 |
| `attempt` | `0` 是第一次，`1`、`2`… 是第几次重试。 |
| `triggeredAt` | 中心登记这次执行的时刻 |
| `shardIndex` / `shardTotal` | 只在分片广播时带（见第 4 节）：这是第几片（从 `0` 起）、这次分成了几片。原样交给任务，任务自己决定每一片处理哪一部分数据。别的路由策略没有这两个字段 |

执行器的本分：**校验令牌 → 收下这次执行、马上回 2xx → 在后台跑 → 报结果**。不要在应答里等任务跑完。
响应体可以没有；有就得是 JSON。同一个 `runId` 重复收到（网络重试不会发生，但要防）按已收下处理，不要跑两遍。

### 3.2 终止执行 `POST /kill`

```json
{ "runId": "1ecea068d5477782c27bf42b79ba706d" }
```

让执行器终止一次还在跑的执行：取消它的上下文，能中断就中断。已经结束的或者不认识的都回 2xx 即可，不用回 404。
终止之后执行器不必再报结果——中心已经把这次执行记成 `killed`，报了也不采纳。

### 3.3 查状态 `GET /run/:runId/status`

中心在拿不准一次执行的下落时来问：执行超过超时时间还没报结果、执行器很久没有消息。返回执行器**此刻所知**的状态：

```json
{ "status": "running", "result": "", "error": "", "startedAt": "2026-12-24T08:52:02Z", "finishedAt": "" }
```

`status` 是 `running` / `success` / `failed`。已经结束的按实际结果填——中心会拿它补上这次执行的记录
（所以执行器要在内存里留一小段时间的结果，别报完就忘）。不认识的回 404。

## 4. 任务设置

任务是「应用名 + 任务名」唯一确定的。设置的来源有两处：**代码里的声明**（随心跳上报）和**页面上的修改**。
实际生效的是代码声明叠上页面修改；页面上改过的项不再跟代码走，直到在页面上撤掉（`revert`）。

| 字段 | 类型 | 取值 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 见名字规则 | 任务名，不能改 |
| `title` | string | 最多 127 字 | 页面上显示的名称；空则显示任务名 |
| `description` | string | 最多 2000 字 | 说明 |
| `cron` | string | 最多 127 字符 | 定时表达式，见下。**空表示不定时，只能手动执行。** |
| `param` | string | — | 任务参数，执行时原样下发 |
| `timeoutSec` | int | 0–86400 | 单次执行的最长秒数；0 是不限制 |
| `blockStrategy` | string | `serial` / `discard` / `cover` / `merge`，默认 `serial` | 上一次还没跑完、下一次触发时间又到了时：排在后面等 / 丢掉这一次 / 终止上一次马上跑 / 合并（见下） |
| `routeStrategy` | string | `first` / `round` / `failover` / `shard`，默认 `first` | 多个实例在线时发给谁：每次都发排在最前的 / 轮流 / 优先发最近成功过的，自那次成功之后失败过或结果不明的实例靠后 / 分片广播，每个实例各跑一片（见下） |
| `retryCount` | int | 0–10，默认 0 | 失败后重试几次 |
| `retryIntervalSec` | int | 0–3600 | 每次重试前等几秒 |

**合并（`merge`）**：在等的那一次最多留一条。已经有执行在排队时，新的触发不另记一条，而是并进排队的那一条，按最新的一次算：
触发时间、参数、操作人都换成最新那次触发的，不产生新的执行记录（`POST /jobs/:id/run` 把并进去的那一条原样返回，带 `merged: true`）。
正在跑的那一条不受影响，跑完后只补跑一次。重试的触发不参与合并，总是单独记一条。

**分片广播（`shard`）**：每次触发，上报了这个任务的每个在线实例各执行一份。每一份是一条普通的执行记录（触发方式相同，
各有自己的状态、日志和结果），下发时带 `shardIndex`、`shardTotal`。片号按在线实例的顺序分。重试保持原来的片号和片数，
只重试失败的那一片，到派发时发给当时还在的实例。实例数变了，下一次触发按新的实例数重新分。
一个在线实例都没有时记成 `failed`，原因写「应用没有在线的执行器」。阻塞策略按整个任务算：串行的任务上一批还有片在跑时，新的触发照样排队。

**定时表达式**的写法和 Spring 的 `@Scheduled`、xxl-job 是同一路：5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周），
也认 `@every 30s`、`@hourly`、`@daily`。按这个应用的时区算（心跳里的 `settings.timezone`，没写是 UTC）；
要给单个任务指定时区，在表达式前面加 `CRON_TZ=Asia/Shanghai `。

例子：`*/1 * * * *` 每分钟；`0 3 * * *` 每天 3 点；`*/10 * * * * *` 每 10 秒；`0 0 9 * * 1-5` 工作日 9 点。

**自动建档**：这个应用开了自动建档（心跳里的 `settings.autoCreate` 为 `true`，默认关）时，清单里有而库里没有的任务自动建档，
按代码声明运行，页面上可以改设置。没开时，清单只用来显示「上报了但没建档」，要在页面上登记之后才会运行。

## 5. 一次执行是怎么走的

```
触发 ──► queued ──► running ──► success
                     │    └────► failed ──► （按设置重试：新的执行，attempt+1）
                     └────► killed          （超时终止、人工终止、cover 策略）
                     └────► lost            （结果不明；迟到的结果会被采纳）
        ├──► skipped                       （discard 策略；排队中任务被删除、停用或代码里删掉）
        └──► 并进已经在等的那一条           （merge 策略：不新增记录，按最新的一次算）
```

| 状态 | 含义 | 还会变吗 |
| --- | --- | --- |
| `queued` | 已登记，还没发出去（在排队，或者还没到重试时间） | 会 |
| `running` | 已发给执行器 | 会 |
| `success` / `failed` | 执行器报了结果 | 不会 |
| `killed` | 被终止 | 不会 |
| `lost` | 结果不明：发出去了没拿到应答、执行器重启、实例失联 | 迟到的结果会被采纳 |
| `skipped` | 这次触发没有执行 | 不会 |

**触发方式**（`trigger`）：`cron` 定时触发；`manual` 页面上点的（带操作人 `operator`，可以带一次性的参数，不改任务设置）；`retry` 重试。
分片广播的一次触发会分成多份执行，它们的 `trigger` 相同，靠 `shardIndex` 区分。

中心的行为，执行器不需要配合，但写 SDK 时要知道：

- 触发先落库：`queued` 的记录先写进库，再下发给执行器。中心每一拍（1 秒）最多登记 500 次到点的触发、下发 200 次执行，
  剩下的下一拍接着来；同时执行的数量不设上限。
- 排队中的执行在任务被删除、停用，或者在线的执行器都不再上报这个任务时，记成 `skipped`。
- 应用没有在线的执行器，或者在线的实例都没有上报这个任务（代码里删了、或者新旧版本并存时旧实例还没重启）：
  这次执行记成 `failed`，原因写明是哪一种；任务设了重试就按重试设置再试，届时实例回来了就能跑。
- 执行超过 `timeoutSec` 还没报结果：中心先留 30 秒宽限，再去执行器那儿问一次状态，还在跑就终止，
  记成 `killed`（原因「执行超时，已终止」），并发 `/kill`。
- 中心随时可能来查状态（`GET /run/:runId/status`）：不限制超时的执行，发出去 5 分钟后开始每隔 30 秒问一次。
- 只有中心的主实例负责调度和看门狗；多个中心实例共用一个数据库时，靠库里的锁选主。

## 6. 管理接口

都挂在 `/api/v1` 下，除登录和刷新令牌外都要 `Authorization: Bearer <access_token>`。
带 `page` 的接口：`page` 从 1 数、最大 100000；`pageSize` 默认 20、1–200。返回 `data` 是
`{ "items": [...], "total": 100, "page": 1, "pageSize": 20 }`。

登录的账号分**管理员**和**普通用户**（见 6.5）。普通用户受勾给它的菜单权限和应用权限的限制：

- 没勾的菜单权限回 403，`msg` 里是缺哪一项。
- 查询类的接口（`/apps`、`/instances`、`/jobs`、`/runs`、`/stats/runs`、导出日志）只覆盖它看得到的应用。
- 参数里的 `app`、或者地址指向的任务、执行，不在它看得到的应用里时回 403（`没有权限看应用 xxx`）。

管理员不受限制。

### 6.1 登录

| 接口 | 请求体 | 说明 |
| --- | --- | --- |
| `POST /auth/login` | `{ "userName", "password" }` | 返回 `access_token`、`refresh_token`、`token_type`（`Bearer`）、`expires_in`（秒）和账号信息（形状见下）。账号被停用时回 403 |
| `POST /auth/refresh` | `{ "refresh_token" }` | 换一对新令牌 |
| `POST /auth/logout` | `{ "refresh_token" }` | 让这个刷新令牌失效 |
| `GET /auth/profile` | — | 当前登录的账号 |
| `PUT /auth/password` | `{ "oldPassword", "newPassword" }` | 改密码；改完所有已登录的控制台都掉线 |

账号信息：`{ "id", "userName", "role", "enabled", "permissions", "apps", "createdAt", "updatedAt" }`。
`role` 是 `admin`（管理员）或者 `user`（普通用户）；`permissions` 是勾上的菜单权限的编号，`apps` 是应用权限（能看的应用），管理员这两栏都是空数组（不受限制）。

用户名不区分大小写。用户名和密码只要求不为空、不含空白字符，长度和字符都不限（用户名最长 63 字节，是存放的那一列的宽度）。
访问令牌 2 小时，刷新令牌 7 天。输错密码不限制次数。

### 6.2 总览

| 接口 | 参数 | `data` |
| --- | --- | --- |
| `GET /system/info` | — | `version`、`goVersion`、`startedAt`、`serverTime`、`dbDriver`、`leader` |
| `GET /apps` | — | 数组，每项 `{ app, instances, jobs, reported, registered, latestBeat, autoCreate, timezone, retentionDays }`：在线实例数、库里的任务数、在线实例上报的任务数、其中已建档的数、最近一次心跳，以及这个应用的设置（随心跳报上来的，见 2.1；`retentionDays` 已经补成默认值 30，永久保留是 `-1`） |
| `GET /instances` | `app`、`live=true` | 数组，最近有心跳的在前，最多 1000 个。每项 `{ app, address, name, version, jobs, live, registered, lastBeat }` |
| `DELETE /instances` | `app`、`address`（都必填） | 移除一个**离线**的实例：删掉它的登记和它上报的任务清单，任务档案和执行记录不动。实例还在线时回 409（它下一次心跳又会回来，要先停掉执行器），没有这个实例回 404。执行器之后还报心跳，会重新登记上来 |
| `POST /instances/cleanup` | 请求体 `{ "app" }`（可省） | 移除全部离线的实例，给了 `app` 只移除这个应用的。执行器换地址重启、容器重建之后，旧地址的实例会一直留在列表里，用它一次清掉。`data` 是 `{ "removed": 移除了几个 }` |
| `GET /reported` | `app`（必填） | 应用在线实例上报的任务清单（合起来去重）。每项是任务设置加 `registered`（已建档时另有 `jobId`）和 `from`（哪些实例上报了它）。应用不在线时是空数组。 |

`/apps`、`/instances` 对普通用户只返回它看得到的应用。

### 6.3 任务

| 接口 | 请求体 / 参数 | 说明 |
| --- | --- | --- |
| `GET /jobs` | `app`、`keyword`（任务名或标题里包含的字）、`enabled`、`page`、`pageSize` | 分页列出任务 |
| `POST /jobs` | `{ "app", "name", ...可选的初始设置 }` | 登记任务。已存在回 409。 |
| `GET /jobs/:id` | — | 任务详情 |
| `PUT /jobs/:id` | 要改的项，如 `{ "cron": "0 4 * * *", "timeoutSec": 120 }` | 改设置。**没给的项不动**；给 `""` 或 `0` 表示改回「没有指定」。和代码声明相同的值不算页面修改。 |
| `PUT /jobs/:id/enabled` | `{ "enabled": false }` | 启用或停用。停用时排队中的执行记成 `skipped`。 |
| `POST /jobs/:id/revert` | — | 撤掉页面上改过的设置，回到代码声明。没有改过的项回 400。 |
| `POST /jobs/:id/run` | 可选 `{ "param": "一次性参数" }` | 立即执行一次。任务停用、或者在线的执行器都不再上报它时回 400。 |
| `DELETE /jobs/:id` | — | 删除任务。正在执行的那一次不打断；排队中的记成 `skipped`。 |

`id` 是任务的编号，正整数，接口里按字符串传。

任务详情（`jobs.View`）：

```json
{
  "id": "1", "app": "orders", "name": "cleanup", "title": "清理临时文件", "description": "",
  "cron": "0 3 * * *", "param": "", "timeoutSec": 600,
  "blockStrategy": "serial", "routeStrategy": "first", "retryCount": 0, "retryIntervalSec": 0,
  "enabled": true, "missing": false, "fromCode": true, "changed": ["cron"],
  "nextTrigger": "2026-12-25T03:00:00+08:00", "lastTrigger": null, "lastStatus": "", "lastFinished": null,
  "created": "2026-12-24T08:51:10Z", "updated": "2026-12-24T08:51:10Z"
}
```

`missing`：在线的执行器都不上报这个任务了（代码里删掉了，或者应用没启动——没启动时分不清，所以不据此删档案）。
`fromCode`：任务是从心跳清单里来的（自动建档）。`changed`：页面上改过的项的名字。
`lastStatus`：最近一次执行的状态，没执行过是空串。

**立即执行**不会把停用的任务改成启用，也不要求任务有定时表达式。应用此刻没有在线的执行器时也能点：
执行照样登记下来，由调度在派发时记成 `failed`，原因写明「应用没有在线的执行器」。

### 6.4 执行

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /runs` | `jobId`、`app`、`jobName`、`status`、`trigger`、`from`、`to`、`page`、`pageSize` | 执行记录，新的在前。`from`、`to` 限定触发时刻的范围（RFC 3339：`from` 含、`to` 不含），可以只给一个 |
| `GET /stats/runs` | `from`（必填）、`to`、`tzOffset` | 一段时间里的执行统计，按触发时刻算，重试的每次各算一次。`from` 含、`to` 不含，都是 RFC 3339；`to` 不写就是现在。`tzOffset` 是时区相对 UTC 偏移的分钟数（东八区写 480），小时按它归，不写按 0。一次最长 366 天、一百万次执行，超了回 400。`data` 是 `{ "total", "byStatus": { "success": 12, … }, "avgMs", "maxMs", "timed", "hours": [{ "at": "2026-12-29T01:00:00Z", "byStatus": { … } }], "jobs": [{ "jobId", "app", "name", "total", "success", "failed", "running", "avgMs", "maxMs" }] }`：`hours` 每个小时一格，`at` 是这个小时开始的时刻；`jobs` 每个任务一行，次数多的在前，最多 1000 行；耗时只算有开始和结束时刻的，`timed` 是算进去的次数 |
| `GET /runs/:runId` | — | 一次执行的详情 |
| `GET /runs/:runId/logs` | `after`（上一次取到的最后一行的行号，默认 0）、`limit`（默认 500，1–5000） | 日志，按写入顺序。`data` 是 `{ "items": [{ "seq", "at", "level", "message" }], "next" }`：`next` 非 0 表示可能还有，下一次从 `after=next` 接着取；0 是取完了。 |
| `GET /runs/:runId/log.txt` | — | 这一次执行的全部日志，下载成一个文本文件（不是统一的响应体）。开头是以 `#` 分隔的执行信息，接着每行一条日志，写成「时刻 级别 内容」，最后是结果和错误。时刻按这个应用的时区写 |
| `GET /logs/export` | `GET /runs` 的筛选条件，另加 `from`、`to`（RFC 3339，按触发时刻，`from` 含、`to` 不含） | 按条件把执行日志打成一个 zip 下载。里面每次执行一个文本文件，格式同 `log.txt`，放在 `应用/任务名/触发时刻-执行编号.log`；最外面有一份 `manifest.json`（导出时间、条件、执行次数、日志行数）。一次最多 20000 次执行、1000000 行日志，超了回 400。没有符合条件的执行时，zip 里只有 `manifest.json` |
| `POST /runs/:runId/kill` | 可选 `{ "reason": "不需要了" }` | 终止一次还没结束的执行：记成 `killed` 并通知执行器。已经结束的原样返回。 |

两个下载接口也要管理员令牌，所以不能把地址直接贴进浏览器的地址栏：要带着 `Authorization` 请求之后把响应存成文件。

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

重试的那一次带 `retryOf`（上一执行的编号）。`shardIndex` 是第几片（从 `0` 起），`shardTotal` 是这次分成几片，
不是分片广播的执行没有 `shardTotal`。`merged` 只在「立即执行」的返回里出现：这一次触发并进了已经在等的那一条。
失败原因在 `error` 里；`killed`、`lost`、`skipped` 的 `error` 是中心写的原因。

### 6.5 用户和操作记录

`/users` 下的接口只有**管理员**能调，普通用户回 403。

| 接口 | 请求体 | 说明 |
| --- | --- | --- |
| `GET /users` | — | 全部账号，建得早的在前。每项是账号信息（见 6.1） |
| `POST /users` | `{ "userName", "password", "role", "permissions", "apps" }`，后三项可省 | 新建。`role` 不写是 `user`。普通用户的 `permissions` 不写是默认的那一套（各页面的查看、任务和执行记录下的全部操作、报表的下载图片和导出数据），`apps` 不写是空的（什么应用都看不到）。用户名已经有了回 409 |
| `PUT /users/:id` | 只带要改的项：`password`、`role`、`permissions`、`apps`、`enabled` | 修改。给了密码就改密码，并让它所有的登录失效；停用（`enabled: false`）也是。只改菜单权限和应用权限，对方不用重新登录，马上生效 |
| `POST /users/:id/password` | `{ "newPassword" }` | 重置密码，并让它所有的登录失效 |
| `DELETE /users/:id` | — | 删除。它的操作记录留着 |

菜单权限的编号（页面加动作）：

| 页面 | 菜单权限的编号 |
| --- | --- |
| 概览 | `overview:view` |
| 任务 | `jobs:view`、`jobs:create`、`jobs:update`、`jobs:enable`、`jobs:run`、`jobs:delete` |
| 执行记录 | `runs:view`、`runs:kill`、`runs:download_log`、`runs:export` |
| 执行器 | `executors:view`、`executors:cleanup` |
| 报表 | `report:view`、`report:download_image`、`report:export_data` |
| 告警记录 | `alerts:view` |
| 告警设置 | `alert-settings:view`、`alert-settings:update`、`alert-settings:test` |
| 操作记录 | `audit:view` |

- 登录、刷新令牌、改自己的密码、`GET /system/info`、`GET /apps` 登录了就能调；`GET /stats/runs` 概览和报表的「查看」有哪个都行。
- 普通用户勾了某个页面的某项菜单权限时，这个页面的 `view` 自动一起勾上。
- 最后一个启用的管理员不能停用、不能改成普通用户、不能删除，回 400；不能停用或删除当前登录的账号，回 400。
- 部署后第一次启动建的那个账号是管理员；从老版本升级上来的，库里原来的管理员自动是管理员。

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /audit` | `page`、`pageSize`；可选的筛选：`userName`（精确匹配）、`keyword`（在做了什么、对谁做的里找）、`from`、`to`（RFC 3339，`from` 含、`to` 不含，可以只给一个） | 操作记录，新的在前。每项 `{ "id", "userName", "action", "detail", "ip", "createdAt" }`。保留 90 天 |

### 6.6 告警

告警设置存在中心的数据库里，整个中心一份：什么时候通知、发到哪些渠道、每个渠道的地址和凭据。

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /alerts/settings` | — | 告警设置。签名密钥和邮箱密码不回真值：是空字符串，由 `secretSet`、`passwordSet` 说明库里有没有存 |
| `PUT /alerts/settings` | 整份设置（见下） | 覆盖保存。签名密钥、邮箱密码留空表示不改；换了 Webhook 地址的机器人，原来的密钥不再沿用。设置不合法回 400，说明哪一项不对 |
| `POST /alerts/test` | `{ "settings": { … }, "channel": "feishu" }` | 按 `settings` 里的值往 `channel` 发一条测试消息，不保存。`channel` 是 `wecom`、`feishu`、`dingtalk`、`email` 之一，密钥和密码留空时用库里存的。这个渠道的地址、凭据不完整回 400；发送失败也是 400，`msg` 里是原因 |
| `GET /alerts/events` | `page`、`pageSize`；可选的筛选：`status`（`pending`、`sent`、`failed`）、`kind`（`fail`、`recover`、`offline`、`online`）、`from`、`to`（RFC 3339，出事时刻的范围：`from` 含、`to` 不含） | 告警记录，新的在前。保留 30 天 |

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

- `enabled` 是总开关，关了之后什么都不记、什么都不发。
- `failStreak`：任务连续失败几次才通知，`1` 是第一次失败就通知，`0` 是任务失败不通知。还会重试的那一次不算，重试也失败了才算一次。
- `executorOffline`：一个应用的执行器全部离线时通知，恢复在线时再通知一声。
- `silenceMinutes`：同一件事通知过之后，多少分钟内不重复通知；过了还在失败会再通知一次。任务恢复之后重新数。
- 群机器人的地址要以各自固定的前缀开头：企业微信 `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=`、飞书 `https://open.feishu.cn/open-apis/bot/v2/hook/`（国际版是 `https://open.larksuite.com/open-apis/bot/v2/hook/`）、钉钉 `https://oapi.dingtalk.com/robot/send?access_token=`。飞书、钉钉可以带签名密钥，机器人开了签名校验时用。
- 邮件的 `encryption` 是 `ssl`（一般是 465 端口）、`starttls`（一般是 587）或者 `none`；`port` 不写时按它带出。`from` 不写就是登录账号。

告警记录（`alerts.EventView`）是 `{ "id", "kind", "title", "text", "status", "error", "attempts", "created", "sent" }`。
`kind` 是 `fail`（任务失败）、`recover`（任务恢复）、`offline`（执行器全部离线）、`online`（恢复在线）；`status` 是 `pending`（待发送）、`sent`（已发送）、`failed`（重试之后仍发送失败，原因在 `error`，试过的次数在 `attempts`）。
发送失败的按 10 秒、30 秒、1 分钟、5 分钟各重试一次；一个钟头里最多记 50 条，再多就不记了。

### 6.7 指标 `GET /metrics`

给 Prometheus 抓的，Prometheus 的文本格式。**不用登录**，也不在 `/api/v1` 下面，和页面在同一个端口上。
给了哪些指标、怎么接进 Prometheus、现成的 Grafana 面板，见 README 的「指标」一节。

## 7. 状态码

| 状态码 | 什么时候 |
| --- | --- |
| 200 | 成功 |
| 400 | 请求内容不合法：JSON 读不出来、缺必填项、取值超范围、名字或定时表达式不合法 |
| 401 | 没带令牌、令牌不对、令牌过期；或者用错了令牌的种类。账号被停用之后，它原来的令牌也按无效算 |
| 403 | 没有权限：普通用户没勾这项菜单权限，或者看不到这个应用；不是管理员却调了 `/users`；账号被停用时登录 |
| 404 | 地址里的编号不存在 |
| 409 | 冲突：登记的任务已经存在；用户名已经被占用；要移除的实例还在线 |
| 5xx | 中心内部出错，细节在日志里 |

执行器接口不认管理员令牌，管理接口不认执行器接入令牌，都是 401。

## 8. 执行器实现清单

写 SDK（或用别的语言自己接）时要做到：

1. 启动时在配置的端口上提供 `/run`、`/kill`、`/run/:runId/status` 三个接口，核对 `X-Job-Center-Token`。
2. 按建议的间隔（`heartbeatSec`）报心跳，带上**这个实例承载的任务清单**、它自己的地址和这个应用的设置（`settings`，可以不带）；进程退出前不必特意告别，中心 90 秒后自动当下线。
3. 收到 `/run`：校验令牌 → 记下这次执行 → 马上回 2xx → 后台跑任务。任务按 `app` + `jobName` 找；找不到对应的任务方法也回 2xx，然后报 `failed`。
   请求里的 `shardIndex`、`shardTotal` 要能让任务取到（分片广播时每个实例处理一部分数据，靠它来分）。
4. 执行过程中分批推日志（一行最多 8 KB，一次执行最多存 20000 行），结束时报结果。推送失败就重试几次，仍失败就放弃，不要阻塞任务。
5. `timeoutSec` 大于 0 时，执行器自己也可以在到点时取消任务并报 `failed`；即使不取消，中心也会在宽限期之后来终止。
6. 收到 `/kill`：取消这次执行的上下文。收住之后不必再报结果。
7. `/run/:runId/status` 要能答出最近结束的执行的结果——结果在内存里至少留几分钟。
