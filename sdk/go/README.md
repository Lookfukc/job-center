# job-center Go SDK

将 Go 程序中的函数注册为 [job-center](../../docs/protocol.md) 的任务。执行时间、超时时长、重试次数均在代码中声明，
启动后上报给调度中心；到达触发时间后由中心下发执行，SDK 调用对应函数，并将日志和结果上报给中心。

- 要求 Go 1.21 或更高版本，仅依赖标准库。
- SDK 与调度中心是两个模块，单独引入：

```sh
go get github.com/Lookfukc/job-center/sdk/go@latest
```

## 接入

可直接运行的示例见 [example/main.go](example/main.go)。整个程序只启动一次，此后每新增一个任务只需增加一段注册代码：

```go
import jobcenter "github.com/Lookfukc/job-center/sdk/go"

func main() {
	log.Fatal(jobcenter.Run()) // 启动，一般放在 main 的最后一行
}

// 注册任务：任务设置声明在代码中。可集中定义在一个文件中，也可分散到各自的业务包。
func init() {
	jobcenter.MustRegister(jobcenter.Job{
		Name:    "cleanup",
		Title:   "清理临时文件",
		Cron:    "0 3 * * *",
		Param:   "/tmp/app",
		Timeout: 10 * time.Minute,
		Run: func(ctx context.Context) (string, error) {
			jobcenter.Logger(ctx).Info("开始清理", "目录", jobcenter.Param(ctx)) // 日志在控制台中可查看
			n, err := clean(ctx, jobcenter.Param(ctx))
			if err != nil {
				return "", err // 返回 error 表示本次执行失败
			}
			return fmt.Sprintf("删了 %d 个文件", n), nil // 返回的字符串为执行结果
		},
	})
}
```

