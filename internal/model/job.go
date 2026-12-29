package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 上一次还没跑完、下一次触发时间又到了时的处理办法。
const (
	BlockSerial  = "serial"  // 排在它后面，等它跑完再跑
	BlockDiscard = "discard" // 丢掉这一次，不执行
	BlockCover   = "cover"   // 终止上一次，马上跑这一次
	BlockMerge   = "merge"   // 最多留一条在等：已经有一条在等，这一次就并进去，按最新的一次算
)

// 同一个应用有多个实例在线时，这一次发给谁。
const (
	RouteFirst    = "first"    // 每次都发排在最前面的那个实例
	RouteRound    = "round"    // 轮流发
	RouteFailover = "failover" // 优先发上一次成功执行的那个实例
	RouteShard    = "shard"    // 分片广播：上报了这个任务的在线实例每个跑一份，各拿一个分片号
)

// 阻塞策略、路由策略的默认值：代码和页面都没有指定时用它们。
const (
	DefaultBlockStrategy = BlockSerial
	DefaultRouteStrategy = RouteFirst
)

// ValidBlockStrategy 说明 s 是不是一个阻塞策略。
func ValidBlockStrategy(s string) bool {
	return s == BlockSerial || s == BlockDiscard || s == BlockCover || s == BlockMerge
}

// ValidRouteStrategy 说明 s 是不是一个路由策略。
func ValidRouteStrategy(s string) bool {
	return s == RouteFirst || s == RouteRound || s == RouteFailover || s == RouteShard
}

