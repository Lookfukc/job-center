// Package auth 负责控制台的登录：管理员的账号密码、登录令牌的发放与校验。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
)

// bcryptCost 是密码哈希的强度（2 的幂次轮）。调大更抗暴力破解，但每次登录都更慢。
var bcryptCost = 12

// 登录相关的错误。
var (
	ErrInvalidCredentials = apperr.New(http.StatusUnauthorized, "用户名或密码不正确")   // 不区分是哪一个不对
	ErrInvalidToken       = apperr.New(http.StatusUnauthorized, "登录已失效，请重新登录") // 令牌不存在、已过期或已被注销
	ErrWrongPassword      = apperr.New(http.StatusBadRequest, "原密码不正确")        // 改密码时
	ErrSamePassword       = apperr.New(http.StatusBadRequest, "新密码不能和原密码相同")   // 改密码时
)

// Service 是登录服务。
type Service struct {
	db         *gorm.DB
	accessTTL  time.Duration
	refreshTTL time.Duration
	now        func() time.Time
	dummyHash  string // 用户不存在时拿它比一次：响应耗时和用户存在时一样，看不出用户名存不存在
}

// Tokens 是一次登录发出的一对令牌。
type Tokens struct {
	AccessToken  string // 调接口用
	RefreshToken string // 只用来换一对新的令牌
	ExpiresIn    int    // 访问令牌多少秒后过期
}

// 访问令牌和刷新令牌的有效期。访问令牌用来调接口，过期了拿刷新令牌换一对新的。
const (
	DefaultAccessTTL  = 2 * time.Hour
	DefaultRefreshTTL = 7 * 24 * time.Hour
)

// New 建登录服务。accessTTL、refreshTTL 是访问令牌和刷新令牌的有效期，平时用 DefaultAccessTTL、DefaultRefreshTTL。
func New(db *gorm.DB, accessTTL, refreshTTL time.Duration) *Service {
	dummy, err := hashPassword("job-center-dummy-password")
	if err != nil {
		panic(err)
	}
	return &Service{
		db:         db,
		accessTTL:  accessTTL,
		refreshTTL: refreshTTL,
		now:        time.Now,
		dummyHash:  dummy,
	}
}

// Bootstrap 在库里一个账号都没有时，用配置里的账号密码建第一个账号，它是管理员，返回有没有真的建了。
// 已经有账号时什么都不做：之后再改配置里的账号密码，不会改动库里的账号。
func (s *Service) Bootstrap(ctx context.Context, username, password string) (bool, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if err := model.CheckAdminUser(username); err != nil {
		return false, errors.New("admin_user 不合法：" + err.Error())
	}
	if err := model.CheckPassword(password); err != nil {
		return false, errors.New("admin_password 不合法：" + err.Error())
	}
	// 老版本升级上来时还没有角色这一栏：那时候能登录的都是管理员，给它们补上
	if err := s.db.WithContext(ctx).Model(&model.Admin{}).Where("role = ''").Updates(map[string]any{"role": model.RoleAdmin}).Error; err != nil {
		return false, err
	}
	var n int64
	if err := s.db.WithContext(ctx).Model(&model.Admin{}).Count(&n).Error; err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	hash, err := hashPassword(password)
	if err != nil {
		return false, err
	}
	now := s.nowTime()
	admin := &model.Admin{Username: username, PasswordHash: string(hash), Role: model.RoleAdmin, Created: now, Updated: now}
	err = s.db.WithContext(ctx).Create(admin).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return false, nil // 另一个中心实例刚好建了同一个账号
	}
	return err == nil, err
}

// Login 校验用户名和密码，发一对令牌。ip 是这次登录来自的地址，只记在登录记录里。
// 不限制失败的次数：输错多少次都能接着试。
func (s *Service) Login(ctx context.Context, username, password, ip string) (*model.Admin, *Tokens, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	admin := &model.Admin{}
	err := s.db.WithContext(ctx).Where("username = ?", username).First(admin).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	hash := s.dummyHash
	if err == nil {
		hash = admin.PasswordHash
	}
	if err != nil || !verifyPassword(hash, password) {
		return nil, nil, ErrInvalidCredentials
	}
	if !admin.Enabled {
		return nil, nil, ErrUserDisabled
	}
	tokens, err := s.issue(ctx, admin.ID, ip)
	if err != nil {
		return nil, nil, err
	}
	return admin, tokens, nil
}

// Refresh 用刷新令牌换一对新的令牌，旧的这对随之作废。
func (s *Service) Refresh(ctx context.Context, refreshToken, ip string) (*model.Admin, *Tokens, error) {
	admin, sess, err := s.lookup(ctx, refreshToken, model.KindRefresh)
	if err != nil {
		return nil, nil, err
	}
	var tokens *Tokens
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("token_hash IN ?", []string{sess.TokenHash, sess.Pair}).Delete(&model.Session{}).Error; err != nil {
			return err
		}
		tokens, err = s.issueOn(tx, admin.ID, ip)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return admin, tokens, nil
}

// Authenticate 校验访问令牌，返回它属于哪个管理员。令牌无效时返回的 err 对应 401。
func (s *Service) Authenticate(ctx context.Context, accessToken string) (*model.Admin, error) {
	admin, _, err := s.lookup(ctx, accessToken, model.KindAccess)
	return admin, err
}