中心地址、应用名、令牌写在程序自身的配置文件中（`job-center` 配置段，支持 YAML、TOML），或通过环境变量提供（见[配置](#配置)）。
执行器在 `Run` 首次运行时创建，此前注册的任务在创建时一并注册。重名或设置不合法时 `MustRegister` 立即 panic，无需等到启动。

包级函数如下：

| 函数 | 说明 |
| --- | --- |
| `MustRegister(job)`、`Register(job)` | 注册任务。`Register` 返回 error，`MustRegister` 出错时直接 panic |
| `Configure(section)` | 用程序配置文件中 `job-center` 配置段配置默认执行器。在 `main` 开头调用，见[配置](#配置) |
| `Run()` | 启动并运行至程序退出。自行监听 Ctrl+C、SIGTERM |
| `Start(ctx)` | 启动，ctx 结束后退出。传入程序的主上下文 |
| `Attach(ctx)` | 启动但不监听端口，接口通过 `HTTPHandler()` 挂载到程序已有的 HTTP 服务上 |
| `HTTPHandler()` | 默认执行器的 `http.Handler`，供 `Attach` 使用 |
| `Jobs()` | 已注册的任务名，按字母顺序排列 |
| `Default()` | 默认执行器本身（`*Executor`），调用其其他方法时使用 |

需要自行管理配置时（如在测试中替换中心地址），使用 `New` 创建执行器，再调用其方法。
两种方式择一使用，不应混用：包级函数操作的是 SDK 自身持有的那一个执行器，与 `New` 创建的执行器不是同一个。

```go
exe, err := jobcenter.New(jobcenter.ConfigFromEnv()) // 配置：中心地址、应用名称、执行器令牌
if err != nil {
	log.Fatal(err)
}

exe.MustRegister(jobcenter.Job{Name: "cleanup", Run: cleanup})

log.Fatal(exe.Run())
```

任务设置随心跳上报给中心。之后可在控制台修改，修改过的项不再跟随代码中的值，直到在控制台撤销。

挂载到自有路由时，三个接口须挂载在**根路径**下。中心只识别 `host:port`，且回调该地址的根路径：

```go
h := jobcenter.HTTPHandler()
mux.Handle("/run", h)  // 下发执行：POST /run
mux.Handle("/kill", h) // 终止执行：POST /kill
mux.Handle("/run/", h) // 查状态：GET /run/<runId>/status
go func() { _ = jobcenter.Attach(ctx) }()
```

- 挂载到子路径下（如 `/job-center/run`）时中心无法访问。
- `GET /healthz` 不在其中：需要容器健康检查时自行挂载，不需要暴露时无需挂载。
- 业务自身已有同名的 `/run`、`/kill` 时，Go 1.22 起可写成 `"POST /run"`、`"POST /kill"`、`"GET /run/{runId}/status"`，仅占用这几个接口。
- 此时 `Address` 不监听，仅用于计算上报给中心的地址。

## 配置

三种方式择一使用（同时提供时环境变量优先）：

| 方式 | 适用场景 |
| --- | --- |
| 配置文件：在程序自身的配置文件中写 `job-center` 配置段，在 `main` 中交给 `Configure` | 配置已在文件中的程序。支持 YAML、TOML、JSON |
| 环境变量：`JOB_CENTER_SERVER` 等 | 容器、CI 环境、临时验证 |
| 代码：自行填充 `jobcenter.Config`，交给 `New` | 在测试中替换中心地址，或配置存放在配置中心等服务中 |

### 写在配置文件里

程序使用自身的配置库读取文件，SDK 不读取文件，也不依赖任何配置库。读取后，将 `job-center` 配置段（一个「键 → 值」的表，即 `map[string]any`）交给 `jobcenter.Configure`：

```yaml
# config.yaml
job-center:
  server: http://job-center:8080
  app: orders
  token: 执行器令牌
```

```go
package main

import (
	"log"
	"os"

	"gopkg.in/yaml.v3"

	jobcenter "github.com/Lookfukc/job-center/sdk/go"
)

func main() {
	var file struct {
		JobCenter map[string]any `yaml:"job-center"`
	}
	data, err := os.ReadFile("config.yaml")
	if err != nil {
		log.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		log.Fatal(err)
	}
	if err := jobcenter.Configure(file.JobCenter); err != nil {
		log.Fatal(err) // 缺少必填项、存在未知配置项或类型错误时，此处返回错误
	}

	log.Fatal(jobcenter.Run())
}
```

TOML 的写法相同，仅解析库和 tag 不同：

```toml
# config.toml
[job-center]
server = "http://job-center:8080"
app    = "orders"
token  = "执行器令牌"
```

```go
var file struct {
	JobCenter map[string]any `toml:"job-center"`
}
toml.Unmarshal(data, &file) // github.com/BurntSushi/toml、github.com/pelletier/go-toml/v2 都可以

jobcenter.Configure(file.JobCenter)
```

使用 viper 时，写为 `jobcenter.Configure(viper.Sub("job-center").AllSettings())`。

- 在 `main` 开头调用 `Configure`，须早于 `Run`、`Start`、`Attach`、`HTTPHandler`；默认执行器创建后再调用不生效，返回错误。
- 注册任务无需等待配置：`Register`、`MustRegister` 可放在 `init` 中。
- 键名不区分大小写、连字符、下划线：`instance-name`、`instance_name`、`instanceName` 视为同一项。
- 使用 `New` 自行创建执行器时：`cfg, err := jobcenter.ConfigFromMap(file.JobCenter)`，再 `jobcenter.New(cfg)`。

可用的键与 [Spring Boot Starter](../java/README.md) 的配置项一致：

| 键 | 说明 |
| --- | --- |
| `server` | 调度中心地址，如 `http://job-center:8080`。**必填** |
| `app` | 应用名。同一程序的各实例使用相同的名称。**必填** |
| `token` | 执行器令牌，与中心的 `executor_token` 相同，至少 16 位。**必填** |
| `address` | 监听地址，默认 `:9700` |
| `port`、`bind` | 监听地址的另一种写法：`port` 为端口（0–65535，默认 9700，`0` 表示由系统分配空闲端口；1024 以下的端口在 Linux 上须有管理员权限才能监听），`bind` 为监听的网卡（默认全部）。与 `address` 只能使用一种 |
| `advertise` | 中心回调本程序使用的 host:port，默认按监听地址推断（见下文）。端口取值 1–65535，不能为 `0` |
| `instance-name` | 实例名，仅用于显示。默认为主机名 |
| `version` | 程序版本，仅用于显示 |
| `shutdown-timeout` | 退出时等待运行中任务的最长时间。默认 10 秒；可写 `500ms`、`1m30s`、`2h`，纯数字按秒计 |
| `enabled` | 默认 `true`。为 `false` 时执行器不启动：不连接中心、不监听端口，注册的任务不生效；`Run`、`Start` 仍等待至程序退出后返回。适用于本地开发、测试等无需连接中心的场景 |
| `auto-create` | 执行器上报的任务在中心尚不存在时自动注册。默认 `false`：须在控制台逐个创建 |
| `timezone` | 程序的定时表达式所用的时区，如 `Asia/Shanghai`。默认 UTC |
| `retention-days` | 中心保留该程序执行记录和日志的天数，默认 30，取值 1–3650；`-1` 表示永久保留 |
| `log-level` | 任务日志上报到中心的最低级别：`debug`、`info`、`warn`、`error` 及更高的级别。默认 `info`。也可嵌套一层写为 `log: { level: debug }` |

最后四项是程序在调度中心侧的设置，随心跳上报给中心，可在控制台的「执行器」页查看。
同一程序的各实例须配置为相同的值：中心以最后收到的一次心跳为准。

### 使用环境变量

`ConfigFromEnv()` 读取以下环境变量；也可自行填充 `Config`，两者一一对应：

| `Config` | 环境变量 | 说明 |
| --- | --- | --- |
| `Center` | `JOB_CENTER_SERVER` | 调度中心地址，如 `http://job-center:8080`。**必填** |
| `App` | `JOB_CENTER_APP` | 应用名。同一程序的各实例使用相同的名称。**必填** |
| `Token` | `JOB_CENTER_EXECUTOR_TOKEN` | 执行器令牌，与中心的 `executor_token` 相同，至少 16 位。**必填** |
| `Address` | `JOB_CENTER_EXECUTOR_ADDRESS` | 监听地址，默认 `:9700`。端口取值 0–65535，`0` 表示由系统分配空闲端口；1024 以下的端口在 Linux 上须有管理员权限才能监听 |
| `Advertise` | `JOB_CENTER_EXECUTOR_ADVERTISE` | 中心回调本程序使用的 host:port，默认按 `Address` 推断（见下文）。端口取值 1–65535，不能为 `0` |
| `Name` | `JOB_CENTER_INSTANCE_NAME` | 实例名，仅用于显示。默认为主机名 |
| `Version` | `JOB_CENTER_APP_VERSION` | 程序版本，仅用于显示 |
| `ShutdownTimeout` | — | 退出时等待运行中任务的最长时间。默认 10 秒 |
| `Logger` | — | SDK 自身的日志器。默认 `slog.Default()` |
| `AutoCreate` | `JOB_CENTER_AUTO_CREATE` | 执行器上报的任务在中心尚不存在时自动注册。默认 `false` |
| `Timezone` | `JOB_CENTER_TIMEZONE` | 程序的定时表达式所用的时区。默认 UTC |
| `RetentionDays` | `JOB_CENTER_RETENTION_DAYS` | 中心保留该程序执行记录和日志的天数。默认 30；`-1` 表示永久保留 |
| `LogLevel` | `JOB_CENTER_LOG_LEVEL` | 任务日志上报到中心的最低级别。默认 `info` |

后四项与配置文件中的 `auto-create`、`timezone`、`retention-days`、`log-level` 为同一组设置，含义见上表。

### 上报给中心的地址

中心按 `Advertise` 下发执行，该地址必须是**中心可访问**的地址。未设置时按以下规则推断：

- `Address` 的主机为具体地址（`10.0.0.5:9700`）：直接使用。
- `Address` 监听所有网卡（`:9700`、`0.0.0.0:9700`）：取本机第一块网卡上的 IPv4 地址。
- 端口为 `0`：监听后替换为实际端口。

在容器中或机器有多块网卡时，推断结果可能不正确：表现为控制台「执行器」页上实例在线，但任务下发后始终没有结果。
此时将 `advertise`（配置文件）或 `JOB_CENTER_EXECUTOR_ADVERTISE`（环境变量）明确设置为中心可访问的地址（容器映射到宿主机的地址，或 `host.docker.internal:端口`）。

## 任务

```go
jobcenter.Job{
	Name:          "sync-orders",   // 字母、数字、点、下划线、连字符，1–63 位；同一应用内不可重名
	Run:           syncOrders,      // func(ctx context.Context) (result string, err error)，必填
	Title:         "同步订单",       // 控制台中显示的名称，最多 127 字；为空时显示任务名
	Description:   "每小时从上游拉一次", // 说明，最多 2000 字
	Cron:          "0 * * * *",     // 5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周），也认 @every 30s、@hourly、@daily
	Param:         "",              // 任务参数，执行时按原值传递给任务方法
	Timeout:       5 * time.Minute, // 单次执行的最长时长，最多 24 小时；0 表示不限制
	BlockStrategy: jobcenter.BlockSerial,
	RouteStrategy: jobcenter.RouteFirst,
	RetryCount:    3,               // 失败后重试几次，0–10
	RetryInterval: time.Minute,     // 每次重试的间隔，最长 1 小时
}
```

`Cron` 为空表示不按定时触发，仅支持在控制台手动执行。

`Cron` 也可使用预设写法，得到相同的字符串：

```go
Cron: jobcenter.CronDaily,                  // 时刻固定的几种：CronHourly 每小时整点、CronDaily 每天 0 点、
                                            // CronWeekly 每周一 0 点、CronMonthly 每月 1 号 0 点、CronYearly 每年 1 月 1 日 0 点
Cron: jobcenter.Every(10 * time.Minute),    // 每隔 10 分钟。最短 1 秒，不足 1 秒的部分舍去
Cron: jobcenter.Hourly(30),                 // 每小时 30 分
Cron: jobcenter.Daily(3, 0),                // 每天 3:00
Cron: jobcenter.Weekly(time.Friday, 18, 0), // 每周五 18:00
Cron: jobcenter.Monthly(1, 9, 30),          // 每月 1 日 09:30；指定 31 日时，当月没有 31 日则不执行
```

传入的数值超出范围（如小时为 24）时直接 panic，并指出具体项：这些值固定在代码中，出错即程序编写错误。

**阻塞策略**（上一次执行未结束时又到下一次触发时间）：

| 常量 | 值 | 处理方式 |
| --- | --- | --- |
| `BlockSerial` | `serial` | 排队：等待上一次执行完成后再执行（默认） |
| `BlockDiscard` | `discard` | 丢弃：跳过本次触发 |
| `BlockCover` | `cover` | 覆盖：终止上一次执行，立即执行本次 |
| `BlockMerge` | `merge` | 合并：最多保留一次等待中的触发。已有一次等待中时，新的触发不另行排队，而是并入该次，按最新一次计算（触发时间、参数、操作人均取最新一次触发）。适用于「执行一次即处理全部积压」的任务：连续触发三次，最终只多执行一次 |

**路由策略**（同一应用有多个在线实例时选择执行任务的实例）：

| 常量 | 值 | 处理方式 |
| --- | --- | --- |
| `RouteFirst` | `first` | 固定第一个：每次分发给排在最前的实例（默认） |
| `RouteRound` | `round` | 轮询 |
| `RouteFailover` | `failover` | 优先分发给最近执行成功的实例；自该次成功后失败过或失联的实例排在其后 |
| `RouteShard` | `shard` | 分片广播：每次触发时，上报了该任务的每个在线实例各执行一份，各带一个分片号（见 `Shard`）。适用于将大批数据分配给多个实例并行处理 |

分片广播的每次执行在控制台中是一条普通的执行记录，各自记录日志和结果；其中一片失败只重试该片，分片号不变。
实例上线、下线后，下一次触发按当时的实例数重新分片。

定时表达式是否合法由中心检查：不合法时第一次心跳被拒绝，原因记录在 SDK 的日志中，任务不会注册。

## 任务方法中可获取的信息

| 函数 | 说明 |
| --- | --- |
| `jobcenter.Logger(ctx)` | 返回将日志写入本次执行的日志器，在控制台的执行详情中可查看。一条记录一行，格式为「内容 键=值」 |
| `jobcenter.Param(ctx)` | 本次执行的参数：代码中声明的，或在控制台设置、手动执行时传入的 |
| `jobcenter.Attempt(ctx)` | 第几次执行：0 表示首次执行，1、2… 表示第几次重试 |
| `jobcenter.RunID(ctx)` | 本次执行在中心的编号，在控制台中按该编号查找执行记录和日志 |
| `jobcenter.JobName(ctx)` | 本次执行所属的任务名 |
| `jobcenter.Shard(ctx)` | 分片广播中的分片序号：`index, total := jobcenter.Shard(ctx)`，index 从 0 起，total 为本次分片总数。非分片广播的执行返回 `0, 0` |

分片广播的任务按分片号拆分数据，每个实例只处理属于自己分片的部分：

```go
jobcenter.MustRegister(jobcenter.Job{
	Name:          "rebuild-index",
	Title:         "重建索引",
	RouteStrategy: jobcenter.RouteShard,
	Run: func(ctx context.Context) (string, error) {
		index, total := jobcenter.Shard(ctx)
		jobcenter.Logger(ctx).Info("处理本实例的分片", "分片", fmt.Sprintf("%d/%d", index, total))

		ids, err := allIDs(ctx)
		if err != nil {
			return "", err
		}
		n := 0
		for i, id := range ids {
			if i%total != index {
				continue // 其他实例的分片
			}
			if err := ctx.Err(); err != nil {
				return "", err // 执行已终止
			}
			if err := rebuild(ctx, id); err != nil {
				return "", fmt.Errorf("重建 %s: %w", id, err)
			}
			n++
		}
		return fmt.Sprintf("重建了 %d 条", n), nil
	},
})
```

只有一个实例在线时，该实例分到唯一的分片（`0/1`），处理整批数据。

ctx 传递给下一层后，下一层使用同一个 ctx 获取到的是同一个日志器和参数。在任务之外调用它们不报错：日志器为 `slog.Default()`，参数为空串。

## SDK 的行为

- **心跳**：启动时上报第一次（附带任务清单），之后按中心建议的间隔上报（默认 30 秒，上下浮动一成，避免多个执行器同时上报）。
  上报失败时每 10 秒重试。实例超过三个间隔未上报，中心将其视为离线，不再向其下发执行。
- **执行**：中心下发执行后，SDK 立即应答，任务在新的协程中运行。同一执行重复送达不会运行两次。
- **日志**：执行过程中每 2 秒或缓存满 64 行推送一次给中心；单行最多 8 KB，单次执行最多 20000 行，超出的部分不再记录。
  结果最多 64 KB，失败原因最多 4 KB。
- **超时**：到达 `Timeout` 后取消 ctx，按失败上报给中心（原因注明超时）。
- **终止**：在控制台手动终止、或阻塞策略「覆盖」需要终止上一次执行时，中心发送 `/kill`，SDK 取消该执行的 ctx。
- **panic**：任务方法 panic 时本次执行记为失败，堆栈写入执行日志，程序不会崩溃。
- **中心暂时无法连接**：日志和结果先保留在内存中，退避重试，最多重试 1 小时。
- **退出**：不再接收新任务，等待运行中的任务结束（最多 `ShutdownTimeout`）。未结束的按失败上报给中心，原因注明执行器关闭，
  中心按任务的重试设置处理。

以下两项须自行处理：

1. **传递 ctx**。等待操作须关联到 ctx（`<-ctx.Done()`、带 ctx 的 IO、`select` 中保留一个 `ctx.Done()` 分支），终止和超时才能立即生效。
   不响应 ctx 的任务无法终止，会一直运行到方法返回。
2. **任务方法须幂等**。中心未收到应答时可能重新下发同一次执行；重试也是从头重新执行。

执行器自身的接口均须携带令牌（请求头 `X-Job-Center-Token`），中心无法连接 SDK 时可用于排查。另有无需令牌的 `GET /healthz`，
供容器健康检查使用。

## 测试

```sh
cd sdk/go
go test ./...                  # 单元测试：使用模拟的中心
go test -tags e2e -count=1 ./... # 端到端测试：编译并启动仓库根目录的调度中心，SDK 连接后完整执行一次
```

在仓库根目录执行 make：`make sdk-test`、`make sdk-e2e`、`make sdk-vet`。
