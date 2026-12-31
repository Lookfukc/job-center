// Package auth 负责控制台的登录：用户的账号密码、访问令牌的发放与校验。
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

// BcryptCost 是密码哈希的强度（2 的幂次轮）。增大后更抗暴力破解，但每次登录更慢。测试中可调低以缩短用时。
var BcryptCost = 12

// 登录相关的错误。
var (
	ErrInvalidCredentials = apperr.New(http.StatusUnauthorized, "用户名或密码不正确")   // 不区分是哪一项不正确
	ErrInvalidToken       = apperr.New(http.StatusUnauthorized, "登录已失效，请重新登录") // 令牌不存在、已过期或已注销
	ErrWrongPassword      = apperr.New(http.StatusBadRequest, "原密码不正确")        // 修改密码时使用
	ErrSamePassword       = apperr.New(http.StatusBadRequest, "新密码不可与原密码相同")   // 修改密码时使用
)

// Service 是登录服务。
type Service struct {
	db         *gorm.DB
	accessTTL  time.Duration
	refreshTTL time.Duration
	now        func() time.Time
	dummyHash  string // 用户不存在时以该值执行一次比较，使响应耗时与用户存在时一致，无法据此判断用户名是否存在
}

// Tokens 是一次登录发放的一对令牌。
type Tokens struct {
	AccessToken  string // 用于调用接口
	RefreshToken string // 仅用于换取新的一对令牌
	ExpiresIn    int    // 访问令牌的过期秒数
}

// 访问令牌和刷新令牌的有效期。访问令牌用于调用接口，过期后用刷新令牌换取新的一对令牌。
const (
	DefaultAccessTTL  = 2 * time.Hour
	DefaultRefreshTTL = 7 * 24 * time.Hour
)

// New 创建登录服务。accessTTL、refreshTTL 是访问令牌和刷新令牌的有效期，通常使用 DefaultAccessTTL、DefaultRefreshTTL。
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

// Bootstrap 在数据库中没有用户时，使用配置中的账号和密码创建第一个用户（管理员），返回是否实际创建。
// 已有用户时不做任何操作：之后修改配置中的账号密码不影响数据库中的用户。
func (s *Service) Bootstrap(ctx context.Context, username, password string) (bool, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if err := model.CheckAdminUser(username); err != nil {
		return false, errors.New("admin_user 不合法：" + err.Error())
	}
	if err := model.CheckPassword(password); err != nil {
		return false, errors.New("admin_password 不合法：" + err.Error())
	}
	// 旧版本升级后角色列为空：旧版本中可登录的用户均为管理员，在此补齐角色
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
		return false, nil // 另一个中心实例已创建同一用户
	}
	return err == nil, err
}

// Login 校验用户名和密码并发放一对令牌。ip 是本次登录的来源地址，仅记录在会话中。
// 不限制失败次数：无论失败多少次均可继续尝试。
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

// Refresh 用刷新令牌换取新的一对令牌，旧的一对随之作废。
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

// Authenticate 校验访问令牌并返回其所属的用户。令牌无效时返回的 err 对应 401。
func (s *Service) Authenticate(ctx context.Context, accessToken string) (*model.Admin, error) {
	admin, _, err := s.lookup(ctx, accessToken, model.KindAccess)
	return admin, err
}

// Logout 作废一对令牌：accessToken 是请求头中的访问令牌，refreshToken 是控制台保存的刷新令牌，可仅提供其中一个。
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

// ChangePassword 修改用户 a 的密码并作废其全部会话；修改后须重新登录。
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

// CleanExpired 删除已过期的令牌，返回删除的数量。定时调用，避免会话表持续增长。
func (s *Service) CleanExpired(ctx context.Context) (int64, error) {
	res := s.db.WithContext(ctx).Where("expires <= ?", s.nowTime()).Delete(&model.Session{})
	return res.RowsAffected, res.Error
}

// lookup 按令牌查找会话和用户。令牌不存在、已过期或用户已删除时均视为无效。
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
		// 已停用的用户：其会话应在停用时已被清除，此处再次清理以确保一致
		_ = s.db.WithContext(ctx).Where("admin_id = ?", admin.ID).Delete(&model.Session{}).Error
		return nil, nil, errDisabledSession
	}
	return admin, sess, nil
}

// errDisabledSession 是使用已停用用户的令牌调用接口时返回的错误：按登录失效处理，控制台会跳转到登录页。
var errDisabledSession = apperr.New(http.StatusUnauthorized, "用户已停用")

// issue 发放一对令牌并写入数据库。
func (s *Service) issue(ctx context.Context, adminID uint64, ip string) (*Tokens, error) {
	return s.issueOn(s.db.WithContext(ctx), adminID, ip)
}

// issueOn 是 issue 的主体，在给定的 db（可以为事务）上写入会话。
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

// hashPassword 计算密码的存储哈希。
func hashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword(digest(password), BcryptCost)
	return string(h), err
}

// verifyPassword 判断 password 是否与存储的哈希匹配。
func verifyPassword(stored, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(stored), digest(password)) == nil
}

// digest 是传给 bcrypt 的输入：密码的 SHA-256，编码为 44 个字符。
// bcrypt 只处理每个密码的前 72 字节；先计算 SHA-256 后，任意长度的密码均整体参与计算，因此无需限制长度。
func digest(password string) []byte {
	sum := sha256.Sum256([]byte(password))
	return []byte(base64.StdEncoding.EncodeToString(sum[:]))
}

// newToken 生成一个令牌：32 字节随机数，编码为 43 个字符。
func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken 计算令牌的摘要。令牌足够长且随机，直接使用 SHA-256 即可，无需加盐和慢哈希。
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// BearerToken 从 Authorization 请求头中提取令牌。缺失或格式不正确时返回空串。
func BearerToken(header string) string {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}