// Logout 作废这对令牌：accessToken 是请求头里带着的访问令牌，refreshToken 是页面存着的刷新令牌，可以只给一个。
func (s *Service) Logout(ctx context.Context, accessToken, refreshToken string) error {
	hashes := make([]string, 0, 4)
	for _, token := range []string{accessToken, refreshToken} {
		if token == "" {
			continue
		}
		var sess model.Session
		err := s.db.WithContext(ctx).Where("token_hash = ?", hashToken(token)).First(&sess).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			hashes = append(hashes, sess.TokenHash, sess.Pair)
		}
	}
	if len(hashes) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Where("token_hash IN ?", hashes).Delete(&model.Session{}).Error
}

// ChangePassword 改管理员 a 的密码，然后把它所有的登录全部作废：改完要重新登录。
func (s *Service) ChangePassword(ctx context.Context, a *model.Admin, oldPassword, newPassword string) error {
	if err := model.CheckPassword(newPassword); err != nil {
		return apperr.BadRequest("新密码不合法：%s", err.Error())
	}
	if !verifyPassword(a.PasswordHash, oldPassword) {
		return ErrWrongPassword
	}
	if oldPassword == newPassword {
		return ErrSamePassword
	}
	hash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Admin{}).Where("id = ?", a.ID).
			Updates(map[string]any{"password_hash": hash, "updated": s.nowTime()}).Error; err != nil {
			return err
		}
		return tx.Where("admin_id = ?", a.ID).Delete(&model.Session{}).Error
	})
}

// CleanExpired 删掉已经过期的令牌，返回删了多少个。定时调用，免得会话表越长越大。
func (s *Service) CleanExpired(ctx context.Context) (int64, error) {
	res := s.db.WithContext(ctx).Where("expires <= ?", s.nowTime()).Delete(&model.Session{})
	return res.RowsAffected, res.Error
}

// lookup 按令牌找出会话和管理员。令牌不存在、过期、管理员已被删掉，都按无效算。
func (s *Service) lookup(ctx context.Context, token, kind string) (*model.Admin, *model.Session, error) {
	if token == "" {
		return nil, nil, ErrInvalidToken
	}
	sess := &model.Session{}
	err := s.db.WithContext(ctx).Where("token_hash = ? AND kind = ?", hashToken(token), kind).First(sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, err
	}
	if !sess.Expires.After(s.nowTime()) {
		_ = s.db.WithContext(ctx).Delete(sess).Error
		return nil, nil, ErrInvalidToken
	}
	admin := &model.Admin{}
	if err := s.db.WithContext(ctx).First(admin, sess.AdminID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrInvalidToken
		}
		return nil, nil, err
	}
	if !admin.Enabled {
		// 已经停用的账号：它的登录本该在停用时就被清掉，这里兜个底
		_ = s.db.WithContext(ctx).Where("admin_id = ?", admin.ID).Delete(&model.Session{}).Error
		return nil, nil, errDisabledSession
	}
	return admin, sess, nil
}

// errDisabledSession 是拿着一个已停用账号的令牌来调接口时的错误：按登录失效处理，页面会回到登录页。
var errDisabledSession = apperr.New(http.StatusUnauthorized, "这个账号已被停用")

// issue 发一对令牌并把它们记进库。
func (s *Service) issue(ctx context.Context, adminID uint64, ip string) (*Tokens, error) {
	return s.issueOn(s.db.WithContext(ctx), adminID, ip)
}

// issueOn 是 issue 的主体，在给定的 db（可以是事务）上写会话。
func (s *Service) issueOn(db *gorm.DB, adminID uint64, ip string) (*Tokens, error) {
	access, err := newToken()
	if err != nil {
		return nil, err
	}
	refresh, err := newToken()
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	sessions := []model.Session{
		{TokenHash: hashToken(access), AdminID: adminID, Kind: model.KindAccess, Pair: hashToken(refresh), IP: ip, Expires: now.Add(s.accessTTL), Created: now},
		{TokenHash: hashToken(refresh), AdminID: adminID, Kind: model.KindRefresh, Pair: hashToken(access), IP: ip, Expires: now.Add(s.refreshTTL), Created: now},
	}
	if err := db.Create(&sessions).Error; err != nil {
		return nil, err
	}
	return &Tokens{AccessToken: access, RefreshToken: refresh, ExpiresIn: int(s.accessTTL.Seconds())}, nil
}

func (s *Service) nowTime() model.Time { return model.FromTime(s.now()) }

// hashPassword 算出密码存进库里的哈希。
func hashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword(digest(password), bcryptCost)
	return string(h), err
}

// verifyPassword 判断 password 是不是库里存的那个密码。
func verifyPassword(stored, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(stored), digest(password)) == nil
}

// digest 是交给 bcrypt 的输入：密码的 SHA-256，写成 44 个字符。
// bcrypt 自己只看每个密码的前 72 字节，先过一遍 SHA-256 之后长短的密码都整串参与计算，长度就不用限了。
func digest(password string) []byte {
	sum := sha256.Sum256([]byte(password))
	return []byte(base64.StdEncoding.EncodeToString(sum[:]))
}

// newToken 生成一个令牌：32 字节的随机数，写成 43 个字符。
func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken 算令牌的摘要。令牌很长且随机，直接用 SHA-256 就够了，不需要加盐和慢哈希。
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// BearerToken 从请求头 Authorization 里取出令牌。没有或者写法不对时返回空串。
func BearerToken(header string) string {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}
