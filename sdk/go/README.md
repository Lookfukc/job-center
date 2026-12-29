# job-center Go SDK

把 Go 程序里的函数登记成 [job-center](../../docs/protocol.md) 的任务。什么时候跑、多久算超时、失败了重试几次，都写在代码里，
启动后报给调度中心；中心到了点把执行发过来，SDK 调你的函数，再把日志和结果送回去。

- 要 Go 1.21 或更新，只依赖标准库。
- 它和调度中心是两个模块，单独引入：

```sh
go get github.com/Lookfukc/job-center/sdk/go@latest
```

## 接入

能直接跑的例子在 [example/main.go](example/main.go)。整个程序只启动一次，之后每加一个任务就是多一段登记：

```go
import jobcenter "github.com/Lookfukc/job-center/sdk/go"

func main() {
	log.Fatal(jobcenter.Run()) // 启动，一般放在 main 的最后一行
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

中心地址、应用名、令牌写在程序自己的配置文件里（`job-center` 这一段，YAML、TOML 都行），或者用环境变量给（见[配置](#配置)）。执行器在 `Run` 第一次运行时才建，在那之前登记的任务到时一并登记上。
重名、设置不合法在 `MustRegister` 那一行就 panic，不用等到启动。

包级函数一共这几个：

| 函数 | 说明 |
| --- | --- |
| `MustRegister(job)`、`Register(job)` | 登记任务。`Register` 返回 error，`MustRegister` 出错直接 panic |
| `Configure(section)` | 用程序配置文件里 `job-center` 那一段配置默认执行器。放在 `main` 的开头，见[配置](#配置) |
| `Run()` | 启动，一直跑到程序退出。自己听 Ctrl+C、SIGTERM |
| `Start(ctx)` | 启动，ctx 结束它就退出。传程序的主上下文 |
| `Attach(ctx)` | 启动但不监听端口，接口用 `HTTPHandler()` 挂到程序已有的 HTTP 服务上 |
| `HTTPHandler()` | 默认执行器的 `http.Handler`，给 `Attach` 用 |
| `Jobs()` | 已登记的任务名，按字母顺序 |
| `Default()` | 默认执行器本身（`*Executor`），要调它的其它方法时用 |

想自己管配置（比如在测试里换掉中心地址），就用 `New` 建一个执行器，再用它的方法。
两种写法选一种，不要混用：包级函数管的是 SDK 自己持有的那一个执行器，`New` 出来的和它不是同一个。

```go
exe, err := jobcenter.New(jobcenter.ConfigFromEnv()) // 配置：中心在哪、我是谁、令牌
if err != nil {
	log.Fatal(err)
}

exe.MustRegister(jobcenter.Job{Name: "cleanup", Run: cleanup})

log.Fatal(exe.Run())
```

任务设置随心跳报给中心。之后在中心的页面上可以改，改过的项不再跟代码走，直到在页面上撤掉。

挂到自己的路由上时，三个接口要挂在**根路径**下。中心只认 `host:port`，回调的也是这个地址的根路径：

```go
h := jobcenter.HTTPHandler()
mux.Handle("/run", h)  // 下发执行：POST /run
mux.Handle("/kill", h) // 终止执行：POST /kill
mux.Handle("/run/", h) // 查状态：GET /run/<runId>/status
go func() { _ = jobcenter.Attach(ctx) }()
```

- 挂到子路径下面（比如 `/job-center/run`）中心找不到。
- `GET /healthz` 不在其中：需要给容器做健康检查的话自己再挂一个，不想暴露就不用挂。
- 业务自己有同名的 `/run`、`/kill` 时，Go 1.22 起可以写成 `"POST /run"`、`"POST /kill"`、`"GET /run/{runId}/status"`，只占这几个接口。
- 这时 `Address` 不监听，只用来算报给中心的地址。

## 配置

三种给法，选一种就行（都给了的地方环境变量优先）：

| 给法 | 适合 |
| --- | --- |
| 配置文件：程序自己的配置文件里写一段 `job-center`，`main` 里交给 `Configure` | 配置本来就在文件里的程序。YAML、TOML、JSON 都行 |
| 环境变量：`JOB_CENTER_SERVER` 这些 | 容器里跑、CI 里跑、临时试一下 |
| 代码：自己填 `jobcenter.Config`，交给 `New` | 测试里换掉中心地址，或者配置放在配置中心这类地方 |

### 写在配置文件里

程序用自己的配置库读文件，SDK 不读文件，也不带任何配置库的依赖。读进来之后，把 `job-center` 那一段（一个「键 → 值」的表，也就是 `map[string]any`）交给 `jobcenter.Configure`：

```yaml
# config.yaml
job-center:
  server: http://job-center:8080
  app: orders
  token: 执行器接入令牌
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
		log.Fatal(err) // 缺项、有不认识的键、值的类型不对，都在这一行报出来
	}

	log.Fatal(jobcenter.Run())
}
```

TOML 是同一个样子，只是解析库和 tag 不同：

```toml
# config.toml
[job-center]
server = "http://job-center:8080"
app    = "orders"
token  = "执行器接入令牌"
```

```go
var file struct {
	JobCenter map[string]any `toml:"job-center"`
}
toml.Unmarshal(data, &file) // github.com/BurntSushi/toml、github.com/pelletier/go-toml/v2 都可以

