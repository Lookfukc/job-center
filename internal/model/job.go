package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 上一次执行尚未结束、下一次触发时间已到时的处理策略
const (
	BlockSerial  = "serial"  // 排队：等待上一次执行结束后再执行
	BlockDiscard = "discard" // 丢弃：本次不执行
	BlockCover   = "cover"   // 覆盖：终止上一次执行，立即执行本次
	BlockMerge   = "merge"   // 合并：最多保留一条排队记录；已有排队记录时本次并入，按最新一次计算
)

// 路由策略：同一应用有多个在线实例时，选择接收本次下发的实例。
const (
	RouteFirst    = "first"    // 固定第一个：每次均下发给排在首位的实例
	RouteRound    = "round"    // 轮询：轮流下发
	RouteFailover = "failover" // 优先下发给上一次成功执行的实例
	RouteShard    = "shard"    // 分片广播：上报了该任务的在线实例各执行一次，各分配一个分片号
)

// 阻塞策略、路由策略的默认值：代码和控制台均未指定时使用。
const (
	DefaultBlockStrategy = BlockSerial
	DefaultRouteStrategy = RouteFirst
)

// ValidBlockStrategy 判断 s 是否为合法的阻塞策略。
func ValidBlockStrategy(s string) bool {
	return s == BlockSerial || s == BlockDiscard || s == BlockCover || s == BlockMerge
}

// ValidRouteStrategy 判断 s 是否为合法的路由策略。
func ValidRouteStrategy(s string) bool {
	return s == RouteFirst || s == RouteRound || s == RouteFailover || s == RouteShard
}

// JobDecl 是任务的设置类型：代码中声明的设置和任务实际生效的设置均使用该类型。
//
// 各项含义见 Job 的同名列。字符串和数字为 0 的项表示「未指定」，按默认值处理。
type JobDecl struct {
	Title            string   `json:"title,omitempty"`
	Description      string   `json:"description,omitempty"`
	Cron             string   `json:"cron,omitempty"`
	Param            string   `json:"param,omitempty"`
	TimeoutSec       int      `json:"timeoutSec,omitempty"`
	BlockStrategy    string   `json:"blockStrategy,omitempty"`
	RouteStrategy    string   `json:"routeStrategy,omitempty"`
	RetryCount       int      `json:"retryCount,omitempty"`
	RetryIntervalSec int      `json:"retryIntervalSec,omitempty"`
	Upstream         []string `json:"upstream,omitempty"` // 上游任务名（须与本任务属于同一个应用）：上游执行成功后触发本任务
	DepMode          string   `json:"depMode,omitempty"`  // 依赖触发方式：all（全部上游成功后才触发，默认）或 any（任一上游成功即触发）
}

// JobSpec 是执行器上报任务清单中的一项：任务名及其设置。
type JobSpec struct {
	Name string `json:"name"`
	JobDecl
}

// JobOverrides 是控制台修改的设置项：修改过的项有值，未修改的项为 nil。
//
// 使用指针以区分「未修改」和「修改为空值」（例如清空定时表达式，改为仅支持手动执行）。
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
	Upstream         bool    `json:"upstream,omitempty"` // 上游任务在控制台修改过：此后上游不随代码中的声明变化
	DepMode          bool    `json:"depMode,omitempty"`  // 触发方式在控制台修改过：此后触发方式不随代码中的声明变化
}

// Fields 是全部可设置的项的名称，顺序固定，供控制台和日志使用。
var Fields = []string{"title", "description", "cron", "param", "timeoutSec", "blockStrategy", "routeStrategy", "retryCount", "retryIntervalSec"}

// ParseDecl 将数据库中存储的 JSON 解析为设置。空串解析为空设置。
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

