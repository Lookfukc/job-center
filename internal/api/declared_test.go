package api

import (
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// namesOf 读取 JSON 数组字段里每一项的 name（纯字符串数组取其本身），排序后返回；字段缺省时为空。
func namesOf(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, str(m, "name"))
		} else if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// depApp 把「代码声明上游」的端到端测试里反复用到的读写动作收在一个应用上。
type depApp struct {
	t        *testing.T
	r        http.Handler
	graphAPI http.Handler
	token    string
	app      string
}

func newDepApp(t *testing.T, a *API, r http.Handler, app string) *depApp {
	t.Helper()
	// 建表清单由 store 维护；此处保证依赖表存在，清单补上之后为空操作
	if err := a.db.AutoMigrate(&model.JobDependency{}); err != nil {
		t.Fatal(err)
	}
	return &depApp{t: t, r: r, graphAPI: dependencyRouter(a), token: login(t, r), app: app}
}

// heartbeat 上报任务清单，autoCreate 决定未注册的任务是否自动注册。
func (c *depApp) heartbeat(autoCreate bool, jobs ...map[string]any) (int, map[string]any) {
	c.t.Helper()
	hb := heartbeat(c.app, "10.0.0.5:8081", jobs...)
	hb["settings"] = map[string]any{"autoCreate": autoCreate}
	return asExecutor(c.t, c.r, http.MethodPost, executorPath+"/heartbeat", hb)
}

func (c *depApp) mustHeartbeat(autoCreate bool, jobs ...map[string]any) {
	c.t.Helper()
	if status, body := c.heartbeat(autoCreate, jobs...); status != http.StatusOK {
		c.t.Fatalf("心跳: %d %v", status, body)
	}
}

// create 在控制台创建任务，要求成功，返回任务编号和任务。
func (c *depApp) create(name string, extra map[string]any) (string, map[string]any) {
	c.t.Helper()
	return createJob(c.t, c.r, c.token, c.app, name, extra)
}

// update 修改任务，要求成功，返回修改后的任务。
func (c *depApp) update(id string, body map[string]any) map[string]any {
	c.t.Helper()
	status, resp := call(c.t, c.r, http.MethodPut, jobPath(id), c.token, body)
	if status != http.StatusOK {
		c.t.Fatalf("修改任务 %s: %d %v", id, status, resp)
	}
	return data(c.t, resp)
}

// ids 返回本应用各任务的编号。
func (c *depApp) ids() map[string]string {
	c.t.Helper()
	status, body := call(c.t, c.r, http.MethodGet, "/api/v1/jobs?app="+c.app, c.token, nil)
	if status != http.StatusOK {
		c.t.Fatalf("任务列表: %d %v", status, body)
	}
	out := map[string]string{}
	for _, item := range pageItems(c.t, body) {
		out[str(item, "name")] = str(item, "id")
	}
	return out
}

func (c *depApp) detail(id string) map[string]any {
	c.t.Helper()
	status, body := call(c.t, c.r, http.MethodGet, jobPath(id), c.token, nil)
	if status != http.StatusOK {
		c.t.Fatalf("任务详情 %s: %d %v", id, status, body)
	}
	return data(c.t, body)
}

// upstream 返回任务当前生效的上游任务名（排序后）。
func (c *depApp) upstream(id string) []string {
	c.t.Helper()
	return namesOf(c.detail(id)["upstream"])
}

func (c *depApp) graph() ([]map[string]any, []map[string]any) {
	c.t.Helper()
	status, body := call(c.t, c.graphAPI, http.MethodGet, "/api/v1/apps/"+c.app+"/dependencies", c.token, nil)
	if status != http.StatusOK {
		c.t.Fatalf("依赖图: %d %v", status, body)
	}
	d := data(c.t, body)
	rawEdges, _ := d["edges"].([]any)
	edges := make([]map[string]any, 0, len(rawEdges))
	for _, e := range rawEdges {
		edges = append(edges, e.(map[string]any))
	}
	return objects(c.t, map[string]any{"data": d["nodes"]}), edges
}

// pending 返回依赖图上未生效的声明，每条写成「起点→终点:原因」。
func (c *depApp) pending() []string {
	c.t.Helper()
	_, edges := c.graph()
	out := []string{}
	for _, e := range edges {
		if e["pending"] != nil {
			out = append(out, str(e, "from")+"→"+str(e, "to")+":"+str(e, "pending"))
		}
	}
	sort.Strings(out)
	return out
}

