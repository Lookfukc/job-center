package api

import (
	"encoding/json"
	"reflect"
)

// MarshalJSON 让 items 在没有数据时输出 []，而不是 null。
func (r listResponse) MarshalJSON() ([]byte, error) {
	type plain listResponse
	if v := reflect.ValueOf(r.Items); r.Items == nil || (v.Kind() == reflect.Slice && v.Len() == 0) {
		r.Items = []any{}
	}
	return json.Marshal(plain(r))
}
