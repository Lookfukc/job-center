package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// firstAdmin 返回数据库中的第一个用户。
func (e *testEnv) firstAdmin(t *testing.T) *model.Admin {
	t.Helper()
	list, _, err := e.svc.List(context.Background(), "", 1, 100)
	if err != nil || len(list) == 0 {
		t.Fatalf("查询用户: %+v, %v", list, err)
	}
	return &list[0]
}

// findUser 按用户名查询用户，查询不到时终止测试。
func (e *testEnv) findUser(t *testing.T, userName string) *model.Admin {
	t.Helper()
	list, total, err := e.svc.List(context.Background(), userName, 1, 10)
	if err != nil || total != 1 || len(list) != 1 || list[0].Username != userName {
		t.Fatalf("查询用户 %s: %+v, %d, %v", userName, list, total, err)
	}
	return &list[0]
}

// List 按用户名升序分页，关键字在用户名中模糊匹配且不区分大小写，% 和 _ 按字面匹配；Options 列出全部用户。
func TestListAndOptions(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	names := []string{"Zed", "amber", "bob", "ax_b"}
	for _, name := range names {
		if _, err := e.svc.Create(ctx, UserInput{UserName: name, Password: "list-password-1"}); err != nil {
			t.Fatal(err)
		}
	}
	off := false
	if _, err := e.svc.Update(ctx, e.findUser(t, "bob").ID, UserInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}

	// 全部用户：admin、amber、ax_b、bob、zed
	page, total, err := e.svc.List(ctx, "", 1, 2)
	if err != nil || total != 5 || len(page) != 2 || page[0].Username != testUser || page[1].Username != "amber" {
		t.Fatalf("应按用户名升序分页: %+v, %d, %v", page, total, err)
	}
	page, total, err = e.svc.List(ctx, "", 3, 2)
	if err != nil || total != 5 || len(page) != 1 || page[0].Username != "zed" {
		t.Fatalf("最后一页应仅剩 1 个用户: %+v, %d, %v", page, total, err)
	}
	for kw, want := range map[string][]string{"AM": {"amber"}, "B": {"amber", "ax_b", "bob"}, "_": {"ax_b"}} {
		page, total, err = e.svc.List(ctx, kw, 1, 10)
		if err != nil || total != int64(len(want)) || len(page) != len(want) {
			t.Fatalf("关键字 %q 应匹配 %v: %+v, %d, %v", kw, want, page, total, err)
		}
		for i := range want {
			if page[i].Username != want[i] {
				t.Fatalf("关键字 %q 的第 %d 个用户应为 %s: %+v", kw, i, want[i], page)
			}
		}
	}
	if _, total, err = e.svc.List(ctx, "%", 1, 10); err != nil || total != 0 {
		t.Fatalf("%% 应按字面匹配，不匹配任何用户: %d, %v", total, err)
	}

	options, err := e.svc.Options(ctx)
	if err != nil || len(options) != 5 {
		t.Fatalf("Options 应列出全部用户: %+v, %v", options, err)
	}
	for i, name := range []string{testUser, "amber", "ax_b", "bob", "zed"} {
		if options[i].Username != name || options[i].ID == 0 {
			t.Fatalf("Options 第 %d 项应为 %s: %+v", i, name, options[i])
		}
	}
	if options[3].Enabled || !options[4].Enabled {
		t.Fatalf("Options 应反映启用状态: %+v", options)
	}
}

func TestBootstrapSetsAdminRole(t *testing.T) {
	e := newEmptyEnv(t)
	ctx := context.Background()
	if ok, err := e.svc.Bootstrap(ctx, "root", "first-password-1"); err != nil || !ok {
		t.Fatalf("创建管理员: created=%v, %v", ok, err)
	}
	root := e.firstAdmin(t)
	if root.Username != "root" || root.Role != model.RoleAdmin || !root.IsAdmin() {
		t.Fatalf("首次启动创建的用户应为管理员，与用户名无关: %+v", root)
	}

	// 旧版本升级的用户没有角色：再次启动后设为管理员
	if err := e.db.Model(&model.Admin{}).Where("id = ?", root.ID).Update("role", "").Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := e.svc.Bootstrap(ctx, "root", "first-password-1"); err != nil || ok {
		t.Fatalf("已有用户时不应再创建: created=%v, %v", ok, err)
	}
	if got, err := e.svc.Find(ctx, root.ID); err != nil || got.Role != model.RoleAdmin {
		t.Fatalf("无角色的旧用户应设为管理员: %+v, %v", got, err)
	}
}