// assertUnresolved 核对任务上列出的未生效的声明，每条写成「任务名:原因」。
func (c *depApp) assertUnresolved(id string, want ...string) {
	c.t.Helper()
	var got []string
	if raw, ok := c.detail(id)["unresolved"].([]any); ok {
		for _, u := range raw {
			if m, ok := u.(map[string]any); ok {
				got = append(got, str(m, "name")+":"+str(m, "reason"))
			}
		}
	}
	sort.Strings(got)
	if !slices.Equal(got, want) {
		c.t.Fatalf("任务 %s 未生效的声明 = %v，应为 %v", id, got, want)
	}
}

func TestDeclaredUpstreamAPI(t *testing.T) {
	a, r := newTestAPI(t)
	c := newDepApp(t, a, r, "orders")
	declared := map[string]any{"upstream": []string{"export", "cleanup"}, "depMode": "any"}
	report := func(extra map[string]any) map[string]any {
		s := map[string]any{"name": "report"}
		for k, v := range extra {
			s[k] = v
		}
		return s
	}

	// 1. 清单里声明了上游：已注册的自动连上；未注册的暂不生效，在任务上和图上标出来
	c.mustHeartbeat(true, map[string]any{"name": "export"}, report(declared))
	id := c.ids()
	if len(id) != 2 || id["export"] == "" || id["report"] == "" {
		t.Fatalf("自动注册后应有 export 和 report 两个任务: %v", id)
	}
	export, rep := id["export"], id["report"]
	if got := c.detail(rep); got["depMode"] != "any" || !slices.Equal(namesOf(got["upstream"]), []string{"export"}) || !slices.Equal(namesOf(got["declaredUpstream"]), []string{"cleanup", "export"}) {
		t.Fatalf("已注册的上游应自动连上，并带出代码中声明的上游: %v", got)
	}
	c.assertUnresolved(rep, "cleanup:missing")
	c.assertUnresolved(export)
	if pending := c.pending(); !slices.Equal(pending, []string{"unregistered:cleanup→" + rep + ":missing"}) {
		t.Fatalf("未注册的上游在图上应是一条未生效的声明: %v", pending)
	}
	nodes, edges := c.graph()
	if len(nodes) != 3 || len(edges) != 2 {
		t.Fatalf("图上应有 3 个节点、2 条边: %v %v", nodes, edges)
	}
	var placeholder map[string]any
	for _, n := range nodes {
		if n["jobId"] == "unregistered:cleanup" {
			placeholder = n
		}
	}
	if placeholder == nil || placeholder["unregistered"] != true || placeholder["name"] != "cleanup" {
		t.Fatalf("未注册的上游在图上应是一个占位节点: %v", nodes)
	}

	// 2. 上游注册之后自动连上
	c.mustHeartbeat(true, map[string]any{"name": "export"}, map[string]any{"name": "cleanup"}, report(declared))
	id = c.ids() // cleanup 此时才注册
	c.assertUnresolved(rep)
	if got := c.upstream(rep); !slices.Equal(got, []string{"cleanup", "export"}) {
		t.Fatalf("上游注册后应自动连上: %v", got)
	}
	if pending := c.pending(); len(pending) != 0 {
		t.Fatalf("上游注册后图上不应再有未生效的声明: %v", pending)
	}
	if nodes, _ := c.graph(); len(nodes) != 3 {
		t.Fatalf("上游注册后图上不应再有占位节点: %v", nodes)
	}

	// 3. 会成环的声明不生效，同样在任务上和图上标出来
	c.mustHeartbeat(true, map[string]any{"name": "export", "upstream": []string{"report"}}, map[string]any{"name": "cleanup"}, report(declared))
	c.assertUnresolved(export, "report:cycle")
	if got := c.upstream(export); len(got) != 0 {
		t.Fatalf("会成环的声明不应生效: %v", got)
	}
	if pending := c.pending(); !slices.Equal(pending, []string{rep + "→" + export + ":cycle"}) {
		t.Fatalf("成环的声明在图上应是一条未生效的声明: %v", pending)
	}

	// 4. 在控制台修改上游之后以控制台为准，不再随代码里的声明变化
	view := c.update(rep, map[string]any{"upstream": []string{id["cleanup"]}})
	if !slices.Equal(namesOf(view["upstream"]), []string{"cleanup"}) || !slices.Contains(namesOf(view["changed"]), "upstream") {
		t.Fatalf("修改上游后应生效并标记为在控制台修改过: %v", view)
	}
	c.assertUnresolved(rep)
	c.mustHeartbeat(true, map[string]any{"name": "export"}, map[string]any{"name": "cleanup"}, report(map[string]any{"upstream": []string{"export"}, "depMode": "all"}))
	if got := c.detail(rep); !slices.Equal(namesOf(got["upstream"]), []string{"cleanup"}) || got["depMode"] != "any" || !slices.Contains(namesOf(got["changed"]), "upstream") {
		t.Fatalf("控制台修改过之后不应再随代码变化: %v", got)
	}
	if pending := c.pending(); len(pending) != 0 {
		t.Fatalf("控制台修改过的任务不应再列出未生效的声明: %v", pending)
	}

	// 5. 恢复代码中的值之后重新跟随代码；提交与声明相同的值不算修改过
	view = c.update(rep, map[string]any{"revertUpstream": true})
	if !slices.Equal(namesOf(view["upstream"]), []string{"export"}) || view["depMode"] != "all" || slices.Contains(namesOf(view["changed"]), "upstream") {
		t.Fatalf("恢复之后应是代码中声明的依赖: %v", view)
	}
	view = c.update(rep, map[string]any{"upstream": []string{export}})
	if !slices.Equal(namesOf(view["upstream"]), []string{"export"}) || slices.Contains(namesOf(view["changed"]), "upstream") {
		t.Fatalf("提交与声明相同的值不应算在控制台修改过: %v", view)
	}
	// 撤销在控制台修改的设置时，依赖也一起恢复
	c.update(rep, map[string]any{"upstream": []string{id["cleanup"]}})
	if status, body := call(t, r, http.MethodPost, jobPath(rep)+"/revert", c.token, nil); status != http.StatusOK {
		t.Fatalf("撤销: %d %v", status, body)
	}
	if got := c.detail(rep); !slices.Equal(namesOf(got["upstream"]), []string{"export"}) || len(namesOf(got["changed"])) != 0 {
		t.Fatalf("撤销之后依赖应恢复为代码中声明的值: %v", got)
	}

	// 6. 不合法的声明整份清单都不接收
	many := make([]string, model.MaxUpstream+1)
	for name, bad := range map[string]struct {
		job  map[string]any
		want string
	}{
		"依赖自己":   {map[string]any{"name": "loop", "upstream": []string{"loop"}}, "不能是它自己"},
		"上游任务名":  {map[string]any{"name": "loop", "upstream": []string{"bad name"}}, "上游任务名"},
		"依赖触发方式": {map[string]any{"name": "loop", "depMode": "some"}, "依赖触发方式"},
		"上游任务重复": {map[string]any{"name": "loop", "upstream": []string{"export", "export"}}, "上游任务重复"},
		"上游任务最多": {map[string]any{"name": "loop", "upstream": many}, "上游任务最多"},
	} {
		status, body := c.heartbeat(true, bad.job)
		if status != http.StatusBadRequest || !strings.Contains(str(body, "msg"), bad.want) {
			t.Errorf("%s: 应返回 400 并说明原因，实际 %d %v", name, status, body)
		}
	}
	if len(c.ids()) != 3 {
		t.Fatalf("不合法的清单不应注册任务: %v", c.ids())
	}
}