jobcenter.Configure(file.JobCenter)
```

用 viper 的话，`jobcenter.Configure(viper.Sub("job-center").AllSettings())`。

- `Configure` 放在 `main` 的开头，在 `Run`、`Start`、`Attach`、`HTTPHandler` 之前调用；默认执行器建好之后再调不起作用，会返回错误。
- 登记任务不用等配置：`Register`、`MustRegister` 可以放在 `init` 里。
- 键名里大小写、连字符、下划线随便写：`instance-name`、`instance_name`、`instanceName` 是同一项。
- 用 `New` 自己建执行器的写法：`cfg, err := jobcenter.ConfigFromMap(file.JobCenter)`，再 `jobcenter.New(cfg)`。

可用的键，和 [Spring Boot Starter](../java/README.md) 的配置项一致：

| 键 | 说明 |
| --- | --- |
| `server` | 调度中心地址，如 `http://job-center:8080`。**必填** |
| `app` | 应用名。同一个程序的几个实例用同一个名字。**必填** |
| `token` | 执行器接入令牌，和中心的 `executor_token` 是同一个值，至少 16 位。**必填** |
| `address` | 监听地址，默认 `:9700` |
| `port`、`bind` | 监听地址的另一种写法：`port` 是端口（0–65535，默认 9700，写 `0` 表示随便挑一个空闲的；1024 以下的端口在 Linux 上要用管理员权限才能监听），`bind` 是只监听哪块网卡（默认全部）。和 `address` 只能写一种 |
| `advertise` | 中心回调本程序用的 host:port，默认按监听地址推断（见下面）。端口写 1–65535，不能写 `0` |
| `instance-name` | 实例名，只用来显示。默认主机名 |
| `version` | 程序版本，只用来显示 |
| `shutdown-timeout` | 退出时最多等正在跑的任务多久。默认 10 秒；写成 `500ms`、`1m30s`、`2h`，只写数字按秒算 |
| `enabled` | 默认 `true`。写 `false` 时执行器不启动：不连中心、不监听端口，登记的任务不生效；`Run`、`Start` 照样等到程序退出再返回。本地开发、测试不想连中心时用 |
| `auto-create` | 执行器上报了、中心里还没有档案的任务自动建档。默认 `false`：在页面上逐个点「创建」 |
| `timezone` | 这个程序的定时表达式按哪个时区算，如 `Asia/Shanghai`。默认 UTC |
| `retention-days` | 中心给这个程序的执行记录和日志留多少天，默认 30，1–3650；写 `-1` 一直留着 |
| `log-level` | 任务执行时的日志报哪些级别到中心：`debug`、`info`、`warn`、`error` 及更严重的。默认 `info`。也可以分一层写：`log: { level: debug }` |

最后四项是这个程序在调度中心那边的设置，随心跳报给中心，在中心的「执行器」页上看得到。
同一个程序的几个实例要写成一样的值：中心按最后收到的那次心跳算。

### 用环境变量

`ConfigFromEnv()` 读这些环境变量；也可以自己填 `Config`，两者一一对应：

| `Config` | 环境变量 | 说明 |
| --- | --- | --- |
| `Center` | `JOB_CENTER_SERVER` | 调度中心地址，如 `http://job-center:8080`。**必填** |
| `App` | `JOB_CENTER_APP` | 应用名。同一个程序的几个实例用同一个名字。**必填** |
| `Token` | `JOB_CENTER_EXECUTOR_TOKEN` | 执行器接入令牌，和中心的 `executor_token` 是同一个值，至少 16 位。**必填** |
| `Address` | `JOB_CENTER_EXECUTOR_ADDRESS` | 监听地址，默认 `:9700`。端口写 0–65535，`0` 表示随便挑一个空闲的；1024 以下的端口在 Linux 上要用管理员权限才能监听 |
| `Advertise` | `JOB_CENTER_EXECUTOR_ADVERTISE` | 中心回调本程序用的 host:port，默认按 `Address` 推断（见下面）。端口写 1–65535，不能写 `0` |
| `Name` | `JOB_CENTER_INSTANCE_NAME` | 实例名，只用来显示。默认主机名 |
| `Version` | `JOB_CENTER_APP_VERSION` | 程序版本，只用来显示 |
| `ShutdownTimeout` | — | 退出时最多等正在跑的任务多久。默认 10 秒 |
| `Logger` | — | SDK 自己的日志器。默认 `slog.Default()` |
| `AutoCreate` | `JOB_CENTER_AUTO_CREATE` | 执行器上报了、中心里还没有档案的任务自动建档。默认 `false` |
| `Timezone` | `JOB_CENTER_TIMEZONE` | 这个程序的定时表达式按哪个时区算。默认 UTC |
| `RetentionDays` | `JOB_CENTER_RETENTION_DAYS` | 中心给这个程序的执行记录和日志留多少天。默认 30；`-1` 一直留着 |
| `LogLevel` | `JOB_CENTER_LOG_LEVEL` | 任务执行时的日志报哪些级别到中心。默认 `info` |

