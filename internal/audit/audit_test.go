package audit

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

func newTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "audit.db"))}
	db, err := store.Open(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	return New(db, slog.New(slog.NewTextHandler(io.Discard, nil))), db
}

func list(t *testing.T, svc *Service, f Filter) ([]View, int64) {
	t.Helper()
	rows, total, err := svc.List(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return rows, total
}

func TestListAndClean(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()
	now := time.Now()
	rows := []*model.OperationLog{
		{UserID: 1, UserName: "admin", Module: model.ModuleJob, Operation: model.OpRun, Description: "执行任务 sync",
			Method: "POST", Path: "/api/v1/jobs/3/run", Params: `{"jobName":"sync"}`, Status: 200, IP: "10.0.0.1", CostMs: 12, Created: model.FromTime(now)},
		{UserID: 2, UserName: "ops", Module: model.ModuleUser, Operation: model.OpCreate, Description: "新建用户 dev",
			Method: "POST", Path: "/api/v1/users", Params: `{"userName":"dev","password":"******"}`, Status: 400, Error: "用户名已存在", IP: "10.0.0.2", Created: model.FromTime(now.Add(-time.Hour))},
		{UserID: 0, UserName: "nobody", Module: model.ModuleAuth, Operation: model.OpLogin, Description: "登录",
			Method: "POST", Path: "/api/v1/auth/login", Params: `not json`, Status: 401, Error: "用户名或密码不正确", IP: "10.0.0.3", Created: model.FromTime(now.Add(-30 * 24 * time.Hour))},
	}
	for _, r := range rows {
		svc.Save(ctx, r)
		if r.ID == 0 {
			t.Fatalf("未写入数据库: %+v", r)
		}
	}

	got, total := list(t, svc, Filter{})
	if total != 3 || len(got) != 3 {
		t.Fatalf("应有 3 条: %d %d", total, len(got))
	}
	first := got[0]
	params, _ := first.Params.(map[string]any)
	if first.UserName != "admin" || first.Description != "执行任务 sync" || first.Method != "POST" || first.Path != "/api/v1/jobs/3/run" ||
		params["jobName"] != "sync" || first.Status != 200 || first.ErrorMsg != "" || first.CostMs != 12 || first.IP != "10.0.0.1" {
		t.Fatalf("第一条记录与预期不符: %+v", first)
	}
	// 无法解析的参数按原值返回
	if got[2].Params != "not json" || got[2].ErrorMsg != "用户名或密码不正确" || got[2].UserID != 0 {
		t.Fatalf("第三条记录与预期不符: %+v", got[2])
	}

	if _, total = list(t, svc, Filter{UserName: "ops"}); total != 1 {
		t.Fatalf("按操作人筛选: %d", total)
	}
	if _, total = list(t, svc, Filter{Module: model.ModuleAuth, Operation: model.OpLogin}); total != 1 {
		t.Fatalf("按模块和操作类型筛选: %d", total)
	}
	if _, total = list(t, svc, Filter{Status: 401}); total != 1 {
		t.Fatalf("按响应码筛选: %d", total)
	}
	if _, total = list(t, svc, Filter{Keyword: " SYNC "}); total != 1 {
		t.Fatalf("按说明关键字筛选: %d", total)
	}
	if _, total = list(t, svc, Filter{Keyword: "auth/login"}); total != 1 {
		t.Fatalf("按请求路径筛选: %d", total)
	}
	if _, total = list(t, svc, Filter{IP: "10.0.0.2"}); total != 1 {
		t.Fatalf("按来源地址筛选: %d", total)
	}
	if _, total = list(t, svc, Filter{From: model.FromTime(now.Add(-10 * time.Minute))}); total != 1 {
		t.Fatalf("按起始时间筛选: %d", total)
	}
	if _, total = list(t, svc, Filter{To: model.FromTime(now.Add(-10 * time.Minute))}); total != 2 {
		t.Fatalf("按结束时间筛选: %d", total)
	}

	// 30 天前的记录仍在保留期内（超过 91 天才删除）；超过 91 天的记录会被删除
	n, err := svc.Clean(ctx, now.Add(30*24*time.Hour), 100)
	if err != nil || n != 0 {
		t.Fatalf("未超过保留期时不应删除: %d %v", n, err)
	}
	far := now.Add(KeepDays*24*time.Hour + time.Hour)
	if n, err = svc.Clean(ctx, far, 2); err != nil || n != 2 {
		t.Fatalf("单次最多删除 2 条: %d %v", n, err)
	}
	if n, err = svc.Clean(ctx, far, 2); err != nil || n != 1 {
		t.Fatalf("删除剩余的 1 条: %d %v", n, err)
	}
	if n, err = svc.Clean(ctx, far, 2); err != nil || n != 0 {
		t.Fatalf("无可删除的记录: %d %v", n, err)
	}
}