// 未启用自动注册时，清单里声明了上游的任务在控制台注册：没有指定上游就按代码声明连上；上游还没有注册时
// 声明暂不生效，注册之后立即连上；指定了不同的上游算在控制台修改过，之后可以恢复；
// 控制台自己建的任务没有代码中的依赖，不能恢复。
func TestDeclaredUpstreamManualCreate(t *testing.T) {
	a, r := newTestAPI(t)
	c := newDepApp(t, a, r, "billing")
	c.mustHeartbeat(false, map[string]any{"name": "export"},
		map[string]any{"name": "bill", "upstream": []string{"export"}},
		map[string]any{"name": "bill2", "upstream": []string{"export"}})
	if len(c.ids()) != 0 {
		t.Fatalf("未启用自动注册时不应创建任务: %v", c.ids())
	}

	// 先注册下游：上游还不存在，声明暂不生效，在任务上和图上标出来
	bill, view := c.create("bill", nil)
	if len(namesOf(view["upstream"])) != 0 || !slices.Equal(namesOf(view["declaredUpstream"]), []string{"export"}) || len(namesOf(view["changed"])) != 0 {
		t.Fatalf("未指定上游、上游未注册时应带着声明等待，且不算在控制台修改过: %v", view)
	}
	c.assertUnresolved(bill, "export:missing")
	if pending := c.pending(); !slices.Equal(pending, []string{"unregistered:export→" + bill + ":missing"}) {
		t.Fatalf("未注册的上游在图上应是一条未生效的声明: %v", pending)
	}

	// 再注册上游：等待它的依赖随之连上，不用等下一次心跳
	c.create("export", nil)
	if got := c.upstream(bill); !slices.Equal(got, []string{"export"}) {
		t.Fatalf("上游注册之后依赖应立即连上: %v", got)
	}
	c.assertUnresolved(bill)
	if pending := c.pending(); len(pending) != 0 {
		t.Fatalf("上游注册之后图上不应再有未生效的声明: %v", pending)
	}

	// 提交了空的上游数组算在控制台修改过（与不提交不同），之后可以恢复
	bill2, view := c.create("bill2", map[string]any{"upstream": []string{}})
	if len(namesOf(view["upstream"])) != 0 || !slices.Contains(namesOf(view["changed"]), "upstream") {
		t.Fatalf("提交空的上游应算在控制台修改过: %v", view)
	}
	view = c.update(bill2, map[string]any{"revertUpstream": true})
	if !slices.Equal(namesOf(view["upstream"]), []string{"export"}) || slices.Contains(namesOf(view["changed"]), "upstream") {
		t.Fatalf("恢复之后应是代码中声明的依赖: %v", view)
	}
	if _, edges := c.graph(); len(edges) != 2 {
		t.Fatalf("依赖图上应有 2 条边: %v", edges)
	}

	manual, view := c.create("manual", nil)
	if view["declaredUpstream"] != nil {
		t.Fatalf("不在清单里的任务没有代码中声明的上游: %v", view)
	}
	if status, body := call(t, r, http.MethodPut, jobPath(manual), c.token, map[string]any{"revertUpstream": true}); status != http.StatusBadRequest {
		t.Fatalf("控制台创建的任务恢复依赖应返回 400: %d %v", status, body)
	}
}