后四项和配置文件里的 `auto-create`、`timezone`、`retention-days`、`log-level` 是同一批设置，含义见上面的表。

### 报给中心的地址

中心按 `Advertise` 把执行发过来，它必须是**中心能访问到**的地址。没写时这样推断：

- `Address` 的主机是具体地址（`10.0.0.5:9700`）：就用它。
- `Address` 监听所有网卡（`:9700`、`0.0.0.0:9700`）：取本机第一块网卡上的 IPv4 地址。
- 端口写 `0`：监听之后换成实际的端口。

容器里、或者机器上有好几块网卡时推断可能不对：表现是中心的「执行器」页面上实例在线，任务下发后却一直没结果。
这时把 `advertise`（配置文件）或者 `JOB_CENTER_EXECUTOR_ADVERTISE`（环境变量）明确写成中心看得见的地址（容器映射到宿主机的地址，或者 `host.docker.internal:端口`）。

## 任务

```go
jobcenter.Job{
	Name:          "sync-orders",   // 字母、数字、点、下划线、连字符，1–63 位；同一个应用里不能重名
	Run:           syncOrders,      // func(ctx context.Context) (result string, err error)，必填
	Title:         "同步订单",       // 页面上显示的名字，最多 127 字；空则显示任务名
	Description:   "每小时从上游拉一次", // 说明，最多 2000 字
	Cron:          "0 * * * *",     // 5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周），也认 @every 30s、@hourly、@daily
	Param:         "",              // 任务参数，执行时原样交给任务方法
	Timeout:       5 * time.Minute, // 单次执行的最长时长，最多 24 小时；0 是不限制
	BlockStrategy: jobcenter.BlockSerial,
	RouteStrategy: jobcenter.RouteFirst,
	RetryCount:    3,               // 失败后重试几次，0–10
	RetryInterval: time.Minute,     // 每次重试前等多久，最多 1 小时
}
```

`Cron` 空着表示不定时，只能在页面上点「立即执行」。

`Cron` 也可以用现成的写法，得到的是同样的字符串：

```go
Cron: jobcenter.CronDaily,                  // 时刻固定的几种：CronHourly 每小时整点、CronDaily 每天 0 点、
                                            // CronWeekly 每周一 0 点、CronMonthly 每月 1 号 0 点、CronYearly 每年 1 月 1 日 0 点
Cron: jobcenter.Every(10 * time.Minute),    // 每隔 10 分钟。最短 1 秒，不足 1 秒的部分舍去
Cron: jobcenter.Hourly(30),                 // 每小时 30 分
Cron: jobcenter.Daily(3, 0),                // 每天 3:00
Cron: jobcenter.Weekly(time.Friday, 18, 0), // 每周五 18:00
Cron: jobcenter.Monthly(1, 9, 30),          // 每月 1 号 9:30；写 31 号的话，没有 31 号的月份那个月不跑
```

传进去的数超出范围（比如小时写了 24）会直接 panic，并说明是哪一项：这些值是写死在代码里的，错了就是程序写错了。

**阻塞策略**（上一次还没跑完，下一次触发时间又到了）：

| 常量 | 值 | 做法 |
| --- | --- | --- |
| `BlockSerial` | `serial` | 排队，等上一次跑完再跑（默认） |
| `BlockDiscard` | `discard` | 丢弃这一次 |
| `BlockCover` | `cover` | 终止上一次，立刻跑这一次 |
| `BlockMerge` | `merge` | 合并：最多留一次在等。已经有一次在等时，新的触发不另排一条，而是并进那一条，按最新的一次算（触发时间、参数、操作人都是最新那次触发的）。适合「跑一次就把所有积压的处理掉」的任务：连续触发三次，最后只多跑一次 |

**路由策略**（同一个应用有多个实例在线时交给哪个）：

| 常量 | 值 | 做法 |
| --- | --- | --- |
| `RouteFirst` | `first` | 每次都发排在最前的一个（默认） |
| `RouteRound` | `round` | 轮流 |
| `RouteFailover` | `failover` | 优先发最近成功过的；自那次成功之后失败过或结果不明的实例靠后 |
| `RouteShard` | `shard` | 分片广播：每次触发，上报了这个任务的在线实例每个跑一份，各带一个分片号（见 `Shard`）。适合把一大批数据分给几个实例一起处理 |