// ParseOverrides 将数据库中存储的 JSON 解析为控制台修改的项。空串解析为「无修改」。
func ParseOverrides(s string) (JobOverrides, error) {
	var o JobOverrides
	if strings.TrimSpace(s) == "" {
		return o, nil
	}
	if err := json.Unmarshal([]byte(s), &o); err != nil {
		return o, fmt.Errorf("任务的控制台设置不是合法的 JSON: %w", err)
	}
	return o, nil
}

// JSON 将设置序列化为用于存储的 JSON。
func (d JobDecl) JSON() string {
	b, _ := json.Marshal(d)
	return string(b)
}

// JSON 将控制台修改的项序列化为用于存储的 JSON。
func (o JobOverrides) JSON() string {
	b, _ := json.Marshal(o)
	return string(b)
}

// Effective 返回任务实际生效的设置：代码中的声明叠加控制台修改的项。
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

// Diff 返回 wanted 中与 decl 不同的项。控制台保存设置时用于计算哪些项属于「控制台修改的项」：
// 某一项改回代码中的值后即不再视为修改项，之后代码中的值变化时会随之变化。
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

// Changed 返回控制台修改的项的名称，顺序与 Fields 一致。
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
	if o.Upstream {
		out = append(out, "upstream") // 依赖不是设置项，排在最后
	}
	if o.DepMode {
		out = append(out, "depMode")
	}
	return out
}

// Validate 检查设置中各项的取值是否合法。定时表达式仅检查格式，不判断能否解析。
func (d JobDecl) Validate() error {
	if len([]rune(d.Title)) > 127 {
		return fmt.Errorf("任务名称长度超过限制：最多 127 个字符")
	}
	if len([]rune(d.Description)) > 2000 {
		return fmt.Errorf("任务说明长度超过限制：最多 2000 个字符")
	}
	if len(d.Cron) > 127 {
		return fmt.Errorf("定时表达式长度超过限制：最多 127 个字符")
	}
	if d.TimeoutSec < 0 || d.TimeoutSec > 86400 {
		return fmt.Errorf("超时时间取值范围是 0–86400 秒；0 表示不限制")
	}
	if d.BlockStrategy != "" && !ValidBlockStrategy(d.BlockStrategy) {
		return fmt.Errorf("阻塞策略取值非法：%q（可选 %s、%s、%s、%s）", d.BlockStrategy, BlockSerial, BlockDiscard, BlockCover, BlockMerge)
	}
	if d.RouteStrategy != "" && !ValidRouteStrategy(d.RouteStrategy) {
		return fmt.Errorf("路由策略取值非法：%q（可选 %s、%s、%s、%s）", d.RouteStrategy, RouteFirst, RouteRound, RouteFailover, RouteShard)
	}
	if d.RetryCount < 0 || d.RetryCount > 10 {
		return fmt.Errorf("重试次数取值范围是 0–10")
	}
	if d.RetryIntervalSec < 0 || d.RetryIntervalSec > 3600 {
		return fmt.Errorf("重试间隔取值范围是 0–3600 秒")
	}
	if len(d.Upstream) > MaxUpstream {
		return fmt.Errorf("上游任务最多 %d 个", MaxUpstream)
	}
	seen := make(map[string]bool, len(d.Upstream))
	for _, u := range d.Upstream {
		if !ValidJobName(u) {
			return fmt.Errorf("上游任务名不合法：%s（%s）", u, NameRule)
		}
		if seen[u] {
			return fmt.Errorf("上游任务重复：%s", u)
		}
		seen[u] = true
	}
	if d.DepMode != "" && !ValidDepMode(d.DepMode) {
		return fmt.Errorf("依赖触发方式取值非法：%q（可选 %s、%s）", d.DepMode, DepAll, DepAny)
	}
	return nil
}

// WithDefaults 将未指定的策略填充为默认值并返回。
func (d JobDecl) WithDefaults() JobDecl {
	if d.BlockStrategy == "" {
		d.BlockStrategy = DefaultBlockStrategy
	}
	if d.RouteStrategy == "" {
		d.RouteStrategy = DefaultRouteStrategy
	}
	return d
}
