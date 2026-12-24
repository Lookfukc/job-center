# job-center Go SDK

把 Go 程序里的函数登记成 [job-center](../../docs/protocol.md) 的任务。什么时候跑、多久算超时、失败了重试几次，都写在代码里，
启动后报给调度中心；中心到了点把执行发过来，SDK 调你的函数，再把日志和结果送回去。

- 要 Go 1.21 或更新，只依赖标准库。
- 它和调度中心是两个模块，单独引入：

```sh
go get github.com/Lookfukc/job-center/sdk/go@latest
```

还没发布时可以先指到本地：`go mod edit -replace github.com/Lookfukc/job-center/sdk/go=../job-center/sdk/go`

## 接入

能直接跑的例子在 [example/main.go](example/main.go)。核心就三步：

```go
import jobcenter "github.com/Lookfukc/job-center/sdk/go"

exe, err := jobcenter.New(jobcenter.ConfigFromEnv()) // 1. 配置：中心在哪、我是谁、令牌
if err != nil {
	log.Fatal(err)
}

exe.MustRegister(jobcenter.Job{ // 2. 登记任务：设置写在代码里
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

log.Fatal(exe.Run()) // 3. 启动，一般放在 main 的最后一行
```

任务设置随心跳报给中心。之后在中心的页面上可以改，改过的项不再跟代码走，直到在页面上撤掉。

第三步有三种写法：

| 写法 | 适合什么时候 |
| --- | --- |
| `exe.Run()` | 程序只为跑任务而活。自己听 Ctrl+C、SIGTERM |
| `exe.Start(ctx)` | ctx 结束它就退出。传程序的主上下文 |
| `exe.Attach(ctx)` + `exe.Handler()` | 程序里已经有 HTTP 服务，不想再多开一个端口 |

挂到自己的路由上时，三个接口要挂在**根路径**下。中心只认 `host:port`，回调的也是这个地址的根路径：

```go
h := exe.Handler()
mux.Handle("/run", h)  // 下发执行：POST /run
mux.Handle("/kill", h) // 终止执行：POST /kill
mux.Handle("/run/", h) // 查状态：GET /run/<runId>/status
go func() { _ = exe.Attach(ctx) }()
```

- 挂到子路径下面（比如 `/job-center/run`）中心找不到。
- `GET /healthz` 不在其中：需要给容器做健康检查的话自己再挂一个，不想暴露就不用挂。
- 业务自己有同名的 `/run`、`/kill` 时，Go 1.22 起可以写成 `"POST /run"`、`"POST /kill"`、`"GET /run/{runId}/status"`，只占这几个接口。
- 这时 `Address` 不监听，只用来算报给中心的地址。

## 配置

`ConfigFromEnv()` 读这些环境变量；也可以自己填 `Config`，两者一一对应：

| `Config` | 环境变量 | 说明 |
| --- | --- | --- |
| `Center` | `JOB_CENTER_SERVER` | 调度中心地址，如 `http://job-center:8080`。**必填** |
| `App` | `JOB_CENTER_APP` | 应用名。同一个程序的几个实例用同一个名字。**必填** |
| `Token` | `JOB_CENTER_EXECUTOR_TOKEN` | 执行器接入令牌，和中心配置里的同名变量是同一个值，至少 16 位。**必填** |
| `Address` | `JOB_CENTER_EXECUTOR_ADDRESS` | 监听地址，默认 `:9700` |
| `Advertise` | `JOB_CENTER_EXECUTOR_ADVERTISE` | 中心回调本程序用的 host:port，默认按 `Address` 推断（见下面） |
| `Name` | `JOB_CENTER_INSTANCE_NAME` | 实例名，只用来显示。默认主机名 |
| `Version` | `JOB_CENTER_APP_VERSION` | 程序版本，只用来显示 |
| `ShutdownTimeout` | — | 退出时最多等正在跑的任务多久。默认 10 秒 |
| `Logger` | — | SDK 自己的日志器。默认 `slog.Default()` |

### 报给中心的地址

中心按 `Advertise` 把执行发过来，它必须是**中心能访问到**的地址。没写时这样推断：

- `Address` 的主机是具体地址（`10.0.0.5:9700`）：就用它。
- `Address` 监听所有网卡（`:9700`、`0.0.0.0:9700`）：取本机第一块网卡上的 IPv4 地址。
- 端口写 `0`：监听之后换成实际的端口。

容器里、或者机器上有好几块网卡时推断可能不对：表现是中心的「执行器」页面上实例在线，任务下发后却一直没结果。
这时把 `JOB_CENTER_EXECUTOR_ADVERTISE` 明确写成中心看得见的地址（容器映射到宿主机的地址，或者 `host.docker.internal:端口`）。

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

**阻塞策略**（上一次还没跑完，下一次触发时间又到了）：

| 常量 | 值 | 做法 |
| --- | --- | --- |
| `BlockSerial` | `serial` | 排队，等上一次跑完再跑（默认） |
| `BlockDiscard` | `discard` | 丢弃这一次 |
| `BlockCover` | `cover` | 终止上一次，立刻跑这一次 |

**路由策略**（同一个应用有多个实例在线时交给哪个）：

| 常量 | 值 | 做法 |
| --- | --- | --- |
| `RouteFirst` | `first` | 每次都发排在最前的一个（默认） |
| `RouteRound` | `round` | 轮流 |
| `RouteFailover` | `failover` | 优先发最近成功过的；自那次成功之后失败过或结果不明的实例靠后 |

定时表达式写没写对由中心检查：写错了第一次心跳会被退回来，SDK 的日志里有原因，任务不会建档。

## 任务方法里能拿到的

| 函数 | 说明 |
| --- | --- |
| `jobcenter.Logger(ctx)` | 把日志写进这次执行的日志器，页面上看执行详情时能看到。一条记录一行，写成「内容 键=值」 |
| `jobcenter.Param(ctx)` | 这次执行的参数：代码里声明的，或者页面上设置、点「立即执行」时给的 |
| `jobcenter.Attempt(ctx)` | 第几次执行：0 是第一次，1、2… 是第几次重试 |
| `jobcenter.RunID(ctx)` | 这次执行在中心的编号，页面上按它找到记录和日志 |
| `jobcenter.JobName(ctx)` | 跑的是哪个任务 |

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
