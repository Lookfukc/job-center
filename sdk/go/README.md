# job-center Go SDK

将 Go 程序中的函数注册为 [job-center](../../README.md) 的任务。
执行时间、超时时长、重试次数、上游依赖均在代码中声明，启动后上报至调度中心。
到达触发时间后由中心下发执行，SDK 调用对应函数，并将日志和结果上报至中心。
要求 Go 1.21 或更高版本，仅依赖标准库。
SDK 与调度中心是两个模块，单独引入：

## 接入

```sh
go get github.com/Lookfukc/job-center/sdk/go@latest
```

最小可用的程序：

```go
import jobcenter "github.com/Lookfukc/job-center/sdk/go"

func init() {
	jobcenter.MustRegister(jobcenter.Job{Name: "cleanup", Cron: "0 3 * * *", Run: clean})
}

func main() {
	log.Fatal(jobcenter.Run()) // 启动，一般放在 main 的最后一行
}
```

整个程序仅启动一次，此后每新增一个任务仅需增加一段注册代码。
可直接运行的示例见 [example/main.go](example/main.go)，配置见[配置](#配置)。
任务设置随心跳上报至中心，之后可在控制台修改。
修改过的项不再跟随代码中的值，直到在控制台撤销。

| 包级函数 | 说明 |
| --- | --- |
| `MustRegister(job)`、`Register(job)` | 注册任务：`Register` 返回 error，`MustRegister` 出现错误时直接 panic（重名或设置不合法时无需等到启动） |
| `Configure(section)` | 使用程序配置文件中的 `job-center` 配置段配置默认执行器，须在 `main` 开头、早于 `Run` 等启动函数调用；默认执行器创建后调用则返回错误 |
| `Run()`、`Start(ctx)` | 启动并运行至退出：`Run` 自行监听 Ctrl+C、SIGTERM；`Start` 在 ctx 结束后退出，传入程序的主上下文 |
| `Attach(ctx)`、`HTTPHandler()` | `Attach` 启动但不监听端口，使用 `HTTPHandler()` 将 `/run`、`/kill` 等挂载到程序已有 HTTP 服务的根路径下（子路径无法访问） |
| `Jobs()`、`Default()` | 已注册的任务名（按字母顺序）；默认执行器本身（`*Executor`），调用其他方法时使用 |

## 配置

三种方式（配置文件、环境变量、代码）择一使用，同时提供时环境变量优先。
配置文件由程序自身的配置库读取，将 `job-center` 配置段传递给 `Configure`：

```yaml
job-center:
  server: http://job-center:8080
  app: orders
  token: 执行器令牌
```

读取后传递给 `Configure`：

```go
var file struct {
	JobCenter map[string]any `yaml:"job-center"` // 用 TOML 时 tag 写成 toml:"job-center"
}
if err := yaml.Unmarshal(data, &file); err != nil {
	log.Fatal(err)
}
if err := jobcenter.Configure(file.JobCenter); err != nil {
	log.Fatal(err) // 缺少必填项、存在未知配置项或类型错误时返回错误
}
```

使用环境变量时无需调用 `Configure`；使用 viper 时写为 `Configure(viper.Sub("job-center").AllSettings())`。

```sh
export JOB_CENTER_SERVER=http://job-center:8080
export JOB_CENTER_APP=orders
export JOB_CENTER_EXECUTOR_TOKEN=执行器令牌
```

全部配置项如下。
键名与 [Spring Boot Starter](../java/README.md) 一致，不区分大小写、连字符、下划线。
配置文件的键、`Config` 字段与环境变量一一对应；也可自行填充 `Config` 后传递给 `New`。

| 键 | `Config` | 环境变量 | 说明 |
| --- | --- | --- | --- |
| `server` | `Center` | `JOB_CENTER_SERVER` | 调度中心地址，如 `http://job-center:8080`，**必填** |
| `app` | `App` | `JOB_CENTER_APP` | 应用名，同一程序的各实例使用相同的名称，**必填** |
| `token` | `Token` | `JOB_CENTER_EXECUTOR_TOKEN` | 执行器令牌，与中心的 `executor_token` 相同，至少 16 位，**必填** |
| `address`、`port`、`bind` | `Address` | `JOB_CENTER_EXECUTOR_ADDRESS` | 监听地址，默认 `:9700`；也可分别设置 `port`（0–65535，`0` 表示随机端口）和 `bind`（网卡，默认全部），二选一；Linux 上 1024 以下的端口须管理员权限 |
| `advertise` | `Advertise` | `JOB_CENTER_EXECUTOR_ADVERTISE` | 中心回调本程序使用的 host:port，默认按监听地址推断（见下文）；端口取值 1–65535，不可为 `0` |
| `instance-name`、`version` | `Name`、`Version` | `JOB_CENTER_INSTANCE_NAME`、`JOB_CENTER_APP_VERSION` | 实例名与程序版本，均仅用于显示；实例名默认为主机名 |
| `shutdown-timeout` | `ShutdownTimeout` | — | 退出时等待运行中任务的最长时间，默认 10 秒；可写为 `500ms`、`1m30s`、`2h`，纯数字按秒计 |
| `enabled` | — | — | 默认 `true`，为 `false` 时执行器不启动：不连接中心、不监听端口，注册的任务不生效；`Run`、`Start` 仍等待至程序退出后返回 |
| `auto-create` | `AutoCreate` | `JOB_CENTER_AUTO_CREATE` | 执行器上报的任务在中心尚不存在时自动注册，默认 `false`：须在控制台逐个创建 |
| `timezone` | `Timezone` | `JOB_CENTER_TIMEZONE` | 程序的定时表达式所用的时区，如 `Asia/Shanghai`，默认 UTC |
| `retention-days` | `RetentionDays` | `JOB_CENTER_RETENTION_DAYS` | 中心保留该程序执行记录和日志的天数，默认 30，取值 1–3650；`-1` 表示永久保留 |
| `log-level` | `LogLevel` | `JOB_CENTER_LOG_LEVEL` | 任务日志发送到中心的最低级别：`debug`、`info`、`warn`、`error`，低于该级别的日志不记录；默认 `info`，也可写为嵌套结构 `log: { level: debug }` |
| `max-report-size` | `MaxReportSize` | `JOB_CENTER_MAX_REPORT_SIZE` | 单次推送日志、上报结果的请求体上限的数值，默认 `1`；与单位的乘积须在 `64KB`–`16MB`（中心的上限）之间；留空或为 `0` 时使用默认值 |
| `max-report-unit` | `MaxReportUnit` | `JOB_CENTER_MAX_REPORT_UNIT` | `max-report-size` 的单位：`KB` 或 `MB`，不区分大小写，默认 `MB` |

- `auto-create`、`timezone`、`retention-days` 随心跳上报，各实例的取值须相同；`log-level`、`max-report-size`、`max-report-unit` 仅在本程序生效。

中心按 `advertise` 下发执行，该地址必须是**中心可访问**的地址。
未设置时按监听地址推断，规则如下：

| 监听地址 | 推断结果 |
| --- | --- |
| 主机为具体地址，如 `10.0.0.5:9700` | 直接使用 |
| 监听所有网卡，如 `:9700`、`0.0.0.0:9700` | 取本机第一块网卡的 IPv4 地址 |
| 端口为 `0` | 替换为实际监听的端口 |

在容器中或多网卡环境下推断结果可能不正确，表现为控制台「执行器」页显示实例在线，但任务下发后始终未返回结果。
此时将 `advertise`（或环境变量 `JOB_CENTER_EXECUTOR_ADVERTISE`）设置为中心可访问的地址，如容器映射到宿主机的地址。

## 任务

| 字段 | 说明 |
| --- | --- |
| `Name` | 任务名：字母、数字、点、下划线、连字符，1–63 位，点不可连续出现或位于首尾；同一应用内不可重名，**必填** |
| `Run` | 任务方法 `func(ctx context.Context) (result string, err error)`，返回的字符串为执行结果，返回 error 表示本次执行失败，**必填** |
| `Title`、`Description` | 控制台中显示的名称（最多 127 字，为空时显示任务名）与说明（最多 2000 字） |
| `Upstream` | 上游任务名，这些任务执行成功后触发本任务，见[任务依赖](#任务依赖) |
| `DepMode` | 依赖的触发条件：`DepAll` 全部上游成功后方触发（默认）、`DepAny` 任一上游成功即触发 |
| `Cron` | 定时表达式：5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周），也支持 `@every 30s`、`@hourly`、`@daily`；为空则仅可在控制台手动执行；合法性由中心检查，不合法时第一次心跳被拒绝，原因在 SDK 日志中；预设写法见下表 |
| `Param` | 任务参数，执行时按原值传递给任务方法 |
| `Timeout` | 单次执行的最长时长，最多 24 小时；0 表示不限制 |
| `BlockStrategy` | 阻塞策略，见下表；为空时为 `BlockSerial` |
| `RouteStrategy` | 路由策略，见下表；为空时为 `RouteFirst` |
| `RetryCount`、`RetryInterval` | 失败后的重试次数（0–10）与每次重试的间隔（最长 1 小时） |

| 写法 | 含义 |
| --- | --- |
| `CronHourly`、`CronDaily`、`CronWeekly`、`CronMonthly`、`CronYearly` | 依次为每小时整点、每天 0 点、每周一 0 点、每月 1 号 0 点、每年 1 月 1 日 0 点 |
| `Every(10 * time.Minute)` | 每隔 10 分钟；最短 1 秒，不足 1 秒的部分舍去 |
| `Hourly(30)`、`Daily(3, 0)`、`Weekly(time.Friday, 18, 0)`、`Monthly(1, 9, 30)` | 依次为每小时 30 分、每天 3:00、每周五 18:00、每月 1 日 09:30；`Monthly` 指定 31 日时，当月不存在 31 日则不执行 |

| 类别 | 常量 | 值 | 处理方式 |
| --- | --- | --- | --- |
| 阻塞策略（上一次执行未结束时再次到达触发时间） | `BlockSerial` | `serial` | 排队：等待上一次执行完成后再执行（默认） |
| | `BlockDiscard` | `discard` | 丢弃：跳过本次触发 |
| | `BlockCover` | `cover` | 覆盖：终止上一次执行，立即执行本次 |
| | `BlockMerge` | `merge` | 合并：已有等待中的触发时并入该次，按最新一次触发计算 |
| 路由策略（存在多个在线实例时选择执行实例） | `RouteFirst` | `first` | 固定第一个：每次分发至排在最前的实例（默认） |
| | `RouteRound` | `round` | 轮询 |
| | `RouteFailover` | `failover` | 优先分发至最近执行成功的实例；自该次成功后出现失败或失联的实例排在其后 |
| | `RouteShard` | `shard` | 分片广播：每个在线实例各执行一份，各携带一个分片号（见 `Shard`）；单个分片失败时仅重试该分片；实例数变化后，下一次触发重新分片 |

## 任务依赖

```go
// export 执行成功后 report 自动执行一次
jobcenter.MustRegister(jobcenter.Job{Name: "export", Cron: "0 2 * * *", Run: exportOrders})
// DepAny 为任一上游成功即触发；默认 DepAll 为全部上游成功后才触发
jobcenter.MustRegister(jobcenter.Job{Name: "report", Upstream: []string{"export"}, DepMode: jobcenter.DepAny, Run: buildReport})
```

- 上游执行成功后本任务自动执行一次，无需另行配置定时表达式。上游须为同一应用内的任务，按任务名指定，最多 20 个，不可依赖自身，不可形成循环。
- 名称不合法、超过 20 个、重复或依赖自身时，注册返回错误（`MustRegister` 直接 panic）。
- 需要调度中心 0.7.1 及以上：更早的中心忽略声明的依赖，SDK 在日志中警告一次，升级中心后自动生效；上游未注册时声明暂不生效，注册后自动生效。
- 「上游任务」和「触发条件」分别记录是否在控制台修改过：修改过的以控制台为准，未修改的继续跟随代码，在控制台恢复后重新按代码生效。
- 互相成环的声明（A 依赖 B，B 又依赖 A）两侧均不生效，在依赖图上标出原因。

## 任务方法中可获取的信息

| 函数 | 说明 |
| --- | --- |
| `jobcenter.Logger(ctx)` | 将日志写入本次执行的日志器，在控制台的执行详情中可查看；一条记录一行，格式为「内容 键=值」 |
| `jobcenter.Param(ctx)` | 本次执行的参数：代码中声明的，或在控制台设置、手动执行时传入的 |
| `jobcenter.Attempt(ctx)` | 执行序号：0 表示首次执行，1、2… 表示第几次重试 |
| `jobcenter.RunID(ctx)` | 本次执行在中心的编号，在控制台中按该编号查找执行记录和日志 |
| `jobcenter.JobName(ctx)` | 本次执行所属的任务名 |
| `jobcenter.Shard(ctx)` | 分片序号：`index, total := jobcenter.Shard(ctx)`，index 从 0 起，total 为分片总数；非分片执行返回 `0, 0`；任务按 `i%total == index` 拆分数据，每个实例仅处理所属分片的数据 |

## SDK 的行为

- 心跳：启动时上报第一次（附带任务清单），之后按中心建议的间隔上报（默认 30 秒，上下浮动一成）；上报失败时每 10 秒重试。
  实例超过三个间隔未上报，中心将其视为离线，不再向其下发执行。
- 执行：中心下发执行后 SDK 立即应答，任务在新的协程中运行；同一执行重复送达不会运行两次。
- 日志：每 2 秒或缓存满 64 行推送一次；单行最多 8 KB，单次执行最多 20000 行，超出部分不再记录；结果最多 64 KB，失败原因最多 4 KB。
  单次请求的体积上限默认为 1 MB，超出部分分批推送；中心暂时无法连接时先保留在内存中重试，最多 1 小时。
- 超时、终止与 panic：到达 `Timeout` 后取消 ctx，按失败上报至中心（原因注明超时）。
  控制台手动终止或阻塞策略「覆盖」时，中心发送 `/kill`，SDK 取消该执行的 ctx。
  任务方法 panic 时本次执行记为失败，堆栈写入执行日志，程序不会崩溃。
- 退出：不再接收新任务，等待运行中的任务结束（最多 `ShutdownTimeout`）；未结束的任务按失败上报至中心，中心按任务的重试设置处理。
- 执行器自身的接口均须携带令牌（请求头 `X-Job-Center-Token`）；另有无需令牌的 `GET /healthz`，供容器健康检查使用。
- 任务方法须传递 ctx：等待操作须关联至 ctx（如 `<-ctx.Done()`），否则无法终止，将持续运行至方法返回。
- 任务方法须幂等：中心未收到应答时可能重新下发同一次执行，重试同样从头开始执行。

## 测试

在 `sdk/go` 目录下执行，仓库根目录对应 `make sdk-test`、`make sdk-e2e`、`make sdk-vet`：

- 单元测试（使用模拟的中心）：`go test ./...`
- 端到端测试（编译并启动仓库根目录的调度中心，SDK 连接后完整执行一次）：`go test -tags e2e -count=1 ./...`
