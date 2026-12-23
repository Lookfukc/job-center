package model

import (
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
	if got != want {
		t.Fatalf("Effective = %+v, want %+v", got, want)
	}
	if decl.Title != "对账" {
		t.Fatal("Effective 不应改动传入的声明")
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
	if back := Effective(decl, o); back != wanted {
		t.Fatalf("叠上改过的项 = %+v, want %+v", back, wanted)
	}
	if !reflect.DeepEqual(Diff(decl, decl), JobOverrides{}) {
		t.Fatal("没有改动时不应有改过的项")
	}

	parsed, err := ParseOverrides(o.JSON())
	if err != nil || !reflect.DeepEqual(parsed, o) {
		t.Fatalf("存库再读回来 = %+v, %v", parsed, err)
	}
	if s := o.JSON(); strings.Contains(s, `"title"`) {
		t.Fatalf("没改的项不应存库: %s", s)
	}

	// 把定时表达式改回代码里的值，它就不再是改过的项。
	reverted := wanted
	reverted.Cron = decl.Cron
	if got := Diff(decl, reverted).Changed(); !reflect.DeepEqual(got, []string{"retryCount"}) {
		t.Fatalf("改回去之后 Changed = %v", got)
	}
}

func TestParseDecl(t *testing.T) {
	if d, err := ParseDecl(""); err != nil || d != (JobDecl{}) {
		t.Fatalf("空串应读成空设置: %+v, %v", d, err)
	}
	if d, err := ParseDecl(`{"title":"对账","timeoutSec":300}`); err != nil || d.Title != "对账" || d.TimeoutSec != 300 {
		t.Fatalf("ParseDecl = %+v, %v", d, err)
	}
	if _, err := ParseDecl(`{`); err == nil {
		t.Fatal("不合法的 JSON 应报错")
	}
	if _, err := ParseOverrides(`[1]`); err == nil {
		t.Fatal("不合法的 JSON 应报错")
	}
}

func TestJobDeclValidate(t *testing.T) {
	ok := JobDecl{Title: "对账", Cron: "0 0 2 * * *", TimeoutSec: 60, BlockStrategy: BlockDiscard, RouteStrategy: RouteRound, RetryCount: 2, RetryIntervalSec: 30}
	if err := ok.Validate(); err != nil {
		t.Fatalf("合法的设置不应报错: %v", err)
	}
	cases := map[string]JobDecl{
		"任务名称":  {Title: strings.Repeat("长", 128)},
		"任务说明":  {Description: strings.Repeat("长", 2001)},
		"定时表达式": {Cron: strings.Repeat("*", 128)},
		"超时时间":  {TimeoutSec: 86401},
		"阻塞策略":  {BlockStrategy: "drop"},
		"路由策略":  {RouteStrategy: "random"},
		"重试次数":  {RetryCount: 11},
		"重试间隔":  {RetryIntervalSec: 3601},
	}
	for name, d := range cases {
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s 不合法时应点名这一项: %v", name, err)
		}
	}
}

func TestJobDeclWithDefaults(t *testing.T) {
	if d := (JobDecl{}).WithDefaults(); d.BlockStrategy != DefaultBlockStrategy || d.RouteStrategy != DefaultRouteStrategy {
		t.Fatalf("没指定的策略应填成默认值: %+v", d)
	}
	if d := (JobDecl{BlockStrategy: BlockCover}).WithDefaults(); d.BlockStrategy != BlockCover {
		t.Fatalf("指定的策略应保持不变: %+v", d)
	}
}
