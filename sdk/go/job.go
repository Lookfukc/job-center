package jobcenter

import (
	"context"
	"fmt"
	"log/slog"
	"time"
	"unicode/utf8"
)

// Handler 是任务方法：执行完成后返回结果文本；返回 error 表示本次执行失败。
//
// 中心终止本次执行、任务超时或执行器退出时，ctx 会被取消。
// 任务中的等待操作都应关联到 ctx（<-ctx.Done()、带 ctx 的 IO、select 中保留一个 ctx.Done() 分支），
// 使取消立即生效；不响应 ctx 的任务无法终止，会一直运行到方法返回。
type Handler func(ctx context.Context) (result string, err error)

// 阻塞策略：上一次执行未结束时又到下一次触发时间的处理方式。
const (
	BlockSerial  = "serial"  // 排队：等待上一次执行完成后再执行（默认）
	BlockDiscard = "discard" // 丢弃：跳过本次触发
	BlockCover   = "cover"   // 覆盖：终止上一次执行，立即执行本次
	BlockMerge   = "merge"   // 合并：最多保留一次等待中的触发，已有等待中的触发时合并，按最新一次计
)

// 路由策略：同一应用有多个在线实例时，选择执行任务的实例。
const (
	RouteFirst    = "first"    // 固定第一个：每次分发给排在最前的实例（默认）
	RouteRound    = "round"    // 轮询
	RouteFailover = "failover" // 优先分发给最近执行成功的实例；自该次成功后失败过或失联的实例排在其后
	RouteShard    = "shard"    // 分片广播：每个在线实例执行一份，各带一个分片号，见 Shard
)

// DepMode 是依赖的触发条件：上游任务执行成功后，何时触发本任务。
type DepMode string

const (
	DepAll DepMode = "all" // 全部上游都执行成功后才触发（默认）
	DepAny DepMode = "any" // 任一上游执行成功即触发
)

const maxUpstream = 20 // 每个任务最多声明的上游数，与中心一致

// Job 是代码中声明的一个任务：名称、执行时间、执行方式。
//
// 这些设置随心跳上报给中心。之后可在控制台修改，修改过的项不再跟随代码中的值，直到在控制台撤销。
type Job struct {
	Name string  // 任务名：字母、数字、点、下划线、连字符，1–63 位，点不能连续出现或放在首尾。同一应用内不可重名。
	Run  Handler // 任务方法，必填

	Title       string   // 控制台显示的名称，最多 127 字；为空时显示任务名
	Description string   // 说明，最多 2000 字
	Upstream    []string // 上游任务名：这些任务执行成功后触发本任务。同一应用内的任务名，最多 20 个；为空表示不依赖上游。
	DepMode     DepMode  // 依赖的触发条件，取值见 DepAll、DepAny；为空时为 DepAll
	Cron        string   // 定时表达式（5 段或 6 段，也支持 @every 30s、@hourly、@daily）；为空表示不按定时触发，仅支持手动执行。预设写法见 cron.go。
	Param       string   // 任务参数，执行时按原值传给任务方法，在方法中用 Param(ctx) 读取

	Timeout       time.Duration // 单次执行的最长时长，最多 24 小时；0 表示不限制
	BlockStrategy string        // 阻塞策略，取值见上面的常量；为空时为 BlockSerial
	RouteStrategy string        // 路由策略，取值见上面的常量；为空时为 RouteFirst
	RetryCount    int           // 失败后的重试次数，0–10
	RetryInterval time.Duration // 每次重试前的等待时长，最多 1 小时
}

// validate 按中心注册任务的规则检查各项设置。定时表达式是否合法由中心检查，非法时心跳被拒绝。
func (j *Job) validate() error {
	if !validName(j.Name) {
		return fmt.Errorf("任务名 %q 不合法：应由字母、数字、点、下划线、连字符组成，长度 1–63 位，点不能连续出现或放在首尾", j.Name)
	}
	if j.Run == nil {
		return fmt.Errorf("任务 %s 缺少任务方法（Job.Run）", j.Name)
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
		return fmt.Errorf("任务 %s 的超时（Timeout）取值非法：%s，应在 0 到 24 小时之间", j.Name, j.Timeout)
	}
	switch j.BlockStrategy {
	case "", BlockSerial, BlockDiscard, BlockCover, BlockMerge:
	default:
		return fmt.Errorf("任务 %s 的阻塞策略 %q 无法识别：可选 serial、discard、cover、merge", j.Name, j.BlockStrategy)
	}
	switch j.RouteStrategy {
	case "", RouteFirst, RouteRound, RouteFailover, RouteShard:
	default:
		return fmt.Errorf("任务 %s 的路由策略 %q 无法识别：可选 first、round、failover、shard", j.Name, j.RouteStrategy)
	}
	if j.RetryCount < 0 || j.RetryCount > 10 {
		return fmt.Errorf("任务 %s 的重试次数（RetryCount）取值非法：%d，应在 0 到 10 之间", j.Name, j.RetryCount)
	}
	if j.RetryInterval < 0 || j.RetryInterval > time.Hour {
		return fmt.Errorf("任务 %s 的重试间隔（RetryInterval）取值非法：%s，应在 0 到 1 小时之间", j.Name, j.RetryInterval)
	}
	if len(j.Upstream) > maxUpstream {
		return fmt.Errorf("任务 %s 的上游（Upstream）超过 %d 个：%d", j.Name, maxUpstream, len(j.Upstream))
	}
	seen := make(map[string]bool, len(j.Upstream))
	for _, up := range j.Upstream {
		if !validName(up) {
			return fmt.Errorf("任务 %s 的上游 %q 不合法：应由字母、数字、点、下划线、连字符组成，长度 1–63 位，点不能连续出现或放在首尾", j.Name, up)
		}
		if up == j.Name {
			return fmt.Errorf("任务 %s 的上游（Upstream）不能是任务自己", j.Name)
		}
		if seen[up] {
			return fmt.Errorf("任务 %s 的上游 %q 重复", j.Name, up)
		}
		seen[up] = true
	}
	switch j.DepMode {
	case "", DepAll, DepAny:
	default:
		return fmt.Errorf("任务 %s 的依赖触发条件（DepMode）%q 无法识别：可选 all、any", j.Name, j.DepMode)
	}
	return nil
}