// declaredJob 生成清单里的一个任务，声明 upstream 为上游。
func declaredJob(name string, upstream ...string) map[string]any {
	return map[string]any{"name": name, "upstream": upstream}
}

// assertUpstreams 核对几个任务当前生效的上游任务名。
func (c *depApp) assertUpstreams(want map[string][]string) {
	c.t.Helper()
	for name, ups := range want {
		if got := c.upstream(c.ids()[name]); !slices.Equal(got, ups) {
			c.t.Fatalf("任务 %s 的上游 = %v，应为 %v", name, got, ups)
		}
	}
}

// 代码里互相声明（或几个任务首尾相接）的依赖谁都不生效，不会因为处理顺序连上一半；改掉代码之后下一次心跳自动连上。
// 已经生效的依赖继续生效，别的任务新加的声明与它成环时不生效。
func TestDeclaredCycle(t *testing.T) {
	a, r := newTestAPI(t)
	c := newDepApp(t, a, r, "loops")

	// 两个任务互相声明
	c.mustHeartbeat(true, declaredJob("a", "b"), declaredJob("b", "a"))
	id := c.ids()
	c.assertUpstreams(map[string][]string{"a": {}, "b": {}})
	c.assertUnresolved(id["a"], "b:cycle")
	c.assertUnresolved(id["b"], "a:cycle")
	if pending := c.pending(); !slices.Equal(pending, []string{id["a"] + "→" + id["b"] + ":cycle", id["b"] + "→" + id["a"] + ":cycle"}) {
		t.Fatalf("图上应是两条未生效的声明: %v", pending)
	}
	if nodes, edges := c.graph(); len(nodes) != 2 || len(edges) != 2 {
		t.Fatalf("图上应有 2 个节点、2 条未生效的声明: %v %v", nodes, edges)
	}

	// 三个任务首尾相接
	c.mustHeartbeat(true, declaredJob("a", "b"), declaredJob("b", "c"), declaredJob("c", "a"))
	id = c.ids()
	next := map[string]string{"a": "b", "b": "c", "c": "a"}
	for name, up := range next {
		c.assertUpstreams(map[string][]string{name: {}})
		c.assertUnresolved(id[name], up+":cycle")
	}

	// 改掉代码：b 不再依赖 c；其余声明不再成环，自动连上
	c.mustHeartbeat(true, declaredJob("a", "b"), declaredJob("b"), declaredJob("c", "a"), declaredJob("d"))
	id = c.ids()
	c.assertUpstreams(map[string][]string{"a": {"b"}, "b": {}, "c": {"a"}})
	for _, name := range []string{"a", "b", "c"} {
		c.assertUnresolved(id[name])
	}
	if pending := c.pending(); len(pending) != 0 {
		t.Fatalf("不再成环的声明都应生效: %v", pending)
	}

	// b 新加的声明与已经生效的 b→a 成环：不生效，已有的依赖不变
	c.mustHeartbeat(true, declaredJob("a", "b"), declaredJob("b", "a"), declaredJob("c", "a"), declaredJob("d"))
	c.assertUpstreams(map[string][]string{"a": {"b"}, "b": {}, "c": {"a"}})
	c.assertUnresolved(id["b"], "a:cycle")

	// 在控制台把 a 的上游改成 d：挡着 b 的依赖没有了，b 的声明立即连上
	c.update(id["a"], map[string]any{"upstream": []string{id["d"]}})
	c.assertUpstreams(map[string][]string{"a": {"d"}, "b": {"a"}, "c": {"a"}})
	c.assertUnresolved(id["b"])
	if pending := c.pending(); len(pending) != 0 {
		t.Fatalf("控制台修改之后未生效的声明应立即连上: %v", pending)
	}

	// 恢复 a：b 的声明已经生效，a 对 b 的声明与它成环，不生效；a 不再有上游
	c.update(id["a"], map[string]any{"revertUpstream": true})
	c.assertUpstreams(map[string][]string{"a": {}, "b": {"a"}, "c": {"a"}})
	c.assertUnresolved(id["a"], "b:cycle")
	if pending := c.pending(); !slices.Equal(pending, []string{id["b"] + "→" + id["a"] + ":cycle"}) {
		t.Fatalf("恢复之后图上应是一条未生效的声明: %v", pending)
	}
}

