# job-center 管理接口

管理接口供脚本或第三方系统调用，也供排查控制台问题时查阅。执行器接入的协议见 [protocol.md](protocol.md)。

## 目录

- [通用约定](#通用约定)
- [登录](#登录)
- [总览](#总览)
- [任务](#任务)
- [执行](#执行)
- [用户与操作日志](#用户与操作日志)
- [菜单权限](#菜单权限)
- [告警](#告警)
- [报表](#报表)
- [指标](#指标)
- [健康检查](#健康检查)
- [状态码](#状态码)

## 通用约定

- 均位于 `/api/v1` 下，除登录和刷新令牌外均须携带 `Authorization: Bearer <access_token>`。
- 分页：`page` 从 1 开始、最大 100000；`pageSize` 默认 20、范围 1–200。
  分页返回的 `data` 为 `{ "items", "total", "page", "pageSize" }`。
- 用户分为管理员和普通用户两种角色，管理员不受限制。普通用户未勾选的菜单权限返回 403，`msg` 中说明缺少的权限项。
- `app` 或地址指向的任务、执行不在当前用户可见的应用范围内时返回 403（`没有权限访问应用 xxx`）。
- 列表、统计和导出类的接口仅返回用户可见的应用，包括 `/apps`、`/instances`、`/jobs`、`/runs`、`/stats/runs`、`/alerts/events`、`/operation-logs` 和导出日志。

### 登录

| 接口 | 请求体 | 说明 |
| --- | --- | --- |
| `POST /auth/login` | `{ "userName", "password" }` | 返回 `access_token`、`refresh_token`、`token_type`（`Bearer`）、`expires_in`（秒）和用户信息（见下）；用户被停用时返回 403 |
| `POST /auth/refresh`、`POST /auth/logout` | `{ "refresh_token" }` | 前者获取一对新令牌，后者使该刷新令牌失效 |
| `GET /auth/profile` | — | 当前登录的用户 |
| `PUT /auth/password` | `{ "oldPassword", "newPassword" }` | 修改密码，修改后所有已登录的控制台均失效 |

用户信息的结构：`{ "id", "userName", "role", "enabled", "permissions", "apps", "createdAt", "updatedAt" }`。
`role` 为 `admin`（管理员）或 `user`（普通用户），`permissions` 为已勾选的菜单权限编号（见「菜单权限」），`apps` 为可查看的应用。
管理员的 `permissions` 和 `apps` 均为空数组。

规则：

- 用户名不区分大小写，密码错误不限制尝试次数。
- 用户名和密码仅要求非空且不含空白字符，用户名最长 63 字节。
- 访问令牌有效期 2 小时，刷新令牌 7 天。

### 总览

| 接口 | 参数 | `data` |
| --- | --- | --- |
| `GET /system/info` | — | `version`、`goVersion`、`startedAt`、`serverTime`、`dbDriver`、`leader` |
| `GET /apps` | — | 数组，每项 `{ app, instances, jobs, reported, registered, latestBeat, autoCreate, timezone, retentionDays }`：应用名、在线实例数、库中的任务数、在线实例上报的任务数、其中已注册的数量、最近一次心跳，以及该应用的设置；`retentionDays` 未设置时为默认值 30，永久保留为 `-1` |
| `GET /instances` | `app`、`live=true` | 数组，最近有心跳的实例在前，最多 1000 个；每项 `{ app, address, name, version, jobs, live, registered, lastBeat }` |
| `DELETE /instances` | `app`、`address`（均必填） | 移除一个离线的实例及其上报的任务清单，任务记录和执行记录不受影响；实例仍在线时返回 409，不存在时返回 404 |
| `POST /instances/cleanup` | 请求体 `{ "app" }`（可省） | 移除全部离线的实例，提供 `app` 时仅移除该应用的实例；`data` 为 `{ "removed": 移除的数量 }` |
| `GET /reported` | `app`（必填） | 应用在线实例上报的任务清单（合并去重），每项为任务设置及 `registered`（已注册时另有 `jobId`）和 `from`（上报该任务的实例）；应用不在线时为空数组 |

### 任务

| 接口 | 请求体 / 参数 | 说明 |
| --- | --- | --- |
| `GET /jobs` | `app`、`keyword`（任务名或标题中包含的关键字）、`enabled`、`page`、`pageSize` | 分页列出任务 |
| `POST /jobs` | `{ "app", "name", ...可选的初始设置 }`，可携带 `upstream`（上游任务编号数组）和 `depMode` | 创建任务（手动注册），已存在时返回 409；`upstream` 的三种写法见下 |
| `GET /jobs/:id` | — | 任务详情：任务设置的各字段，另含下表的字段 |
| `PUT /jobs/:id` | 须修改的项，如 `{ "cron": "0 4 * * *", "timeoutSec": 120 }` | 未提供的项不变；提供 `""` 或 `0` 表示恢复为「未指定」；`upstream` 给出上游任务编号数组，空数组表示删除全部上游；`revertUpstream` 为 `true` 时仅将依赖恢复为代码中声明的值（任务须来自代码，否则 400） |
| `PUT /jobs/:id/enabled` | `{ "enabled": false }` | 启用或停用；停用时排队中的执行记为 `skipped` |
| `POST /jobs/:id/revert` | — | 撤销控制台中修改过的全部设置和上游依赖，恢复为代码声明；不存在修改过的项时返回 400 |
| `POST /jobs/:id/run` | 可选 `{ "param": "一次性参数", "withDeps": false }` | 立即执行一次，不将停用的任务改为启用，也不要求定时表达式；`withDeps` 为 `true` 时，成功后继续触发下游任务 |
| `DELETE /jobs/:id` | — | 删除任务；正在执行的执行不中断，排队中的执行记为 `skipped`，依赖关系同时删除 |

创建和修改任务时 `upstream` 的三种写法：

| 写法 | 含义 |
| --- | --- |
| 不携带，或为 `null` | 创建时按代码中的声明建立连接（仅当任务在代码中声明了上游） |
| 提供编号数组 | 按提供的值配置；与代码中的声明不同时记为在控制台修改过，相同则不视为修改 |
| 空数组 `[]` | 无上游任务 |

`POST /jobs/:id/run` 的限制：任务已停用，或在线的执行器均不再上报该任务时返回 400。

任务详情另含的字段：

| 字段 | 说明 |
| --- | --- |
| `id`、`app`、`enabled` | 任务编号、应用名、是否启用 |
| `missing` | 在线的执行器均不再上报该任务（代码中已删除或应用未启动），不据此删除记录 |
| `fromCode` | 任务来自心跳清单 |
| `changed` | 在控制台修改过的项：上游任务为 `upstream`，触发条件为 `depMode`，其余为设置项的名称；仅任务详情返回，不存在修改过的项时不返回该字段 |
| `upstream` / `downstream` | 上游每项 `{ "jobId", "name", "title", "enabled", "missing" }`，下游每项 `{ "jobId", "name" }` |
| `declaredUpstream` | 代码中声明的上游任务名 |
| `unresolved` | 尚未生效的声明，每项 `{ "name", "reason" }`（`missing` 或 `cycle`） |
| `nextTrigger`、`lastTrigger` | 下一次触发时刻、最近一次触发时刻 |
| `lastStatus`、`lastFinished` | 最近一次执行的状态（未执行过时为空串）、最近一次结束时刻 |
| `created`、`updated` | 创建和更新时刻 |

依赖图：`GET /apps/:app/dependencies`，参数 `app`（必填）。

| 项目 | 说明 |
| --- | --- |
| 结构 | `{ "nodes", "edges" }`，仅包含存在依赖关系的任务 |
| 节点 | `{ "jobId", "name", "title", "enabled", "missing", "cron", "lastStatus", "lastRunId" }` |
| 边 | `{ "from", "to", "mode" }`；`from` 为上游任务编号，`to` 为下游任务编号，`mode` 为下游的触发条件 |
| 未生效的声明 | 同样列出，边带 `pending`：`missing` 为上游未注册，边指向占位节点；`cycle` 为成环 |
| 占位节点 | `unregistered` 为 `true`，`jobId` 为 `unregistered:<任务名>` |

任务相关的规则：

- `id` 为任务编号，正整数，接口中以字符串传递。
- 创建或修改任务时 `upstream` 最多 20 个，须与本任务在同一应用，不可依赖自身，不得形成循环，否则返回 400。
- 与代码声明相同的值不计为控制台修改。

### 执行

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /runs` | `jobId`、`app`、`jobName`、`status`、`trigger`、`from`、`to`、`page`、`pageSize` | 执行记录，按时间倒序；`from`、`to` 限定触发时刻的范围（RFC 3339，含 `from`、不含 `to`），可仅提供其中一个 |
| `GET /stats/runs` | `from`（必填）、`to`、`tzOffset` | 一段时间内的执行统计，按触发时刻计算，重试的每次各计一次；`to` 未提供时为当前时间；`tzOffset` 为时区相对 UTC 偏移的分钟数（东八区为 480），未提供时按 0；单次最长 366 天、一百万次执行，超出时返回 400 |
| `GET /runs/:runId` | — | 一次执行的详情，字段见下 |
| `GET /runs/:runId/logs` | `after`（上一次获取的最后一行的行号，默认 0）、`limit`（默认 500，1–5000） | 日志，按写入顺序；`data` 为 `{ "items": [{ "seq", "at", "level", "message" }], "next" }`：`next` 非 0 表示可能仍有后续，下一次从 `after=next` 继续获取；0 表示已获取完毕 |
| `GET /runs/:runId/log.txt` | — | 该次执行的全部日志，下载为文本文件（非统一响应体） |
| `GET /logs/export` | `GET /runs` 的筛选条件，另加 `from`、`to`（RFC 3339，按触发时刻） | 按条件将执行日志打包为 zip；单次最多 20000 次执行、1000000 行日志，超出时返回 400 |
| `POST /runs/:runId/kill` | 可选 `{ "reason": "任务已无需执行" }` | 终止一次尚未结束的执行：记为 `killed` 并通知执行器；已结束的执行按原值返回 |
| `POST /runs/delete` | `{ "ids": ["执行编号", …] }`，1–500 个 | 删除执行记录及其日志；仅可删除已结束的执行，含未结束的执行时整批不删除，返回 400 |
| `POST /runs/clear` | `{ "app", "jobId", "jobName", "status", "trigger", "from", "to" }`，均可省略 | 按条件删除已结束的执行记录；`data` 为 `{ "deleted", "skipped" }`：删除的条数、因未结束而保留的条数 |

- `log.txt` 的格式：开头是以 `#` 分隔的执行信息，随后每行一条「时刻 级别 内容」，末尾是结果和错误。时刻按该应用的时区书写。
- 导出的 zip 中每次执行一个文本文件，格式同 `log.txt`，位于 `应用/任务名/触发时刻-执行编号.log`。
- zip 的根目录另有一份 `manifest.json`，记录导出时间、条件、执行次数、日志行数。
- `log.txt` 和 `logs/export` 同样需要访问令牌，不可直接在浏览器地址栏打开。须使用带 `Authorization` 的请求下载，再将响应保存为文件。

一次执行的详情：

| 字段 | 说明 |
| --- | --- |
| `id`、`jobId`、`app`、`jobName` | 执行编号、任务编号、应用名、任务名 |
| `attempt` | `0` 表示首次执行，`1`、`2`… 表示第几次重试 |
| `address` | 执行该次执行的实例地址 |
| `trigger`、`status`、`param`、`timeoutSec`、`operator`、`logLines` | 触发方式（见[一次执行的流程](protocol.md#一次执行的流程)）、执行状态、任务参数、超时秒数、手动执行的操作人、日志行数 |
| `triggered`、`started`、`finished` | 触发、开始、结束时刻 |
| `result`、`error` | 结果摘要、失败原因；`killed`、`lost`、`skipped` 的 `error` 为中心填写的原因 |
| `shardIndex` / `shardTotal` | 第几片（从 `0` 起）、本次共分几片；非分片广播的执行不含 `shardTotal` |
| `retryOf` | 仅重试的执行携带，为上一次执行的编号 |
| `depRunId` | 仅依赖触发的执行携带，为上游执行的编号 |
| `merged` | 仅「立即执行」的返回中包含，表示该次触发已并入排队中的执行 |

执行统计（`stats/runs`）的 `data` 为 `{ "total", "byStatus", "avgMs", "maxMs", "timed", "hours", "jobs" }`：

- `hours`：每小时一项，`at` 为该小时的起始时刻，另有 `byStatus`。
- `jobs`：每个任务一行，按次数降序，最多 1000 行。
  含 `jobId`、`app`、`name`、`total`、`success`、`failed`、`running`、`avgMs`、`maxMs`。
- 耗时仅统计有开始和结束时刻的执行，`timed` 为计入的次数。

### 用户与操作日志

| 接口 | 请求体 / 参数 | 说明 |
| --- | --- | --- |
| `GET /users` | `page`、`pageSize`；可选 `keyword`（用户名中包含的关键字） | 分页列出用户，按创建时间升序，每项为用户信息（见「登录」） |
| `GET /users/options`、`GET /users/:id` | — | 前者为全部用户的用户名和启用状态 `[{ "userName", "enabled" }]`，后者按编号获取用户 |
| `POST /users` | `{ "userName", "password", "role", "permissions", "apps" }`，后三项可省 | 新建用户，规则见下；用户名已存在时返回 409 |
| `PUT /users/:id` | 仅携带须修改的项：`password`、`role`、`permissions`、`apps`、`enabled` | 提供密码或停用（`enabled: false`）时，该用户的所有登录失效；仅修改菜单权限和应用权限时无需重新登录，立即生效 |
| `POST /users/:id/password`、`DELETE /users/:id` | 前者 `{ "newPassword" }` | 重置密码并使该用户的所有登录失效；删除用户，其操作日志保留 |

新建用户时各项的默认值：`role` 未提供时为 `user`；`apps` 未提供时为空。
普通用户的 `permissions` 未提供时为默认集合：各页面的查看、任务和执行记录下的全部操作、报表的下载图片和导出数据。

`/users` 下的接口仅管理员可调用，普通用户返回 403。

- 停用、降级或删除最后一个启用的管理员。
- 当前登录的用户停用或删除自己。

部署后首次启动创建的用户为管理员。从旧版本升级时，库中原有的管理员自动保持为管理员。

操作日志：`GET /operation-logs`，按时间倒序。失败的请求同样记录，保留 90 天。0.6.x 的 `GET /audit` 已移除。

| 参数 | 说明 |
| --- | --- |
| `page`、`pageSize` | 分页 |
| `userName`、`module`、`operation`、`status`、`ip` | 均为精确匹配；`status` 为响应码 |
| `keyword` | 在说明和请求的接口中搜索 |
| `from`、`to` | RFC 3339，限定操作时刻，含 `from`、不含 `to` |

操作日志的每条记录：

| 字段 | 说明 |
| --- | --- |
| `id`、`createdAt` | 记录编号、操作时刻 |
| `userId`、`userName`、`ip`、`costMs` | 操作人的编号和用户名、来源地址、耗时（毫秒） |
| `module` | `auth`、`user`、`job`、`run`、`executor`、`alert`、`report` 之一 |
| `operation` | `login`、`password`、`create`、`update`、`delete`、`enable`、`disable`、`run`、`kill`、`download`、`export`、`revert`、`remove`、`cleanup`、`test`、`send` 之一 |
| `description` | 简要说明 |
| `method`、`path`、`params` | 请求方法和路径、请求参数；密码、密钥已在服务端脱敏 |
| `status`、`errorMsg` | 响应码、失败原因 |
| `app` | 操作涉及的应用，不涉及具体应用时为空 |

### 菜单权限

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

- 登录、刷新令牌、修改自身密码、`GET /system/info`、`GET /apps` 登录后即可调用。
- `GET /stats/runs` 具备概览或报表任一页面的「查看」权限即可调用。
- 勾选某一页面的任一菜单权限时，该页面的 `view` 自动一并勾选。
- 新建普通用户时默认的菜单权限不含 `runs:delete`、`alerts:delete`、`report:schedule`。

### 告警

告警设置存储在中心数据库中，整个中心共用一份：通知条件、通知渠道、各渠道的地址和凭据。

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /alerts/settings` | — | 告警设置，结构见下 |
| `PUT /alerts/settings` | 整份设置 | 覆盖保存；签名密钥、邮箱密码留空表示不修改，提交打码后的 Webhook 地址同样视为不修改；设置不合法时返回 400，并说明不合法的项 |
| `POST /alerts/test` | `{ "settings": { … }, "channel": "feishu" }` | 按 `settings` 中的值向 `channel`（`wecom`、`feishu`、`dingtalk`、`email` 之一）发送一条测试消息，不保存；密钥和密码留空时使用库中存储的值；地址、凭据不完整或发送失败时返回 400 |
| `GET /alerts/events` | `page`、`pageSize`；可选 `status`、`kind`、`from`、`to` | 告警记录，按时间倒序，保留 30 天；`status` 为 `pending`、`sent`、`failed`，`kind` 为 `fail`、`recover`、`offline`、`online`；`from`、`to` 为事件发生时刻的范围（RFC 3339，含 `from`、不含 `to`） |
| `POST /alerts/events/delete` | `{ "ids": [1, 2] }`，1–500 个 | 删除指定的告警记录 |
| `POST /alerts/events/clear` | `{ "status", "kind", "from", "to" }`，均可省略 | 按条件删除告警记录，条件含义同 `GET /alerts/events`；`data` 为 `{ "deleted" }` |

告警设置的结构：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `enabled` | bool | 总开关，关闭后不记录告警也不发送通知 |
| `failStreak` | int | 任务连续失败达到该次数后通知：`1` 为首次失败即通知，`0` 为不通知；仍将重试的执行不计入 |
| `executorOffline` | bool | 一个应用的执行器全部离线时通知，恢复在线时再次通知 |
| `silenceMinutes` | int | 同一事件通知后在该分钟数内不重复通知，任务恢复后重新计数 |
| `wecom` / `feishu` / `dingtalk` | object | 群机器人 `{ "enabled", "webhook", "secret", "secretSet" }`；飞书、钉钉可配置签名密钥（`secret`），在机器人启用签名校验时使用 |
| `email` | object | `{ "enabled", "host", "port", "encryption", "user", "password", "passwordSet", "from", "recipients" }` |
| `updatedAt` | string | 最近一次保存的时刻 |

读取设置时，签名密钥和邮箱密码不返回真实值，为空字符串，由 `secretSet`、`passwordSet` 表示库中是否已存储。
Webhook 地址本身即为凭据：管理员可见完整地址，普通用户仅可见打码后的地址（末尾为 `****`）。

Webhook 地址须以固定的前缀开头：

| 渠道 | 前缀 |
| --- | --- |
| 企业微信 | `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=` |
| 飞书 | `https://open.feishu.cn/open-apis/bot/v2/hook/`，国际版 `https://open.larksuite.com/open-apis/bot/v2/hook/` |
| 钉钉 | `https://oapi.dingtalk.com/robot/send?access_token=` |

邮件的 `encryption` 为 `ssl`（通常为 465 端口）、`starttls`（通常为 587）或 `none`。`port` 未提供时按其推导，`from` 未提供时为邮箱登录账号。

告警记录的 `kind` 为 `fail`（任务失败）、`recover`（任务恢复）、`offline`（执行器全部离线）、`online`（恢复在线）。
`status` 为 `pending`（待发送）、`sent`（已发送）、`failed`，`failed` 为重试之后仍发送失败，原因在 `error`，已尝试的次数在 `attempts`。
发送失败的告警按 10 秒、30 秒、1 分钟、5 分钟各重试一次。一小时内最多记录 50 条，超出部分不记录。

### 报表

统计接口为 `GET /stats/runs`（见「执行」）。定时发送的设置存储在中心数据库中，整个中心共用一份。

| 接口 | 参数 | 说明 |
| --- | --- | --- |
| `GET /report/schedule` | — | 定时发送的设置与发送状态，另含 `nextSendAt`（下一次发送时刻，未启用时为空）、`lastSentAt`、`lastError`、`updatedAt` |
| `PUT /report/schedule` | 整份设置 | 整体替换；设置不合法时返回 400；`apps` 中含当前用户无权访问的应用时返回 403 |
| `POST /report/send` | — | 按已保存的设置立即发送一次，不论是否启用；发送失败同样返回 200，原因在 `data.error`；`data` 另含 `subject`、`recipients` |

定时发送的设置：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `enabled` | bool | 是否启用 |
| `frequency` | string | `daily`、`workday`、`weekly`、`monthly`、`hourly` 之一 |
| `hour`、`minute` | int | 发送时刻 |
| `weekday` | int | 1–7，1 为周一 |
| `dayOfMonth` | int | 1–31，当月无该日期时取月末 |
| `everyHours` | int | 1–72，`hourly` 的间隔小时数 |
| `apps` | string[] | 统计的应用范围，为空表示全部应用 |
| `recipients` | string[] | 1–50 个邮箱地址 |
| `timezone` | string | 发送时刻和统计范围的计算时区（IANA 名称） |

统计范围：`daily`、`workday` 为前一天，`weekly` 为上一周（周一至周日），`monthly` 为上个月，`hourly` 为发送时刻前 `everyHours` 小时。
邮件通过告警设置中的邮件渠道（`alerts.settings.email`）发送。

### 指标

- `GET /metrics` 供 Prometheus 抓取，使用 Prometheus 文本格式。无需登录，不在 `/api/v1` 下，与控制台共用同一端口。
- 指标仅包含应用名，不包含任务名。
- 中心多实例部署时，执行次数、告警数等由各进程分别统计，须由 Prometheus 汇总；任务数、排队数等直接查询数据库，各实例的值相同。

| 指标 | 说明 |
| --- | --- |
| `job_center_runs_total{app, status, trigger}` | 已结束的执行次数，按应用、状态、触发方式分组 |
| `job_center_run_duration_seconds{app}` | 单次执行耗时的分布，分位数使用 `histogram_quantile` 计算 |
| `job_center_runs_active{app, status}` | 当前未完成的执行（排队中、执行中） |
| `job_center_runs_overdue{app}` | 创建超过一分钟仍未下发的执行数，持续不为 0 说明执行器处理能力不足 |
| `job_center_jobs{app, state}` | 任务数：`enabled`、`disabled`、`missing`（代码中已删除） |
| `job_center_executors{app, state}` | 执行器实例数：`live`、`offline` |
| `job_center_alerts_total{kind, status}` | 记录的告警数：每记录一条告警计一次 `pending`，发送完成后再计一次最终状态 |
| `job_center_alerts_pending` | 待发送的告警数 |
| `job_center_alerts_failed_last_day` | 最近 24 小时发送失败的告警数 |
| `job_center_scheduler_leader` | 该实例是否为调度主实例（1 表示是），所有实例的值之和应恰好为 1 |
| `job_center_scheduler_last_tick_seconds` | 主实例最近一次调度距今的秒数（非主实例为 0），持续增长说明调度阻塞 |
| `job_center_scheduler_ticks_total{result}` | 调度执行的拍数，按结果（`ok`、`panic`）划分 |
| `job_center_http_requests_total{route, status}` | 已处理的请求数，按路由和状态码类别（2xx、4xx、5xx）分组 |
| `job_center_http_request_duration_seconds{route}` | 请求耗时的分布，按路由 |
| `job_center_db_up` | 获取指标时数据库是否可查询 |
| `job_center_db_connections{state}` | 当前数据库连接数（`in_use`、`idle`） |
| `job_center_build_info` | 版本信息：中心版本、Go 版本、操作系统、架构 |
| `job_center_uptime_seconds` | 运行时长 |
| `go_goroutines`、`go_memstats_alloc_bytes`、`go_memstats_sys_bytes`、`go_gc_runs_total` | Go 运行时指标：协程数、堆上正在使用的字节数、从系统获取的字节数、垃圾回收次数 |

Grafana 面板：仓库提供预置的 [`docs/grafana-dashboard.json`](grafana-dashboard.json)。
在 Grafana 中选择 Dashboards → New → Import 导入，数据源选择 Prometheus。
面板包含每分钟执行次数、成功率、当前未完成的执行、执行耗时（P50 / P95 / P99）、任务数、执行器、告警、调度主实例、请求、进程内存。

### 健康检查

`GET /healthz` 无需登录，不在 `/api/v1` 下，与控制台共用同一端口。

| 情况 | 返回 |
| --- | --- |
| 数据库可连接 | 200 和 `{ "status": "ok" }` |
| 数据库连接失败 | 503 和 `{ "status": "down" }`，原因仅记录在中心日志 |

响应仅含 `status` 一个字段，不是统一的响应体。
镜像的 `HEALTHCHECK` 和 `job-center healthcheck` 子命令均访问该地址，返回 200 时退出码为 0，否则为 1。

## 状态码

| 状态码 | 触发条件 |
| --- | --- |
| 200 | 成功 |
| 400 | 请求内容不合法：JSON 无法解析、缺少必填项、取值超范围、名称或定时表达式不合法 |
| 401 | 未携带令牌、令牌不正确、令牌过期，或使用了错误种类的令牌；执行器接口不接受访问令牌，管理接口不接受执行器令牌；用户被停用后，其原有令牌同样视为无效 |
| 403 | 无权限：普通用户未勾选该菜单权限，或无权查看该应用；非管理员调用 `/users`；已停用的用户登录 |
| 404 | 地址中的编号不存在 |
| 409 | 冲突：已注册的任务仍存在；用户名已被占用；待移除的实例仍在线 |
| 5xx | 中心内部错误，详细信息记录在日志中 |