分片广播的每一次执行在页面上是一条普通的执行记录，各自记日志和结果；其中一片失败只重试这一片，片号不变。
实例上线、下线之后，下一次触发按当时的实例数重新分片。

定时表达式写没写对由中心检查：写错了第一次心跳会被退回来，SDK 的日志里有原因，任务不会建档。

## 任务方法里能拿到的

| 函数 | 说明 |
| --- | --- |
| `jobcenter.Logger(ctx)` | 把日志写进这次执行的日志器，页面上看执行详情时能看到。一条记录一行，写成「内容 键=值」 |
| `jobcenter.Param(ctx)` | 这次执行的参数：代码里声明的，或者页面上设置、点「立即执行」时给的 |
| `jobcenter.Attempt(ctx)` | 第几次执行：0 是第一次，1、2… 是第几次重试 |
| `jobcenter.RunID(ctx)` | 这次执行在中心的编号，页面上按它找到记录和日志 |
| `jobcenter.JobName(ctx)` | 跑的是哪个任务 |
| `jobcenter.Shard(ctx)` | 分片广播时是第几片：`index, total := jobcenter.Shard(ctx)`，index 从 0 起、total 是这次分成几片。不是分片广播的执行返回 `0, 0` |

分片广播的任务按分片号把数据分开，每个实例只处理落在自己这一片上的：

```go
jobcenter.MustRegister(jobcenter.Job{
	Name:          "rebuild-index",
	Title:         "重建索引",
	RouteStrategy: jobcenter.RouteShard,
	Run: func(ctx context.Context) (string, error) {
		index, total := jobcenter.Shard(ctx)
		jobcenter.Logger(ctx).Info("处理自己这一片", "分片", fmt.Sprintf("%d/%d", index, total))

		ids, err := allIDs(ctx)
		if err != nil {
			return "", err
		}
		n := 0
		for i, id := range ids {
			if i%total != index {
				continue // 别的实例那一片
			}
			if err := ctx.Err(); err != nil {
				return "", err // 被终止了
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

只有一个实例在线时它分到唯一的一片（`0/1`），整批都是它的。

把 ctx 传给下一层后，下一层用同一个 ctx 取到的还是同一个日志器和参数。在任务之外调用它们不报错：日志器是 `slog.Default()`，参数是空串。

## SDK 替你做了什么

- **心跳**：启动时报第一次（带着任务清单），之后按中心建议的间隔报（默认 30 秒，上下浮动一成，免得一群执行器同时报）。
  报不上每 10 秒重试。实例超过三个间隔没报，中心就当它下线了，不再给它发执行。
- **执行**：中心把执行发过来，SDK 马上应答，任务另起一个协程跑。同一个执行重复送达不会跑两遍。
- **日志**：执行过程中每 2 秒、或者攒够 64 行就推一次给中心；一行最多 8 KB，一次执行最多 20000 行，超出的不再记。
  结果最多 64 KB，失败原因最多 4 KB。
- **超时**：到了 `Timeout` 取消 ctx，按失败报给中心（原因写明是超时）。
- **终止**：在页面上点了终止、或者阻塞策略是「覆盖」要顶掉上一次，中心发 `/kill`，SDK 取消这次执行的 ctx。
- **panic**：任务方法 panic 了算这次执行失败，栈写进执行日志，程序不会崩。
- **中心暂时连不上**：日志和结果先留在内存里，退避重试，最多重试 1 小时。
- **退出**：不再收新任务，等正在跑的任务做完（最多 `ShutdownTimeout`）。还没完的按失败报给中心，原因写明是执行器关闭，
  中心按任务的重试设置处理。

两件事要自己做：

1. **把 ctx 传下去**。等待要挂在 ctx 上（`<-ctx.Done()`、带 ctx 的 IO、`select` 里留一个 `ctx.Done()`），终止和超时才能马上生效。
   不理会 ctx 的任务终止不了，会一直跑到方法返回。
2. **任务方法要做幂等**。中心没收到应答时可能把同一次执行再发一遍；重试也是从头再跑一次。

执行器自己的接口都要带令牌（请求头 `X-Job-Center-Token`），中心连不上 SDK 时可以用它排查。另有一个不用令牌的 `GET /healthz`，
给容器的健康检查用。

## 测试

```sh
cd sdk/go
go test ./...                  # 单测：中心是假的
go test -tags e2e -count=1 ./... # 端到端：把仓库根目录的调度中心编译出来起一个，SDK 真的连上去跑一圈
```

在仓库根目录用 make：`make sdk-test`、`make sdk-e2e`、`make sdk-vet`。