// 挡在声明前面的任务被删除之后，声明立即连上。
func TestDeclaredUnblockedByDelete(t *testing.T) {
	a, r := newTestAPI(t)
	c := newDepApp(t, a, r, "block")

	// y 声明的 block 还没有注册，x 没有声明
	c.mustHeartbeat(true, declaredJob("x"), declaredJob("y", "block"))
	id := c.ids()
	c.assertUpstreams(map[string][]string{"x": {}, "y": {}})
	c.assertUnresolved(id["y"], "block:missing")

	// 控制台创建 block 并依赖 x：block→y、x→block
	block, _ := c.create("block", map[string]any{"upstream": []string{id["x"]}})
	c.assertUpstreams(map[string][]string{"x": {}, "y": {"block"}})
	c.assertUnresolved(id["y"])

	// 代码里 x 新加对 y 的声明：y→x→block→y 成环，不生效；已有的依赖不变
	c.mustHeartbeat(true, declaredJob("x", "y"), declaredJob("y", "block"))
	c.assertUpstreams(map[string][]string{"x": {}, "y": {"block"}})
	c.assertUnresolved(id["x"], "y:cycle")

	// 删除 block：x 的声明立即连上，y 对 block 的声明变为未注册
	if status, body := call(t, r, http.MethodDelete, jobPath(block), c.token, nil); status != http.StatusOK {
		t.Fatalf("删除任务: %d %v", status, body)
	}
	c.assertUpstreams(map[string][]string{"x": {"y"}, "y": {}})
	c.assertUnresolved(id["x"])
	c.assertUnresolved(id["y"], "block:missing")
	if pending := c.pending(); !slices.Equal(pending, []string{"unregistered:block→" + id["y"] + ":missing"}) {
		t.Fatalf("删除之后图上应是一条未生效的声明: %v", pending)
	}
}

// 代码中已删除的任务不再同步依赖，也不返回未生效的声明。
func TestDeclaredMissingJob(t *testing.T) {
	a, r := newTestAPI(t)
	c := newDepApp(t, a, r, "gone")
	c.mustHeartbeat(true, declaredJob("m", "nobody"), declaredJob("k"))
	id := c.ids()
	c.assertUnresolved(id["m"], "nobody:missing")

	c.mustHeartbeat(true, declaredJob("k"))
	if got := c.detail(id["m"]); got["missing"] != true || got["unresolved"] != nil || got["declaredUpstream"] != nil {
		t.Fatalf("代码中已删除的任务不应再带出未生效的声明: %v", got)
	}
	// 依赖图只画有依赖关系的任务和未生效的声明：此时应是空图
	if nodes, edges := c.graph(); len(nodes) != 0 || len(edges) != 0 {
		t.Fatalf("代码中已删除的任务在图上不应再出现: %v %v", nodes, edges)
	}
}