// jobSpec 是任务设置在传输中的格式（协议第 4 节）。未设置的项不传输，中心按默认值处理。
// upstream、depMode 为任务依赖：声明的上游非空时才传输 upstream；触发条件为 any 时才传输 depMode（all 为默认值，不传输）。
type jobSpec struct {
	Name             string   `json:"name"`
	Title            string   `json:"title,omitempty"`
	Description      string   `json:"description,omitempty"`
	Upstream         []string `json:"upstream,omitempty"`
	DepMode          DepMode  `json:"depMode,omitempty"`
	Cron             string   `json:"cron,omitempty"`
	Param            string   `json:"param,omitempty"`
	TimeoutSec       int      `json:"timeoutSec,omitempty"`
	BlockStrategy    string   `json:"blockStrategy,omitempty"`
	RouteStrategy    string   `json:"routeStrategy,omitempty"`
	RetryCount       int      `json:"retryCount,omitempty"`
	RetryIntervalSec int      `json:"retryIntervalSec,omitempty"`
}

// spec 将设置转换为传输格式：时长按秒向上取整（不足一秒按一秒计）；触发条件为 any 时才带 depMode，all 为默认值不带。
func (j *Job) spec() jobSpec {
	s := jobSpec{
		Name:             j.Name,
		Title:            j.Title,
		Description:      j.Description,
		Upstream:         j.Upstream,
		Cron:             j.Cron,
		Param:            j.Param,
		TimeoutSec:       seconds(j.Timeout),
		BlockStrategy:    j.BlockStrategy,
		RouteStrategy:    j.RouteStrategy,
		RetryCount:       j.RetryCount,
		RetryIntervalSec: seconds(j.RetryInterval),
	}
	if j.DepMode == DepAny {
		s.DepMode = DepAny
	}
	return s
}

// seconds 将时长换算为整秒，向上取整；非正数返回 0。
func seconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Second - 1) / time.Second)
}

// runKey 是将当前执行关联到 ctx 的键。
type runKey struct{}

// Param 返回本次执行的任务参数：代码中声明的，或在控制台设置、手动执行时传入的。不存在时返回空串。
func Param(ctx context.Context) string {
	if r := current(ctx); r != nil {
		return r.param
	}
	return ""
}

// Attempt 返回本次是第几次执行：0 表示首次执行，1、2… 表示第几次重试。
func Attempt(ctx context.Context) int {
	if r := current(ctx); r != nil {
		return r.attempt
	}
	return 0
}

// RunID 返回本次执行在中心侧的编号，在控制台中按该编号可查到执行记录和日志。
func RunID(ctx context.Context) string {
	if r := current(ctx); r != nil {
		return r.id
	}
	return ""
}

// JobName 返回本次执行所属的任务名。
func JobName(ctx context.Context) string {
	if r := current(ctx); r != nil {
		return r.jobName
	}
	return ""
}

// Shard 返回本次执行在分片广播中的分片序号：index 从 0 起，total 是本次分片总数；
// 任务按这两个数将一批数据分开，每个实例处理自己的部分，例如：
//
//	index, total := jobcenter.Shard(ctx)
//	for i, row := range rows {
//		if i%total == index {
//			process(ctx, row)
//		}
//	}
//
// 路由策略不是分片广播的执行返回 0, 0。total 是本次触发时在线的实例数：实例上线、下线后的
// 下一次触发按当时的实例数重新分片，因此每次执行都须重新获取，不应缓存。某一片失败后的重试仍为同一片。
func Shard(ctx context.Context) (index, total int) {
	if r := current(ctx); r != nil {
		return r.shardIndex, r.shardTotal
	}
	return 0, 0
}

// Logger 返回将日志写入本次执行的日志器，在控制台的执行详情中可查看。
//
//	jobcenter.Logger(ctx).Info("开始同步", "batch", 3)
//
// 任务的 ctx 传递给下一层后，下一层使用同一个 ctx 获取到的仍是该日志器。在任务之外调用返回 slog.Default()。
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
