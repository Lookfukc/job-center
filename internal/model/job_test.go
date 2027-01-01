package model

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func strp(s string) *string { return &s }
func intp(n int) *int       { return &n }

func TestEffective(t *testing.T) {
	decl := JobDecl{Title: "对账", Cron: "0 0 2 * * *", TimeoutSec: 300, BlockStrategy: BlockSerial}
	overrides := JobOverrides{Title: strp("日对账"), Cron: strp(""), RetryCount: intp(3)}
	got := Effective(decl, overrides)
	want := JobDecl{Title: "日对账", Cron: "", TimeoutSec: 300, BlockStrategy: BlockSerial, RetryCount: 3}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Effective = %+v, want %+v", got, want)
	}
	if decl.Title != "对账" {
		t.Fatal("Effective 不应修改传入的声明")
	}
}

func TestDiffChangedAndJSON(t *testing.T) {
	decl := JobDecl{Title: "对账", Cron: "0 0 2 * * *"}
	wanted := decl
	wanted.Cron = ""
	wanted.RetryCount = 2

	o := Diff(decl, wanted)
	if got := o.Changed(); !reflect.DeepEqual(got, []string{"cron", "retryCount"}) {
		t.Fatalf("Changed = %v", got)
	}
	if back := Effective(decl, o); !reflect.DeepEqual(back, wanted) {
		t.Fatalf("叠加修改项 = %+v, want %+v", back, wanted)
	}
	if !reflect.DeepEqual(Diff(decl, decl), JobOverrides{}) {
		t.Fatal("无变更时不应有修改项")
	}

	parsed, err := ParseOverrides(o.JSON())
	if err != nil || !reflect.DeepEqual(parsed, o) {
		t.Fatalf("序列化后解析 = %+v, %v", parsed, err)
	}
	if s := o.JSON(); strings.Contains(s, `"title"`) {
		t.Fatalf("未修改的项不应写入: %s", s)
	}

	// 定时表达式改回代码中的值后，不再视为修改项。
	reverted := wanted
	reverted.Cron = decl.Cron
	if got := Diff(decl, reverted).Changed(); !reflect.DeepEqual(got, []string{"retryCount"}) {
		t.Fatalf("恢复后 Changed = %v", got)
	}
}

func TestParseDecl(t *testing.T) {
	if d, err := ParseDecl(""); err != nil || !reflect.DeepEqual(d, JobDecl{}) {
		t.Fatalf("空串应解析为空设置: %+v, %v", d, err)
	}
	if d, err := ParseDecl(`{"title":"对账","timeoutSec":300}`); err != nil || d.Title != "对账" || d.TimeoutSec != 300 {
		t.Fatalf("ParseDecl = %+v, %v", d, err)
	}
	if _, err := ParseDecl(`{`); err == nil {
		t.Fatal("不合法的 JSON 应返回错误")
	}
	if _, err := ParseOverrides(`[1]`); err == nil {
		t.Fatal("不合法的 JSON 应返回错误")
	}
}

func TestJobDeclValidate(t *testing.T) {
	ok := JobDecl{Title: "对账", Cron: "0 0 2 * * *", TimeoutSec: 60, BlockStrategy: BlockDiscard, RouteStrategy: RouteRound, RetryCount: 2, RetryIntervalSec: 30}
	if err := ok.Validate(); err != nil {
		t.Fatalf("合法的设置不应返回错误: %v", err)
	}
	cases := map[string]JobDecl{
		"任务名称":   {Title: strings.Repeat("长", 128)},
		"任务说明":   {Description: strings.Repeat("长", 2001)},
		"定时表达式":  {Cron: strings.Repeat("*", 128)},
		"超时时间":   {TimeoutSec: 86401},
		"阻塞策略":   {BlockStrategy: "drop"},
		"路由策略":   {RouteStrategy: "random"},
		"重试次数":   {RetryCount: 11},
		"重试间隔":   {RetryIntervalSec: 3601},
		"上游任务最多": {Upstream: make([]string, MaxUpstream+1)},
		"上游任务名":  {Upstream: []string{"a", "不合法的名字"}},
		"上游任务重复": {Upstream: []string{"a", "a"}},
		"依赖触发方式": {DepMode: "some"},
	}
	for name, d := range cases {
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s 不合法时错误信息应包含该项名称: %v", name, err)
		}
	}
	if err := (JobDecl{Upstream: []string{"export", "report"}, DepMode: DepAny}).Validate(); err != nil {
		t.Fatalf("合法的上游依赖不应返回错误: %v", err)
	}
}

func TestOverridesUpstreamChanged(t *testing.T) {
	o := JobOverrides{Cron: strp(""), Upstream: true}
	if got := o.Changed(); !reflect.DeepEqual(got, []string{"cron", "upstream"}) {
		t.Fatalf("依赖在控制台修改过时 Changed 应含 upstream，且排在最后: %v", got)
	}
	parsed, err := ParseOverrides(o.JSON())
	if err != nil || !parsed.Upstream || parsed.Cron == nil || *parsed.Cron != "" {
		t.Fatalf("序列化后解析 = %+v, %v", parsed, err)
	}
	if s := (JobOverrides{}).JSON(); s != "{}" {
		t.Fatalf("无修改项时不应写入任何字段: %s", s)
	}
}

// 声明中的上游和触发方式随 JSON 往返，心跳上报的清单和数据库中存的声明都用这个格式。
func TestJobDeclUpstreamJSON(t *testing.T) {
	d := JobDecl{Cron: "0 0 2 * * *", Upstream: []string{"export", "report"}, DepMode: DepAny}
	back, err := ParseDecl(d.JSON())
	if err != nil || !reflect.DeepEqual(back, d) {
		t.Fatalf("序列化后解析 = %+v, %v", back, err)
	}
	var spec JobSpec
	if err := json.Unmarshal([]byte(`{"name":"report","upstream":["export"],"depMode":"any"}`), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Name != "report" || !reflect.DeepEqual(spec.Upstream, []string{"export"}) || spec.DepMode != DepAny {
		t.Fatalf("上报清单中的上游依赖没有解析出来: %+v", spec)
	}
	// 未声明依赖的清单项不带这两个字段：旧版本的执行器上报的清单照样能解析
	if s := (JobSpec{Name: "a", JobDecl: JobDecl{Cron: "0 * * * * *"}}).JSON(); strings.Contains(s, "upstream") || strings.Contains(s, "depMode") {
		t.Fatalf("未声明依赖时不应带 upstream / depMode: %s", s)
	}
	empty, err := ParseDecl(`{"title":"对账","upstream":null,"depMode":""}`)
	if err != nil || len(empty.Upstream) != 0 || empty.DepMode != "" {
		t.Fatalf("空的依赖声明应解析为未声明: %+v, %v", empty, err)
	}
	if err := (JobDecl{Upstream: []string{""}}).Validate(); err == nil {
		t.Fatal("空的上游任务名应返回错误")
	}
}

func TestJobDeclWithDefaults(t *testing.T) {
	if d := (JobDecl{}).WithDefaults(); d.BlockStrategy != DefaultBlockStrategy || d.RouteStrategy != DefaultRouteStrategy {
		t.Fatalf("未指定的策略应填充为默认值: %+v", d)
	}
	if d := (JobDecl{BlockStrategy: BlockCover}).WithDefaults(); d.BlockStrategy != BlockCover {
		t.Fatalf("指定的策略应保持不变: %+v", d)
	}
}