func TestUserLifecycle(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	ops, err := e.svc.Create(ctx, UserInput{UserName: "ops", Password: "ops-password-1", Permissions: []string{model.PermJobsRun}, Apps: []string{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	if ops.Username != "ops" || ops.Role != model.RoleUser || !ops.Enabled || ops.IsAdmin() {
		t.Fatalf("新建的普通用户不正确: %+v", ops)
	}
	if !ops.Can(model.PermJobsView) || !ops.Can(model.PermJobsRun) || ops.Can(model.PermJobsUpdate) || ops.Can(model.PermAlertsView) {
		t.Fatalf("选中功能时应自动选中所属页面的查看权限，未选中的功能不应拥有: %v", model.DecodeList(ops.Permissions))
	}
	if apps := model.DecodeList(ops.Apps); len(apps) != 1 || apps[0] != "demo" || !ops.SeesApp("demo") || ops.SeesApp("other") {
		t.Fatalf("可查看的应用不正确: %v", apps)
	}

	// 管理员不受应用和功能限制：即使提供也不存储
	adminRole := model.RoleAdmin
	boss, err := e.svc.Create(ctx, UserInput{UserName: "boss", Password: "boss-password-1", Role: &adminRole, Apps: []string{"demo"}, Permissions: []string{model.PermJobsView}})
	if err != nil {
		t.Fatal(err)
	}
	if !boss.IsAdmin() || len(model.DecodeList(boss.Apps)) != 0 || len(model.DecodeList(boss.Permissions)) != 0 || !boss.Can(model.PermAuditView) || !boss.SeesApp("anything") {
		t.Fatalf("管理员应拥有全部权限、可查看全部应用: %+v", boss)
	}

	if _, err := e.svc.Create(ctx, UserInput{UserName: "OPS", Password: "another-password-1"}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("用户名不区分大小写，重复的用户名应拒绝: %v", err)
	}
	if _, err := e.svc.Create(ctx, UserInput{UserName: "nobody"}); err == nil {
		t.Fatal("未提供密码应拒绝")
	}
	if _, err := e.svc.Create(ctx, UserInput{UserName: "nobody", Password: "nobody-password-1", Permissions: []string{"jobs:explode"}}); err == nil {
		t.Fatal("无法识别的功能应拒绝")
	}

	// 修改功能和应用：未提供的项不变
	updated, err := e.svc.Update(ctx, ops.ID, UserInput{Permissions: []string{model.PermJobsView, model.PermJobsDelete}, Apps: []string{"demo", "pay"}})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Can(model.PermJobsDelete) || updated.Can(model.PermJobsRun) || len(model.DecodeList(updated.Apps)) != 2 || !updated.SeesApp("pay") {
		t.Fatalf("修改功能和应用后权限不正确: %v %v", model.DecodeList(updated.Permissions), model.DecodeList(updated.Apps))
	}
	if updated.Username != "ops" || updated.Role != model.RoleUser || !updated.Enabled {
		t.Fatalf("未修改的项不应变化: %+v", updated)
	}

	// 重置密码：旧会话失效，新密码可登录
	tokens := e.loginAs(t, "ops", "ops-password-1")
	if err := e.svc.ResetPassword(ctx, ops.ID, "fresh-password-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); err == nil {
		t.Fatal("重置密码后旧会话应失效")
	}
	if _, _, err := e.svc.Login(ctx, "ops", "ops-password-1", testIP); err == nil {
		t.Fatal("旧密码不可再用于登录")
	}
	fresh := e.loginAs(t, "ops", "fresh-password-1")

	// 删除
	if err := e.svc.Delete(ctx, ops.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Find(ctx, ops.ID); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("删除后应无法查询到: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, fresh.AccessToken); err == nil {
		t.Fatal("删除用户后会话应失效")
	}
	var n int64
	if err := e.db.Model(&model.Session{}).Where("admin_id = ?", ops.ID).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("删除用户时应同时删除其会话: %d, %v", n, err)
	}
}

func (e *testEnv) loginAs(t *testing.T, userName, password string) *Tokens {
	t.Helper()
	_, tokens, err := e.svc.Login(context.Background(), userName, password, testIP)
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}

func TestLastAdminIsProtected(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	root := e.firstAdmin(t)
	userRole, adminRole, off := model.RoleUser, model.RoleAdmin, false

	if _, err := e.svc.Update(ctx, root.ID, UserInput{Role: &userRole}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("仅有一个管理员时不可降级: %v", err)
	}
	if _, err := e.svc.Update(ctx, root.ID, UserInput{Enabled: &off}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("仅有一个管理员时不可停用: %v", err)
	}
	if err := e.svc.Delete(ctx, root.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("仅有一个管理员时不可删除: %v", err)
	}

	// 再创建一个管理员后，原管理员可降级
	second, err := e.svc.Create(ctx, UserInput{UserName: "root2", Password: "second-password-1", Role: &adminRole})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Update(ctx, root.ID, UserInput{Role: &userRole}); err != nil || got.Role != model.RoleUser {
		t.Fatalf("存在第二个管理员后，原管理员可降级: %+v, %v", got, err)
	}

	// 已停用的管理员不计入：仅剩一个启用的管理员时不可停用、不可删除
	if _, err := e.svc.Update(ctx, second.ID, UserInput{Enabled: &off}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("停用后无启用的管理员，应拒绝: %v", err)
	}
	if err := e.svc.Delete(ctx, second.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("删除后无启用的管理员，应拒绝: %v", err)
	}
}

func TestDisabledUserCannotLogin(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	ops, err := e.svc.Create(ctx, UserInput{UserName: "ops", Password: "ops-password-1"})
	if err != nil {
		t.Fatal(err)
	}
	tokens := e.loginAs(t, "ops", "ops-password-1")

	off := false
	if _, err := e.svc.Update(ctx, ops.ID, UserInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Login(ctx, "ops", "ops-password-1", testIP); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("停用的用户不可登录: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); err == nil {
		t.Fatal("停用后已有会话也应失效")
	}
	var n int64
	if err := e.db.Model(&model.Session{}).Where("admin_id = ?", ops.ID).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("停用时应删除其会话: %d, %v", n, err)
	}

	on := true
	if _, err := e.svc.Update(ctx, ops.ID, UserInput{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	e.loginAs(t, "ops", "ops-password-1")
}

// 修改用户时提供密码：密码更新，原会话失效，旧密码不可再登录；该字段为空时不修改密码。
func TestUpdatePassword(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	ops, err := e.svc.Create(ctx, UserInput{UserName: "ops", Password: "ops-password-1"})
	if err != nil {
		t.Fatal(err)
	}
	tokens := e.loginAs(t, "ops", "ops-password-1")

	if _, err := e.svc.Update(ctx, ops.ID, UserInput{Password: ""}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); err != nil {
		t.Fatalf("未填写密码时不应影响会话: %v", err)
	}

	if _, err := e.svc.Update(ctx, ops.ID, UserInput{Password: "ops-password-2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); err == nil {
		t.Fatal("修改密码后原会话应失效")
	}
	if _, _, err := e.svc.Login(ctx, "ops", "ops-password-1", testIP); err == nil {
		t.Fatal("旧密码不可再用于登录")
	}
	e.loginAs(t, "ops", "ops-password-2")

	if _, err := e.svc.Update(ctx, ops.ID, UserInput{Password: "has space"}); err == nil {
		t.Fatal("含空白字符的密码应被拒绝")
	}
	e.loginAs(t, "ops", "ops-password-2")
}
