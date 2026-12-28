package api

import (
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
)

// 按关键词找任务：任务名或标题里包含这几个字的，% 和 _ 按字面匹配，不当通配符。
func TestListJobsKeyword(t *testing.T) {
	_, r := newTestAPI(t)
	token := login(t, r)
	for _, j := range [][2]string{
		{"report.v1", "日报"}, {"reportXv1", "周报"}, {"a_b", "打折 50%"}, {"axb", "打折 50x"}, {"nightly", "好!"},
	} {
		createJob(t, r, token, "orders", j[0], map[string]any{"title": j[1]})
	}
	createJob(t, r, token, "billing", "report.v1", nil) // 别的应用里的同名任务不该被搜到

	for kw, want := range map[string][]string{
		"report":    {"report.v1", "reportXv1"},
		"日报":         {"report.v1"},
		"50%":       {"a_b"},
		"50x":       {"axb"},
		"a_b":       {"a_b"},
		"a_b!":      nil,
		"!":         {"nightly"},
		".v1":       {"report.v1"},
		"report.v1": {"report.v1"},
	} {
		status, body := call(t, r, http.MethodGet, "/api/v1/jobs?app=orders&keyword="+url.QueryEscape(kw), token, nil)
		if status != http.StatusOK {
			t.Fatalf("keyword=%q: %d %v", kw, status, body)
		}
		items, ok := data(t, body)["items"].([]any)
		if !ok {
			t.Fatalf("keyword=%q: 响应里没有 items: %v", kw, body)
		}
		var got []string
		for _, it := range items {
			got = append(got, str(it.(map[string]any), "name"))
		}
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("keyword=%q: 搜到 %v，应是 %v", kw, got, want)
		}
	}
}
