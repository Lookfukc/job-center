package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

const (
	testUser = "admin"
	testPass = "secret-password-1"
	testIP   = "10.0.0.1"
)

// testEnv 是使用临时数据库的登录服务。时间固定为 at，测试中可以推进。
type testEnv struct {
	svc *Service
	db  *gorm.DB
	at  time.Time
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	env := newEmptyEnv(t)
	if ok, err := env.svc.Bootstrap(context.Background(), testUser, testPass); err != nil || !ok {
		t.Fatalf("创建管理员: created=%v, %v", ok, err)
	}
	return env
}

// newEmptyEnv 与 newTestEnv 相同，但数据库中尚无管理员。
func newEmptyEnv(t *testing.T) *testEnv {
	t.Helper()
	old := BcryptCost
	BcryptCost = 4 // 测试中降低强度，缩短哈希计算用时
	t.Cleanup(func() { BcryptCost = old })

	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))}
	db, err := store.Open(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	env := &testEnv{db: db, at: time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)}
	svc := New(db, 15*time.Minute, 24*time.Hour)
	svc.now = func() time.Time { return env.at }
	env.svc = svc
	return env
}

func (e *testEnv) login(t *testing.T) *Tokens {
	t.Helper()
	_, tokens, err := e.svc.Login(context.Background(), testUser, testPass, testIP)
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}

func TestBootstrapOnlyOnce(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	if ok, err := e.svc.Bootstrap(ctx, "someone-else", "another-password"); err != nil || ok {
		t.Fatalf("已有管理员时不应再创建: created=%v, %v", ok, err)
	}
	admin, err := e.svc.Authenticate(ctx, e.login(t).AccessToken)
	if err != nil || admin.Username != testUser {
		t.Fatalf("管理员应为首次创建的用户: %+v, %v", admin, err)
	}
}

func TestBootstrapRejectsBadInput(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Bootstrap(ctx, "张 三", testPass); err == nil {
		t.Fatal("含空白字符的用户名应返回错误")
	}
	if _, err := e.svc.Bootstrap(ctx, "admin2", "has space"); err == nil {
		t.Fatal("含空白字符的密码应返回错误")
	}
	var n int64
	if err := e.db.Model(&model.Admin{}).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("不应创建多余的管理员: n=%d, %v", n, err)
	}
}

func TestLooseAccountRules(t *testing.T) {
	ctx := context.Background()
	// 中文用户名、一位密码均可。
	e := newEmptyEnv(t)
	if ok, err := e.svc.Bootstrap(ctx, "张三", "1"); err != nil || !ok {
		t.Fatalf("中文用户名、短密码应能创建管理员: created=%v, %v", ok, err)
	}
	if _, tokens, err := e.svc.Login(ctx, "张三", "1", testIP); err != nil || tokens == nil {
		t.Fatalf("应能用 %q 和 %q 登录: %v", "张三", "1", err)
	}
	if _, _, err := e.svc.Login(ctx, "张三", "2", testIP); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("密码错误不应登录: %v", err)
	}

	// 超过 72 字节的密码同样可用，且整体参与校验：仅第 73 字节之后不同的密码视为不同密码。
	e = newEmptyEnv(t)
	long := strings.Repeat("a", 72) + "X"
	if ok, err := e.svc.Bootstrap(ctx, "admin", long); err != nil || !ok {
		t.Fatalf("长密码应能创建管理员: created=%v, %v", ok, err)
	}
	if _, _, err := e.svc.Login(ctx, "admin", long, testIP); err != nil {
		t.Fatalf("长密码应能登录: %v", err)
	}
	if _, _, err := e.svc.Login(ctx, "admin", strings.Repeat("a", 72)+"Y", testIP); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("第 73 字节之后不同的密码不应登录: %v", err)
	}
}