// JobDecl 是一项任务的设置：代码里声明的是它，任务实际生效的设置也是它。
//
// 各项的含义见 Job 的同名列。字符串和数字为 0 的项表示「没有指定」，按默认值处理。
type JobDecl struct {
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

// JobSpec 是执行器上报任务清单时的一项：任务名加上它的设置。
type JobSpec struct {
	Name string `json:"name"`
	JobDecl
}

// JobOverrides 是页面上改过的设置项：改过的项有值，没改过的项是 nil。
//
// 用指针是为了区分「没改」和「改成了空值」（比如把定时表达式清空，改成只能手动执行）。
type JobOverrides struct {
	Title            *string `json:"title,omitempty"`
	Description      *string `json:"description,omitempty"`
	Cron             *string `json:"cron,omitempty"`
	Param            *string `json:"param,omitempty"`
	TimeoutSec       *int    `json:"timeoutSec,omitempty"`
	BlockStrategy    *string `json:"blockStrategy,omitempty"`
	RouteStrategy    *string `json:"routeStrategy,omitempty"`
	RetryCount       *int    `json:"retryCount,omitempty"`
	RetryIntervalSec *int    `json:"retryIntervalSec,omitempty"`
}

// Fields 是全部可设置的项的名字，顺序固定，用在页面和日志里。
var Fields = []string{"title", "description", "cron", "param", "timeoutSec", "blockStrategy", "routeStrategy", "retryCount", "retryIntervalSec"}

// ParseDecl 把库里存的 JSON 读成设置。空串读成空设置。
func ParseDecl(s string) (JobDecl, error) {
	var d JobDecl
	if strings.TrimSpace(s) == "" {
		return d, nil
	}
	if err := json.Unmarshal([]byte(s), &d); err != nil {
		return d, fmt.Errorf("任务的代码声明不是合法的 JSON: %w", err)
	}
	return d, nil
}

// ParseOverrides 把库里存的 JSON 读成页面改过的项。空串读成「什么都没改」。
func ParseOverrides(s string) (JobOverrides, error) {
	var o JobOverrides
	if strings.TrimSpace(s) == "" {
		return o, nil
	}
	if err := json.Unmarshal([]byte(s), &o); err != nil {
		return o, fmt.Errorf("任务的页面设置不是合法的 JSON: %w", err)
	}
	return o, nil
}

// JSON 把设置写成存库用的 JSON。
func (d JobDecl) JSON() string {
	b, _ := json.Marshal(d)
	return string(b)
}

// JSON 把页面改过的项写成存库用的 JSON。
func (o JobOverrides) JSON() string {
	b, _ := json.Marshal(o)
	return string(b)
}

// Effective 返回任务实际生效的设置：代码里的声明，叠上页面上改过的项。
func Effective(decl JobDecl, overrides JobOverrides) JobDecl {
	if overrides.Title != nil {
		decl.Title = *overrides.Title
	}
	if overrides.Description != nil {
		decl.Description = *overrides.Description
	}
	if overrides.Cron != nil {
		decl.Cron = *overrides.Cron
	}
	if overrides.Param != nil {
		decl.Param = *overrides.Param
	}
	if overrides.TimeoutSec != nil {
		decl.TimeoutSec = *overrides.TimeoutSec
	}
	if overrides.BlockStrategy != nil {
		decl.BlockStrategy = *overrides.BlockStrategy
	}
	if overrides.RouteStrategy != nil {
		decl.RouteStrategy = *overrides.RouteStrategy
	}
	if overrides.RetryCount != nil {
		decl.RetryCount = *overrides.RetryCount
	}
	if overrides.RetryIntervalSec != nil {
		decl.RetryIntervalSec = *overrides.RetryIntervalSec
	}
	return decl
}

// Diff 返回 wanted 里和 decl 不一样的项。页面保存设置时用它算出哪些项算「页面上改过的」：
// 把某一项改回代码里的值，它就不再是改过的项，之后代码里的值变了会跟着变。
func Diff(decl, wanted JobDecl) JobOverrides {
	var o JobOverrides
	if wanted.Title != decl.Title {
		o.Title = &wanted.Title
	}
	if wanted.Description != decl.Description {
		o.Description = &wanted.Description
	}
	if wanted.Cron != decl.Cron {
		o.Cron = &wanted.Cron
	}
	if wanted.Param != decl.Param {
		o.Param = &wanted.Param
	}
	if wanted.TimeoutSec != decl.TimeoutSec {
		o.TimeoutSec = &wanted.TimeoutSec
	}
	if wanted.BlockStrategy != decl.BlockStrategy {
		o.BlockStrategy = &wanted.BlockStrategy
	}
	if wanted.RouteStrategy != decl.RouteStrategy {
		o.RouteStrategy = &wanted.RouteStrategy
	}
	if wanted.RetryCount != decl.RetryCount {
		o.RetryCount = &wanted.RetryCount
	}
	if wanted.RetryIntervalSec != decl.RetryIntervalSec {
		o.RetryIntervalSec = &wanted.RetryIntervalSec
	}
	return o
}

// Changed 返回页面上改过的项的名字，顺序同 Fields。
func (o JobOverrides) Changed() []string {
	names := map[string]bool{}
	if o.Title != nil {
		names["title"] = true
	}
	if o.Description != nil {
		names["description"] = true
	}
	if o.Cron != nil {
		names["cron"] = true
	}
	if o.Param != nil {
		names["param"] = true
	}
	if o.TimeoutSec != nil {
		names["timeoutSec"] = true
	}
	if o.BlockStrategy != nil {
		names["blockStrategy"] = true
	}
	if o.RouteStrategy != nil {
		names["routeStrategy"] = true
	}
	if o.RetryCount != nil {
		names["retryCount"] = true
	}
	if o.RetryIntervalSec != nil {
		names["retryIntervalSec"] = true
	}
	out := make([]string, 0, len(names))
	for _, f := range Fields {
		if names[f] {
			out = append(out, f)
		}
	}
	return out
}

// Validate 检查设置里的各项有没有不合法的取值。定时表达式只查格式，不在这里判断能不能解析。
func (d JobDecl) Validate() error {
	if len([]rune(d.Title)) > 127 {
		return fmt.Errorf("任务名称最多 127 个字")
	}
	if len([]rune(d.Description)) > 2000 {
		return fmt.Errorf("任务说明最多 2000 个字")
	}
	if len(d.Cron) > 127 {
		return fmt.Errorf("定时表达式最多 127 个字符")
	}
	if d.TimeoutSec < 0 || d.TimeoutSec > 86400 {
		return fmt.Errorf("超时时间取值范围是 0–86400 秒；0 是不限制")
	}
	if d.BlockStrategy != "" && !ValidBlockStrategy(d.BlockStrategy) {
		return fmt.Errorf("阻塞策略取值非法: %q（可选 %s、%s、%s、%s）", d.BlockStrategy, BlockSerial, BlockDiscard, BlockCover, BlockMerge)
	}
	if d.RouteStrategy != "" && !ValidRouteStrategy(d.RouteStrategy) {
		return fmt.Errorf("路由策略取值非法: %q（可选 %s、%s、%s、%s）", d.RouteStrategy, RouteFirst, RouteRound, RouteFailover, RouteShard)
	}
	if d.RetryCount < 0 || d.RetryCount > 10 {
		return fmt.Errorf("重试次数取值范围是 0–10")
	}
	if d.RetryIntervalSec < 0 || d.RetryIntervalSec > 3600 {
		return fmt.Errorf("重试间隔取值范围是 0–3600 秒")
	}
	return nil
}

// WithDefaults 把没有指定的策略填成默认值，返回填好的设置。
func (d JobDecl) WithDefaults() JobDecl {
	if d.BlockStrategy == "" {
		d.BlockStrategy = DefaultBlockStrategy
	}
	if d.RouteStrategy == "" {
		d.RouteStrategy = DefaultRouteStrategy
	}
	return d
}