// 控制台先创建、后来才被执行器上报的任务：配置过上游的以控制台为准，并记为在控制台修改过；没有配置上游的跟随代码中的声明。
func TestDeclaredUpstreamAdopted(t *testing.T) {
	a, r := newTestAPI(t)
	c := newDepApp(t, a, r, "adopt")
	c.mustHeartbeat(true, declaredJob("export"), declaredJob("cleanup"))
	id := c.ids()

	kept, _ := c.create("kept", map[string]any{"upstream": []string{id["export"]}})
	c.mustHeartbeat(true, declaredJob("export"), declaredJob("cleanup"), declaredJob("kept", "cleanup"))
	if got := c.detail(kept); !slices.Equal(namesOf(got["upstream"]), []string{"export"}) || got["fromCode"] != true ||
		!slices.Equal(namesOf(got["changed"]), []string{"upstream"}) || got["unresolved"] != nil {
		t.Fatalf("控制台配置过的上游应保留并记为修改过: %v", got)
	}
	c.assertUpstreams(map[string][]string{"kept": {"export"}})

	plain, _ := c.create("plain", nil)
	same, _ := c.create("same", map[string]any{"upstream": []string{id["export"]}})
	c.mustHeartbeat(true, declaredJob("export"), declaredJob("cleanup"), declaredJob("kept", "cleanup"), declaredJob("plain", "cleanup"), declaredJob("same", "export"))
	for name, want := range map[string][]string{"plain": {"cleanup"}, "same": {"export"}} {
		jobID := map[string]string{"plain": plain, "same": same}[name]
		if got := c.detail(jobID); !slices.Equal(namesOf(got["upstream"]), want) || got["fromCode"] != true || len(namesOf(got["changed"])) != 0 {
			t.Fatalf("任务 %s 应跟随代码中的声明，且不算在控制台修改过: %v", name, got)
		}
	}
}

// 只提交触发方式、没有提交上游任务：上游按代码中的声明连上。上游任务和触发方式各自独立：
// 只改了触发方式，上游仍随代码中的声明变化；反之亦然。
func TestDeclaredDepModeIndependent(t *testing.T) {
	a, r := newTestAPI(t)
	c := newDepApp(t, a, r, "mode")
	report := func(upstream, mode string) map[string]any {
		return map[string]any{"name": "report", "upstream": []string{upstream}, "depMode": mode}
	}
	beat := func(upstream, mode string) {
		c.mustHeartbeat(false, declaredJob("export"), declaredJob("cleanup"), report(upstream, mode))
	}
	beat("export", "all")
	// 未启用自动注册：先在控制台注册清单里的任务
	for _, name := range []string{"export", "cleanup"} {
		c.create(name, nil)
	}
	id := c.ids()

	// 控制台注册 report，只指定触发方式
	rep, view := c.create("report", map[string]any{"depMode": "any"})
	if !slices.Equal(namesOf(view["upstream"]), []string{"export"}) || view["depMode"] != "any" || !slices.Equal(namesOf(view["changed"]), []string{"depMode"}) {
		t.Fatalf("只提交触发方式时上游应按代码中的声明连上: %v", view)
	}
	c.assertUnresolved(rep)

	// 恢复：上游是代码中的声明，触发方式回到代码中的 all
	view = c.update(rep, map[string]any{"revertUpstream": true})
	if view["depMode"] != "all" || len(namesOf(view["changed"])) != 0 {
		t.Fatalf("恢复之后触发方式应是代码中的值: %v", view)
	}

	// 只改触发方式之后，上游仍随代码变化
	c.update(rep, map[string]any{"depMode": "any"})
	beat("cleanup", "all")
	if got := c.detail(rep); !slices.Equal(namesOf(got["upstream"]), []string{"cleanup"}) || got["depMode"] != "any" || !slices.Equal(namesOf(got["changed"]), []string{"depMode"}) {
		t.Fatalf("只改了触发方式，上游仍应随代码变化: %v", got)
	}

	// 只改上游之后，触发方式仍随代码变化
	c.update(rep, map[string]any{"upstream": []string{id["export"]}})
	beat("cleanup", "any")
	if got := c.detail(rep); !slices.Equal(namesOf(got["upstream"]), []string{"export"}) || got["depMode"] != "any" || !slices.Contains(namesOf(got["changed"]), "upstream") {
		t.Fatalf("只改了上游，触发方式仍应随代码变化: %v", got)
	}
}