func TestLoginRefreshLogout(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	if _, _, err := e.svc.Login(ctx, testUser, "wrong-password", testIP); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("密码错误应返回 ErrInvalidCredentials: %v", err)
	}
	if _, _, err := e.svc.Login(ctx, "nobody", testPass, testIP); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("用户不存在应返回相同的错误: %v", err)
	}

	tokens := e.login(t)
	if len(tokens.AccessToken) != 43 || len(tokens.RefreshToken) != 43 || tokens.ExpiresIn != 900 {
		t.Fatalf("令牌格式不正确: %+v", tokens)
	}
	admin, err := e.svc.Authenticate(ctx, tokens.AccessToken)
	if err != nil || admin.Username != testUser {
		t.Fatalf("访问令牌应能通过校验: %+v, %v", admin, err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("刷新令牌不可作为访问令牌使用: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, "not-a-token"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("任意字符串应无法通过校验: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("空令牌应无效: %v", err)
	}

	// 刷新：获得新的一对令牌，旧的一对作废。
	_, fresh, err := e.svc.Refresh(ctx, tokens.RefreshToken, testIP)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("刷新后旧的访问令牌应失效: %v", err)
	}
	if _, _, err := e.svc.Refresh(ctx, tokens.RefreshToken, testIP); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("刷新后旧的刷新令牌应失效: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, fresh.AccessToken); err != nil {
		t.Fatalf("新的访问令牌应有效: %v", err)
	}

	// 注销：提供访问令牌时，配对的刷新令牌一并作废。
	if err := e.svc.Logout(ctx, fresh.AccessToken, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, fresh.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("注销后访问令牌应失效: %v", err)
	}
	if _, _, err := e.svc.Refresh(ctx, fresh.RefreshToken, testIP); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("注销后配对的刷新令牌也应失效: %v", err)
	}
	if err := e.svc.Logout(ctx, "not-a-token", ""); err != nil {
		t.Fatalf("注销时令牌无效不应返回错误: %v", err)
	}
}

func TestTokenExpiry(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	tokens := e.login(t)

	e.at = e.at.Add(16 * time.Minute)
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("过期的访问令牌应无效: %v", err)
	}
	var n int64
	if err := e.db.Model(&model.Session{}).Where("kind = ?", model.KindAccess).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("使用过期令牌时应同时删除该令牌: n=%d, %v", n, err)
	}
	_, fresh, err := e.svc.Refresh(ctx, tokens.RefreshToken, testIP)
	if err != nil || fresh == nil {
		t.Fatalf("刷新令牌仍在有效期内，应能换取新令牌: %v", err)
	}

	e.at = e.at.Add(25 * time.Hour)
	if _, _, err := e.svc.Refresh(ctx, fresh.RefreshToken, testIP); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("过期的刷新令牌应无效: %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	admin, tokens, err := e.svc.Login(ctx, testUser, testPass, testIP)
	if err != nil {
		t.Fatal(err)
	}

	if err := e.svc.ChangePassword(ctx, admin, "wrong-password", "new-password-1"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("原密码错误应返回 ErrWrongPassword: %v", err)
	}
	if err := e.svc.ChangePassword(ctx, admin, testPass, testPass); !errors.Is(err, ErrSamePassword) {
		t.Fatalf("新旧密码相同时应返回 ErrSamePassword: %v", err)
	}
	err = e.svc.ChangePassword(ctx, admin, testPass, "bad password")
	if status, _ := apperr.HTTP(err); status != http.StatusBadRequest {
		t.Fatalf("新密码不合法应返回 400: %v", err)
	}

	if err := e.svc.ChangePassword(ctx, admin, testPass, "new-password-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("修改密码后原有会话应失效: %v", err)
	}
	if _, _, err := e.svc.Login(ctx, testUser, testPass, testIP); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("旧密码不可再用于登录: %v", err)
	}
	e.loginWith(t, "new-password-1")
}

func (e *testEnv) loginWith(t *testing.T, password string) {
	t.Helper()
	if _, _, err := e.svc.Login(context.Background(), testUser, password, testIP); err != nil {
		t.Fatalf("用 %q 登录失败: %v", password, err)
	}
}

func TestLoginFailuresNeverBlock(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		if _, _, err := e.svc.Login(ctx, testUser, "wrong-password", testIP); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("第 %d 次失败应返回 ErrInvalidCredentials: %v", i+1, err)
		}
	}
	e.login(t) // 无论失败多少次均不锁定：密码正确即可登录
}

func TestCleanExpired(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	e.login(t)
	n, err := e.svc.CleanExpired(ctx)
	if err != nil || n != 0 {
		t.Fatalf("未过期时不应删除: n=%d, %v", n, err)
	}
	e.at = e.at.Add(25 * time.Hour)
	n, err = e.svc.CleanExpired(ctx)
	if err != nil || n != 2 {
		t.Fatalf("过期后应删除一对令牌: n=%d, %v", n, err)
	}
}

func TestBearerToken(t *testing.T) {
	cases := map[string]string{
		"Bearer abc":     "abc",
		"bearer abc":     "abc",
		"Bearer   abc  ": "abc",
		"Basic abc":      "",
		"Bearer":         "",
		"Bearer  ":       "",
		"":               "",
	}
	for header, want := range cases {
		if got := BearerToken(header); got != want {
			t.Errorf("BearerToken(%q) = %q, want %q", header, got, want)
		}
	}
}
