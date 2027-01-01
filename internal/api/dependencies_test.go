package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/model"
)

// dependencyRouter 为尚未挂到正式路由表的依赖图接口单独建一个引擎，只带登录校验。
func dependencyRouter(a *API) *gin.Engine {
	g := gin.New()
	g.Use(a.auth.Middleware())
	g.GET("/api/v1/apps/:app/dependencies", a.appDependencies)
	return g
}

func jobPath(id string) string { return "/api/v1/jobs/" + id }

func TestJobDependencyAPI(t *testing.T) {
	a, r := newTestAPI(t)
	// 建表清单由 store 维护；此处保证依赖表存在，清单补上之后为空操作
	if err := a.db.AutoMigrate(&model.JobDependency{}); err != nil {
		t.Fatal(err)
	}
	token := login(t, r)
	if status, body := asExecutor(t, r, http.MethodPost, executorPath+"/heartbeat", heartbeat("orders", "10.0.0.5:8081", map[string]any{"name": "u"})); status != http.StatusOK {
		t.Fatalf("心跳: %d %v", status, body)
	}

	// 创建任务时可以同时指定上游和依赖触发方式；任务编号以字符串传递
	u, _ := createJob(t, r, token, "orders", "u", nil)
	d, view := createJob(t, r, token, "orders", "d", map[string]any{"depMode": "any", "upstream": []string{u, u}})
	if view["depMode"] != "any" {
		t.Fatalf("创建后应返回依赖触发方式: %v", view)
	}
	ups := objects(t, map[string]any{"data": view["upstream"]})
	if len(ups) != 1 || str(ups[0], "jobId") != u || str(ups[0], "name") != "u" || ups[0]["enabled"] != true || ups[0]["missing"] != false {
		t.Fatalf("上游应去重并带有名称、状态: %v", view["upstream"])
	}
	if downs := objects(t, map[string]any{"data": view["downstream"]}); len(downs) != 0 {
		t.Fatalf("新建的任务不应有下游: %v", view["downstream"])
	}

	// 任务详情与列表的每一项都带依赖信息
	if status, body := call(t, r, http.MethodGet, jobPath(u), token, nil); status != http.StatusOK {
		t.Fatalf("任务详情: %d %v", status, body)
	} else if d0 := data(t, body); d0["depMode"] != "all" || len(objects(t, map[string]any{"data": d0["upstream"]})) != 0 {
		t.Fatalf("没有上游的任务的依赖触发方式为 all: %v", d0)
	} else if downs := objects(t, map[string]any{"data": d0["downstream"]}); len(downs) != 1 || str(downs[0], "jobId") != d || str(downs[0], "name") != "d" {
		t.Fatalf("上游任务应列出下游: %v", d0["downstream"])
	}
	if status, body := call(t, r, http.MethodGet, "/api/v1/jobs?app=orders", token, nil); status != http.StatusOK {
		t.Fatalf("任务列表: %d %v", status, body)
	} else {
		found := false
		for _, item := range pageItems(t, body) {
			if str(item, "id") == d {
				found = item["depMode"] == "any" && len(objects(t, map[string]any{"data": item["upstream"]})) == 1
			}
		}
		if !found {
			t.Fatalf("任务列表的每一项应带依赖信息: %v", body)
		}
	}

	// 成环被拒绝，提示里是任务的名称
	if status, body := call(t, r, http.MethodPut, jobPath(u), token, map[string]any{"upstream": []string{d}}); status != http.StatusBadRequest {
		t.Fatalf("成环应返回 400: %d %v", status, body)
	} else if msg := body["msg"]; msg != "存在循环依赖：u → d → u" {
		t.Fatalf("成环的提示应列出环上的任务: %v", body)
	}
	// 上游必须是同一个应用的任务
	other, _ := createJob(t, r, token, "billing", "x", nil)
	if status, body := call(t, r, http.MethodPut, jobPath(d), token, map[string]any{"upstream": []string{other}}); status != http.StatusBadRequest {
		t.Fatalf("跨应用的上游应返回 400: %d %v", status, body)
	}
	// 修改上游为空数组即移除全部依赖；不传 upstream 时保持不变
	if status, body := call(t, r, http.MethodPut, jobPath(d), token, map[string]any{"title": "改名"}); status != http.StatusOK || len(objects(t, map[string]any{"data": data(t, body)["upstream"]})) != 1 {
		t.Fatalf("不传 upstream 时依赖应保持不变: %d %v", status, body)
	}
	if status, body := call(t, r, http.MethodPut, jobPath(d), token, map[string]any{"upstream": []string{}}); status != http.StatusOK || data(t, body)["upstream"] == nil || len(objects(t, map[string]any{"data": data(t, body)["upstream"]})) != 0 {
		t.Fatalf("清空上游: %d %v", status, body)
	}
	if status, body := call(t, r, http.MethodPut, jobPath(d), token, map[string]any{"upstream": []string{u}}); status != http.StatusOK {
		t.Fatalf("重新设置上游: %d %v", status, body)
	}

	// 手动执行默认不触发下游；withDeps 为 true 时触发
	// 两次执行之间留出一点时间：图上取的是最近一次执行，两次的触发时刻相同时分不出先后
	status, body := call(t, r, http.MethodPost, jobPath(u)+"/run", token, nil)
	plain := data(t, body)
	if status != http.StatusOK || plain["depRunId"] != nil {
		t.Fatalf("手动执行: %d %v", status, body)
	}
	time.Sleep(5 * time.Millisecond)
	status, body = call(t, r, http.MethodPost, jobPath(u)+"/run", token, map[string]any{"withDeps": true})
	withDeps := data(t, body)
	if status != http.StatusOK {
		t.Fatalf("带下游的手动执行: %d %v", status, body)
	}
	for id, want := range map[string]bool{str(plain, "id"): false, str(withDeps, "id"): true} {
		var run model.JobRun
		if err := a.db.First(&run, "id = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		if run.Propagate != want {
			t.Fatalf("执行 %s 的 propagate 应为 %v，实际 %v", id, want, run.Propagate)
		}
	}

	// 依赖图
	g := dependencyRouter(a)
	if status, _ := call(t, g, http.MethodGet, "/api/v1/apps/orders/dependencies", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("依赖图需要登录: %d", status)
	}
	status, body = call(t, g, http.MethodGet, "/api/v1/apps/orders/dependencies", token, nil)
	if status != http.StatusOK {
		t.Fatalf("依赖图: %d %v", status, body)
	}
	graph := data(t, body)
	nodes := objects(t, map[string]any{"data": graph["nodes"]})
	edges := objects(t, map[string]any{"data": graph["edges"]})
	if len(nodes) != 2 || len(edges) != 1 || str(edges[0], "from") != u || str(edges[0], "to") != d || edges[0]["mode"] != "any" {
		t.Fatalf("依赖图应只含有依赖关系的任务: %v", graph)
	}
	for _, n := range nodes {
		if n["jobId"] == nil || n["name"] == nil || n["lastStatus"] == nil || n["cron"] == nil {
			t.Fatalf("依赖图的节点应带名称、定时表达式和最近一次执行的状态: %v", n)
		}
	}
	// 上游已手动执行过两次，节点带最近一次执行的状态和编号
	if status, body = call(t, g, http.MethodGet, "/api/v1/apps/orders/dependencies", token, nil); status != http.StatusOK {
		t.Fatalf("依赖图: %d %v", status, body)
	}
	for _, n := range objects(t, map[string]any{"data": data(t, body)["nodes"]}) {
		if str(n, "jobId") == u && (n["lastStatus"] != "queued" || str(n, "lastRunId") != str(withDeps, "id")) {
			t.Fatalf("上游节点的最近一次执行应是 withDeps 的那次手动执行: %v", n)
		}
	}
	if status, body := call(t, g, http.MethodGet, "/api/v1/apps/billing/dependencies", token, nil); status != http.StatusOK || len(objects(t, map[string]any{"data": data(t, body)["nodes"]})) != 0 {
		t.Fatalf("没有依赖的应用应返回空的依赖图: %d %v", status, body)
	}
	if status, _ := call(t, g, http.MethodGet, "/api/v1/apps/bad%20app/dependencies", token, nil); status != http.StatusBadRequest {
		t.Fatalf("应用名不合法应返回 400: %d", status)
	}
}
