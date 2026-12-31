package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// 列表接口没有数据时 items 输出 []，不是 null。
func TestListResponseEmptyItems(t *testing.T) {
	for _, items := range []any{nil, []int(nil), []int{}} {
		b, err := json.Marshal(listResponse{Items: items})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"items":[]`) {
			t.Errorf("items 为 %#v 时应输出 []: %s", items, b)
		}
	}
	b, _ := json.Marshal(listResponse{Items: []int{1}})
	if !strings.Contains(string(b), `"items":[1]`) {
		t.Errorf("有数据时原样输出: %s", b)
	}
}
