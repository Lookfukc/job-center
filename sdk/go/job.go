package jobcenter

import (
	"context"
	"fmt"
	"log/slog"
	"time"
	"unicode/utf8"
)

// Handler 是任务方法：做完返回一句话结果；返回 error 就是这次执行失败。
//
// 中心要终止这次执行、任务到了超时、或者执行器要退出时，ctx 会被取消。
// 任务里等待的东西都应该挂在 ctx 上（<-ctx.Done()、带 ctx 的 IO、select 里留一个 ctx.Done()），
// 这样取消能马上生效；不理会 ctx 的任务终止不了，会一直跑到方法返回。
type Handler func(ctx context.Context) (result string, err error)

// 阻塞策略：上一次还没跑完，下一次触发时间又到了怎么办。
const (
	BlockSerial  = "serial"  // 排队：等上一次跑完再跑（默认）
	BlockDiscard = "discard" // 丢弃：跳过这一次
	BlockCover   = "cover"   // 覆盖：终止上一次，立刻跑这一次
	BlockMerge   = "merge"   // 合并：最多留一次在等，已经有在等的就并进去、按最新的这一次算
)

// 路由策略：同一个应用有多个实例在线时，交给哪个实例跑。
const (
	RouteFirst    = "first"    // 每次都发排在最前的一个（默认）
	RouteRound    = "round"    // 轮流
	RouteFailover = "failover" // 优先发最近成功过的；自那次成功之后失败过或结果不明的实例靠后
	RouteShard    = "shard"    // 分片广播：每个在线实例跑一份，各带一个分片号，见 Shard
)

// Job 是写在代码里的一个任务：叫什么、什么时候跑、怎么跑。
//
// 这些设置随心跳报给中心。之后在中心的页面上可以改，改过的项不再跟代码走，直到在页面上撤掉。
type Job struct {
	Name string  // 任务名：字母、数字、点、下划线、连字符，1–63 位。同一个应用里不能重名
	Run  Handler // 任务方法，必填

	Title       string // 页面上显示的名称，最多 127 字；空则显示任务名
	Description string // 说明，最多 2000 字
	Cron        string // 定时表达式（5 段或 6 段，也认 @every 30s、@hourly、@daily）；空表示不定时，只能手动执行。也可以用 Every、Daily 这些现成写法，见 cron.go
	Param       string // 任务参数，执行时原样交给任务方法，在方法里用 Param(ctx) 取

	Timeout       time.Duration // 单次执行的最长时长，最多 24 小时；0 是不限制
	BlockStrategy string        // 阻塞策略，取值见上面的常量；空是 BlockSerial
	RouteStrategy string        // 路由策略，取值见上面的常量；空是 RouteFirst
	RetryCount    int           // 失败后重试几次，0–10
	RetryInterval time.Duration // 每次重试前等多久，最多 1 小时
}

// validate 按中心登记任务的规则检查一遍。定时表达式写没写对由中心检查，写错了心跳会被退回来。
func (j *Job) validate() error {
	if !validName(j.Name) {
		return fmt.Errorf("任务名 %q 不合法（字母、数字、点、下划线、连字符，1–63 位）", j.Name)
	}
	if j.Run == nil {
		return fmt.Errorf("任务 %s 没有任务方法（Job.Run）", j.Name)
	}
	if utf8.RuneCountInString(j.Title) > 127 {
		return fmt.Errorf("任务 %s 的名称（Title）超过 127 字", j.Name)
	}
	if utf8.RuneCountInString(j.Description) > 2000 {
		return fmt.Errorf("任务 %s 的说明（Description）超过 2000 字", j.Name)
	}
	if utf8.RuneCountInString(j.Cron) > 127 {
		return fmt.Errorf("任务 %s 的定时表达式超过 127 字符", j.Name)
	}
	if j.Timeout < 0 || j.Timeout > 24*time.Hour {
		return fmt.Errorf("任务 %s 的超时（Timeout）要在 0 到 24 小时之间，现在是 %s", j.Name, j.Timeout)
	}
	switch j.BlockStrategy {
	case "", BlockSerial, BlockDiscard, BlockCover, BlockMerge:
	default:
		return fmt.Errorf("任务 %s 的阻塞策略 %q 不认识（可选 serial、discard、cover、merge）", j.Name, j.BlockStrategy)
	}
	switch j.RouteStrategy {
	case "", RouteFirst, RouteRound, RouteFailover, RouteShard:
	default:
		return fmt.Errorf("任务 %s 的路由策略 %q 不认识（可选 first、round、failover、shard）", j.Name, j.RouteStrategy)
	}
	if j.RetryCount < 0 || j.RetryCount > 10 {
		return fmt.Errorf("任务 %s 的重试次数（RetryCount）要在 0 到 10 之间，现在是 %d", j.Name, j.RetryCount)
	}
	if j.RetryInterval < 0 || j.RetryInterval > time.Hour {
		return fmt.Errorf("任务 %s 的重试间隔（RetryInterval）要在 0 到 1 小时之间，现在是 %s", j.Name, j.RetryInterval)
	}
	return nil
}

