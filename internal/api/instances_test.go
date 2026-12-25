package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
)

// goOffline 把一个实例最近一次心跳改到十分钟前：中心会当它已经下线。
func goOffline(t *testing.T, a *API, address string) {
	t.Helper()
	res := a.db.Model(&model.Instance{}).Where("address = ?", address).
		Update("last_beat", model.FromTime(time.Now().Add(-10*time.Minute)))
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("把实例 %s 改成离线：影响了 %d 行，%v", address, res.RowsAffected, res.Error)
	}
}

// instanceAddresses 列出 app 的实例地址。
func instanceAddresses(t *testing.T, r http.Handler, token, app string) []string {
	t.Helper()
	status, body := call(t, r, http.MethodGet, "/api/v1/instances?app="+app, token, nil)
	if status != http.StatusOK {
		t.Fatalf("列实例：%d %v", status, body)
	}
	var out []string
	for _, inst := range objects(t, body) {
		out = append(out, str(inst, "address"))
	}
	return out
}

// sameAddresses 说明两边地址是不是同一组（不管顺序）。
func sameAddresses(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := make(map[string]bool, len(got))
	for _, a := range got {
		seen[a] = true
	}
	for _, a := range want {
		if !seen[a] {
			return false
		}
	}
	return true
}

func TestRemoveInstance(t *testing.T) {
	a, r := newTestAPI(t)
	const live, dead = "10.0.0.5:8081", "10.0.0.6:8081"
	beat := executorPath + "/heartbeat"
	spec := map[string]any{"name": "cleanup", "cron": "0 3 * * *"}
	asExecutor(t, r, http.MethodPost, beat, heartbeat("orders", live, spec))
	asExecutor(t, r, http.MethodPost, beat, heartbeat("orders", dead, spec))
	token := login(t, r)
	id, _ := createJob(t, r, token, "orders", "cleanup", nil)

	const remove = "/api/v1/instances?app=orders&address="
	if status, _ := call(t, r, http.MethodDelete, remove+live, token, nil); status != http.StatusConflict {
		t.Fatalf("在线的实例不能移除，应回 409：%d", status)
	}
	if status, _ := call(t, r, http.MethodDelete, "/api/v1/instances?address="+dead, token, nil); status != http.StatusBadRequest {
		t.Fatalf("没给 app 应回 400：%d", status)
	}
	if status, _ := call(t, r, http.MethodDelete, remove+"nope", token, nil); status != http.StatusBadRequest {
		t.Fatalf("address 不合法应回 400：%d", status)
	}
	if status, _ := call(t, r, http.MethodDelete, remove+"10.0.0.9:8081", token, nil); status != http.StatusNotFound {
		t.Fatalf("没有这个实例应回 404：%d", status)
	}

	goOffline(t, a, dead)
	if status, body := call(t, r, http.MethodDelete, remove+dead, token, nil); status != http.StatusOK {
		t.Fatalf("移除离线的实例：%d %v", status, body)
	}
	if got := instanceAddresses(t, r, token, "orders"); !sameAddresses(got, live) {
		t.Fatalf("移除之后应只剩在线的那个实例：%v", got)
	}
	if status, body := call(t, r, http.MethodGet, "/api/v1/jobs/"+id, token, nil); status != http.StatusOK {
		t.Fatalf("移除实例不应删掉任务档案：%d %v", status, body)
	}

	// 执行器还在跑：下一次心跳把自己重新登记上来
	asExecutor(t, r, http.MethodPost, beat, heartbeat("orders", dead, spec))
	if got := instanceAddresses(t, r, token, "orders"); !sameAddresses(got, live, dead) {
		t.Fatalf("重新报心跳之后实例应回来：%v", got)
	}
}

func TestCleanupInstances(t *testing.T) {
	a, r := newTestAPI(t)
	beat, path := executorPath+"/heartbeat", "/api/v1/instances/cleanup"
	asExecutor(t, r, http.MethodPost, beat, heartbeat("orders", "10.0.0.5:8081"))
	asExecutor(t, r, http.MethodPost, beat, heartbeat("orders", "10.0.0.6:8081"))
	asExecutor(t, r, http.MethodPost, beat, heartbeat("billing", "10.0.0.7:8081"))
	token := login(t, r)

	clean := func(body any) float64 {
		t.Helper()
		status, resp := call(t, r, http.MethodPost, path, token, body)
		if status != http.StatusOK {
			t.Fatalf("清理离线实例：%d %v", status, resp)
		}
		n, ok := data(t, resp)["removed"].(float64)
		if !ok {
			t.Fatalf("清理应返回移除了几个：%v", resp)
		}
		return n
	}

	if n := clean(nil); n != 0 {
		t.Fatalf("都在线时不应移除任何实例：%v", n)
	}
	for _, addr := range []string{"10.0.0.5:8081", "10.0.0.6:8081", "10.0.0.7:8081"} {
		goOffline(t, a, addr)
	}
	if n := clean(map[string]any{"app": "orders"}); n != 2 {
		t.Fatalf("按应用清理应移除 orders 的 2 个：%v", n)
	}
	if got := instanceAddresses(t, r, token, "orders"); len(got) != 0 {
		t.Fatalf("orders 的离线实例应被清掉：%v", got)
	}
	if got := instanceAddresses(t, r, token, "billing"); !sameAddresses(got, "10.0.0.7:8081") {
		t.Fatalf("别的应用不应受影响：%v", got)
	}
	if status, _ := call(t, r, http.MethodPost, path, token, map[string]any{"app": "bad app!"}); status != http.StatusBadRequest {
		t.Fatalf("应用名不合法应回 400：%d", status)
	}
	if n := clean(nil); n != 1 {
		t.Fatalf("不带应用应移除剩下那一个：%v", n)
	}
	if n := clean(nil); n != 0 {
		t.Fatalf("没有离线实例时应是 0：%v", n)
	}
	if status, body := call(t, r, http.MethodGet, "/api/v1/apps", token, nil); status != http.StatusOK || len(objects(t, body)) != 0 {
		t.Fatalf("实例清光了、又没有任务的应用不应再出现：%d %v", status, body)
	}
}
