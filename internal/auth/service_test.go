package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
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

// testEnv 是一个用临时库的登录服务。时间停在 at，测试里可以推进它。
type testEnv struct {
	svc *Service
	db  *gorm.DB
	at  time.Time
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	old := bcryptCost
	bcryptCost = 4 // 测试里调低强度，不然每次算哈希都要等
	t.Cleanup(func() { bcryptCost = old })

	cfg := &config.Config{DBDriver: config.DriverSQLite, DataDir: t.TempDir()}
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
	if ok, err := svc.Bootstrap(context.Background(), testUser, testPass); err != nil || !ok {
		t.Fatalf("建管理员: created=%v, %v", ok, err)
	}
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
		t.Fatalf("已有管理员时不应再建: created=%v, %v", ok, err)
	}
	admin, err := e.svc.Authenticate(ctx, e.login(t).AccessToken)
	if err != nil || admin.Username != testUser {
		t.Fatalf("管理员应是第一次建的那个: %+v, %v", admin, err)
	}
}

func TestBootstrapRejectsBadInput(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Bootstrap(ctx, "a b", testPass); err == nil {
		t.Fatal("不合法的用户名应报错")
	}
	if _, err := e.svc.Bootstrap(ctx, "admin2", "short"); err == nil {
		t.Fatal("不合法的密码应报错")
	}
	var n int64
	if err := e.db.Model(&model.Admin{}).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("不应建出多余的管理员: n=%d, %v", n, err)
	}
}

func TestLoginRefreshLogout(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	if _, _, err := e.svc.Login(ctx, testUser, "wrong-password", testIP); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("密码错应回 ErrInvalidCredentials: %v", err)
	}
	if _, _, err := e.svc.Login(ctx, "nobody", testPass, testIP); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("用户不存在应回同一个错: %v", err)
	}

	tokens := e.login(t)
	if len(tokens.AccessToken) != 43 || len(tokens.RefreshToken) != 43 || tokens.ExpiresIn != 900 {
		t.Fatalf("令牌的写法不对: %+v", tokens)
	}
	admin, err := e.svc.Authenticate(ctx, tokens.AccessToken)
	if err != nil || admin.Username != testUser {
		t.Fatalf("访问令牌应能通过校验: %+v, %v", admin, err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("刷新令牌不能当访问令牌用: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, "not-a-token"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("乱写的令牌应无效: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("空令牌应无效: %v", err)
	}

	// 刷新：拿到新的一对，旧的一对作废。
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

	// 注销：给了访问令牌，和它配对的刷新令牌也一起作废。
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
		t.Fatalf("注销时令牌无效不应报错: %v", err)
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
		t.Fatalf("用过期的令牌时应顺手把它删掉: n=%d, %v", n, err)
	}
	_, fresh, err := e.svc.Refresh(ctx, tokens.RefreshToken, testIP)
	if err != nil || fresh == nil {
		t.Fatalf("刷新令牌还在有效期内，应能换到新令牌: %v", err)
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
		t.Fatalf("原密码错应回 ErrWrongPassword: %v", err)
	}
	if err := e.svc.ChangePassword(ctx, admin, testPass, testPass); !errors.Is(err, ErrSamePassword) {
		t.Fatalf("新旧密码相同应回 ErrSamePassword: %v", err)
	}
	err = e.svc.ChangePassword(ctx, admin, testPass, "short")
	if status, _ := apperr.HTTP(err); status != http.StatusBadRequest {
		t.Fatalf("新密码不合法应回 400: %v", err)
	}

	if err := e.svc.ChangePassword(ctx, admin, testPass, "new-password-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, tokens.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("改密码后原来的登录应失效: %v", err)
	}
	if _, _, err := e.svc.Login(ctx, testUser, testPass, testIP); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("旧密码不应再能登录: %v", err)
	}
	e.loginWith(t, "new-password-1")
}

func (e *testEnv) loginWith(t *testing.T, password string) {
	t.Helper()
	if _, _, err := e.svc.Login(context.Background(), testUser, password, testIP); err != nil {
		t.Fatalf("用 %q 登录: %v", password, err)
	}
}

func TestLoginFailureLimiter(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	for i := 0; i < maxFailures; i++ {
		if _, _, err := e.svc.Login(ctx, testUser, "wrong-password", testIP); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("第 %d 次失败应回 ErrInvalidCredentials: %v", i+1, err)
		}
	}
	if _, _, err := e.svc.Login(ctx, testUser, testPass, testIP); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("失败太多次后密码对了也应被拒绝: %v", err)
	}
	// 换一个地址来的不受影响。
	if _, _, err := e.svc.Login(ctx, testUser, testPass, "10.0.0.2"); err != nil {
		t.Fatalf("别的地址不应被牵连: %v", err)
	}
	// 这一波失败过完之后重新开始记。
	e.at = e.at.Add(failWindow + time.Second)
	e.login(t)
}

func TestCleanExpired(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	e.login(t)
	n, err := e.svc.CleanExpired(ctx)
	if err != nil || n != 0 {
		t.Fatalf("没过期时不应删: n=%d, %v", n, err)
	}
	e.at = e.at.Add(25 * time.Hour)
	n, err = e.svc.CleanExpired(ctx)
	if err != nil || n != 2 {
		t.Fatalf("过期后应把一对令牌都删掉: n=%d, %v", n, err)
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