// jobSpec 是任务设置在线上的样子（协议第 4 节）。没设置的项不传，中心按默认值算。
type jobSpec struct {
	Name             string `json:"name"`
	Title            string `json:"title,omitempty"`
	Description      string `json:"description,omitempty"`
	Cron             string `json:"cron,omitempty"`
	Param            string `json:"param,omitempty"`
	TimeoutSec       int    `json:"timeoutSec,omitempty"`
	BlockStrategy    string `json:"blockStrategy,omitempty"`
	RouteStrategy    string `json:"routeStrategy,omitempty"`
	RetryCount       int    `json:"retryCount,omitempty"`
	RetryIntervalSec int    `json:"retryIntervalSec,omitempty"`
}

// spec 把设置换算成线上的格式：时长按秒向上取整（不足一秒按一秒算）。
func (j *Job) spec() jobSpec {
	return jobSpec{
		Name:             j.Name,
		Title:            j.Title,
		Description:      j.Description,
		Cron:             j.Cron,
		Param:            j.Param,
		TimeoutSec:       seconds(j.Timeout),
		BlockStrategy:    j.BlockStrategy,
		RouteStrategy:    j.RouteStrategy,
		RetryCount:       j.RetryCount,
		RetryIntervalSec: seconds(j.RetryInterval),
	}
}

// seconds 把时长换算成整秒，向上取整；不是正数就是 0。
func seconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Second - 1) / time.Second)
}

// runKey 是把本次执行挂在 ctx 上用的键。
type runKey struct{}

// Param 返回这次执行的任务参数：代码里声明的，或者页面上设置、点「立即执行」时给的。没有就是空串。
func Param(ctx context.Context) string {
	if r := current(ctx); r != nil {
		return r.param
	}
	return ""
}

// Attempt 返回这是第几次执行：0 是第一次，1、2… 是第几次重试。
func Attempt(ctx context.Context) int {
	if r := current(ctx); r != nil {
		return r.attempt
	}
	return 0
}

// RunID 返回这次执行在中心那边的编号，页面上按它能找到这次执行的记录和日志。
func RunID(ctx context.Context) string {
	if r := current(ctx); r != nil {
		return r.id
	}
	return ""
}

// JobName 返回这次执行跑的是哪个任务。
func JobName(ctx context.Context) string {
	if r := current(ctx); r != nil {
		return r.jobName
	}
	return ""
}

// Shard 返回这次执行是分片广播里的第几片：index 从 0 起，total 是这一次分成了几片。
// 任务按这两个数把一批数据分开，每个实例处理自己那一份，例如：
//
//	index, total := jobcenter.Shard(ctx)
//	for i, row := range rows {
//		if i%total == index {
//			process(ctx, row)
//		}
//	}
//
// 路由策略不是分片广播的执行返回 0, 0。total 是这一次触发时在线的实例数：实例上线、下线之后的
// 下一次触发按当时的实例数重新分，所以每次执行都要重新取，不要存起来。某一片失败后的重试还是同一片。
func Shard(ctx context.Context) (index, total int) {
	if r := current(ctx); r != nil {
		return r.shardIndex, r.shardTotal
	}
	return 0, 0
}

// Logger 返回把日志写进这次执行的日志器，页面上看执行详情时能看到。
//
//	jobcenter.Logger(ctx).Info("开始同步", "batch", 3)
//
// 任务的 ctx 传给了下一层，下一层用同一个 ctx 取到的还是这个日志器。在任务之外调用返回 slog.Default()。
func Logger(ctx context.Context) *slog.Logger {
	if r := current(ctx); r != nil {
		return r.logger
	}
	return slog.Default()
}

func current(ctx context.Context) *run {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(runKey{}).(*run)
	return r
}
