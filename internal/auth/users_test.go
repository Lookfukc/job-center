package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// firstAdmin 取库里第一个账号。
func (e *testEnv) firstAdmin(t *testing.T) *model.Admin {
	t.Helper()
	list, err := e.svc.List(context.Background())
	if err != nil || len(list) == 0 {
		t.Fatalf("取账号: %+v, %v", list, err)
	}
	return &list[0]
}

func TestBootstrapSetsAdminRole(t *testing.T) {
	e := newEmptyEnv(t)
	ctx := context.Background()
	if ok, err := e.svc.Bootstrap(ctx, "root", "first-password-1"); err != nil || !ok {
		t.Fatalf("建管理员: created=%v, %v", ok, err)
	}
	root := e.firstAdmin(t)
	if root.Username != "root" || root.Role != model.RoleAdmin || !root.IsAdmin() {
		t.Fatalf("第一次启动建的那个账号就是管理员，不管用户名是什么: %+v", root)
	}

	// 老版本升级上来的账号没有角色：再启动一次就补成管理员
	if err := e.db.Model(&model.Admin{}).Where("id = ?", root.ID).Update("role", "").Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := e.svc.Bootstrap(ctx, "root", "first-password-1"); err != nil || ok {
		t.Fatalf("已有账号时不应再建: created=%v, %v", ok, err)
	}
	if got, err := e.svc.Find(ctx, root.ID); err != nil || got.Role != model.RoleAdmin {
		t.Fatalf("没有角色的老账号应补成管理员: %+v, %v", got, err)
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
		t.Fatalf("新建的普通用户不对: %+v", ops)
	}
	if !ops.Can(model.PermJobsView) || !ops.Can(model.PermJobsRun) || ops.Can(model.PermJobsUpdate) || ops.Can(model.PermAlertsView) {
		t.Fatalf("勾了功能应自动勾上页面的查看，没勾的没有: %v", model.DecodeList(ops.Permissions))
	}
	if apps := model.DecodeList(ops.Apps); len(apps) != 1 || apps[0] != "demo" || !ops.SeesApp("demo") || ops.SeesApp("other") {
		t.Fatalf("能看的应用不对: %v", apps)
	}

	// 管理员不分应用、不分功能：给了也不存
	adminRole := model.RoleAdmin
	boss, err := e.svc.Create(ctx, UserInput{UserName: "boss", Password: "boss-password-1", Role: &adminRole, Apps: []string{"demo"}, Permissions: []string{model.PermJobsView}})
	if err != nil {
		t.Fatal(err)
	}
	if !boss.IsAdmin() || len(model.DecodeList(boss.Apps)) != 0 || len(model.DecodeList(boss.Permissions)) != 0 || !boss.Can(model.PermAuditView) || !boss.SeesApp("anything") {
		t.Fatalf("管理员应有全部权限、看全部应用: %+v", boss)
	}

	if _, err := e.svc.Create(ctx, UserInput{UserName: "OPS", Password: "another-password-1"}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("用户名不分大小写，重名应拒绝: %v", err)
	}
	if _, err := e.svc.Create(ctx, UserInput{UserName: "nobody"}); err == nil {
		t.Fatal("没给密码应拒绝")
	}
	if _, err := e.svc.Create(ctx, UserInput{UserName: "nobody", Password: "nobody-password-1", Permissions: []string{"jobs:explode"}}); err == nil {
		t.Fatal("不认识的功能应拒绝")
	}

	// 改功能和应用：没给的不动
	updated, err := e.svc.Update(ctx, ops.ID, UserInput{Permissions: []string{model.PermJobsView, model.PermJobsDelete}, Apps: []string{"demo", "pay"}})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Can(model.PermJobsDelete) || updated.Can(model.PermJobsRun) || len(model.DecodeList(updated.Apps)) != 2 || !updated.SeesApp("pay") {
		t.Fatalf("改功能和应用: %v %v", model.DecodeList(updated.Permissions), model.DecodeList(updated.Apps))
	}
	if updated.Username != "ops" || updated.Role != model.RoleUser || !updated.Enabled {
		t.Fatalf("没改的不该变: %+v", updated)
	}

	// 重置密码：旧的登录失效，新密码能登录
	tokens := e.loginAs(t, "ops", "ops-password-1")
	if err := e.svc.ResetPassword(ctx, ops.ID, "fresh-password-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); err == nil {
		t.Fatal("重置密码后旧的登录应失效")
	}
	if _, _, err := e.svc.Login(ctx, "ops", "ops-password-1", testIP); err == nil {
		t.Fatal("旧密码不能再登录")
	}
	fresh := e.loginAs(t, "ops", "fresh-password-1")

	// 删除
	if err := e.svc.Delete(ctx, ops.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Find(ctx, ops.ID); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("删掉后应查不到: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, fresh.AccessToken); err == nil {
		t.Fatal("删掉的用户，登录应失效")
	}
	var n int64
	if err := e.db.Model(&model.Session{}).Where("admin_id = ?", ops.ID).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("删掉用户时应连带删掉它的登录: %d, %v", n, err)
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
		t.Fatalf("只有一个管理员时不能降级: %v", err)
	}
	if _, err := e.svc.Update(ctx, root.ID, UserInput{Enabled: &off}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("只有一个管理员时不能停用: %v", err)
	}
	if err := e.svc.Delete(ctx, root.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("只有一个管理员时不能删除: %v", err)
	}

	// 再建一个管理员，原来的就可以降级
	second, err := e.svc.Create(ctx, UserInput{UserName: "root2", Password: "second-password-1", Role: &adminRole})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Update(ctx, root.ID, UserInput{Role: &userRole}); err != nil || got.Role != model.RoleUser {
		t.Fatalf("有了第二个管理员，原来的可以降级: %+v, %v", got, err)
	}

	// 停用的管理员不算数：只剩它一个时不能停用、不能删
	if _, err := e.svc.Update(ctx, second.ID, UserInput{Enabled: &off}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("停用后就没有能用的管理员了，应拒绝: %v", err)
	}
	if err := e.svc.Delete(ctx, second.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("删除后就没有管理员了，应拒绝: %v", err)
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
		t.Fatalf("停用的账号不能登录: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); err == nil {
		t.Fatal("停用后已经登录的也应失效")
	}
	var n int64
	if err := e.db.Model(&model.Session{}).Where("admin_id = ?", ops.ID).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("停用时应删掉它的登录: %d, %v", n, err)
	}

	on := true
	if _, err := e.svc.Update(ctx, ops.ID, UserInput{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	e.loginAs(t, "ops", "ops-password-1")
}

// 修改用户时带了密码：密码改掉，原来的登录失效，旧密码不能再登录；那一栏是空的不动密码。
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
		t.Fatalf("没填密码时不应动登录: %v", err)
	}

	if _, err := e.svc.Update(ctx, ops.ID, UserInput{Password: "ops-password-2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); err == nil {
		t.Fatal("改了密码后原来的登录应失效")
	}
	if _, _, err := e.svc.Login(ctx, "ops", "ops-password-1", testIP); err == nil {
		t.Fatal("旧密码不应再能登录")
	}
	e.loginAs(t, "ops", "ops-password-2")

	if _, err := e.svc.Update(ctx, ops.ID, UserInput{Password: "has space"}); err == nil {
		t.Fatal("带空白字符的密码应被拒绝")
	}
	e.loginAs(t, "ops", "ops-password-2")
}
