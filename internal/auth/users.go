package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
)

// 管理用户时的错误。
var (
	ErrUserNotFound = apperr.New(http.StatusNotFound, "用户不存在")
	ErrUserDisabled = apperr.New(http.StatusForbidden, "用户已停用")
	ErrNameTaken    = apperr.New(http.StatusConflict, "用户名已存在")
	ErrLastAdmin    = apperr.New(http.StatusBadRequest, "至少保留一个启用的管理员：最后一个管理员不可停用、降级为普通用户或删除")
	ErrSelfLockout  = apperr.New(http.StatusBadRequest, "不可停用或删除当前登录的用户")
)

// UserInput 是新建或修改用户时的输入。新建时用户名和密码必填，其余未提供时使用默认值；修改时未提供的项不变。
type UserInput struct {
	UserName    string   `json:"userName"`
	Password    string   `json:"password"` // 新建时必填
	Role        *string  `json:"role"`     // admin 或 user；新建时未提供则为普通用户
	Permissions []string `json:"permissions"`
	Apps        []string `json:"apps"` // 普通用户可查看的应用；未提供时不可查看任何应用
	Enabled     *bool    `json:"enabled"`
}

// List 按用户名升序分页列出用户，返回当前页的用户和用户总数。
// keyword 非空时仅列出用户名包含该关键字的用户，不区分大小写。
func (s *Service) List(ctx context.Context, keyword string, page, size int) ([]model.Admin, int64, error) {
	q := s.db.WithContext(ctx).Model(&model.Admin{})
	if keyword = strings.ToLower(strings.TrimSpace(keyword)); keyword != "" {
		pat := "%" + escapeLike(keyword) + "%"
		q = q.Where("LOWER(username) LIKE ? ESCAPE ?", pat, likeEscape)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var users []model.Admin
	err := q.Order("username, id").Offset((page - 1) * size).Limit(size).Find(&users).Error
	return users, total, err
}

// Options 列出全部用户的编号、用户名和启用状态，按用户名升序，供下拉框使用。
func (s *Service) Options(ctx context.Context) ([]model.Admin, error) {
	var users []model.Admin
	err := s.db.WithContext(ctx).Select("id", "username", "enabled").Order("username, id").Find(&users).Error
	return users, err
}

// likeEscape 是 LIKE 使用的转义符，写在 escapeLike 转义后的 % 和 _ 之前。
// 它通过参数传给数据库，不拼入 SQL 文本：反斜杠写入 SQL 文本时 MySQL 将其视为字符串内的转义符，
// 同一条 SQL 在 MySQL 上会返回语法错误。
const likeEscape = `\`

// escapeLike 使字符串中的 % 和 _ 在 LIKE 中按字面匹配：在其前面加上 likeEscape，likeEscape 本身重复一次。
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, likeEscape, likeEscape+likeEscape)
	return strings.ReplaceAll(strings.ReplaceAll(s, "%", likeEscape+"%"), "_", likeEscape+"_")
}

// Find 按编号查询用户。
func (s *Service) Find(ctx context.Context, id uint64) (*model.Admin, error) {
	var user model.Admin
	if err := s.db.WithContext(ctx).First(&user, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

// Create 新建用户。部署后首次启动创建的用户是管理员（见 Bootstrap），之后新建的用户默认为普通用户。
func (s *Service) Create(ctx context.Context, in UserInput) (*model.Admin, error) {
	username := strings.ToLower(strings.TrimSpace(in.UserName))
	if err := model.CheckAdminUser(username); err != nil {
		return nil, apperr.BadRequest("用户名不合法：%s", err.Error())
	}
	if err := model.CheckPassword(in.Password); err != nil {
		return nil, apperr.BadRequest("密码不合法：%s", err.Error())
	}
	role := model.RoleUser
	if in.Role != nil {
		role = *in.Role
	}
	perms, apps, err := s.grants(role, in.Permissions, in.Apps)
	if err != nil {
		return nil, err
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	user := &model.Admin{
		Username: username, PasswordHash: string(hash), Role: role, Permissions: perms, Apps: apps,
		Enabled: true, Created: now, Updated: now,
	}
	if err := s.db.WithContext(ctx).Create(user).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrNameTaken
		}
		return nil, err
	}
	return user, nil
}

// Update 修改用户的角色、菜单权限、应用权限、启用状态、密码，未提供的项不变。停用用户或修改密码后，其全部会话立即失效。
func (s *Service) Update(ctx context.Context, id uint64, in UserInput) (*model.Admin, error) {
	if in.Role != nil && !validRole(*in.Role) {
		return nil, errBadRole
	}
	// 密码为空表示不修改（控制台不修改密码时不提交该字段）
	newHash := ""
	if in.Password != "" {
		if err := model.CheckPassword(in.Password); err != nil {
			return nil, apperr.BadRequest("新密码不合法：%s", err.Error())
		}
		hash, err := hashPassword(in.Password)
		if err != nil {
			return nil, err
		}
		newHash = string(hash)
	}
	var out *model.Admin
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockEnabled(tx); err != nil {
			return err
		}
		var cur model.Admin
		if err := tx.First(&cur, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		next := cur
		if in.Role != nil {
			next.Role = *in.Role
		}
		if in.Enabled != nil {
			next.Enabled = *in.Enabled
		}
		if next.IsAdmin() {
			// 管理员不受菜单权限和应用权限限制；同时补齐角色列为空的旧用户
			next.Role, next.Permissions, next.Apps = model.RoleAdmin, model.EncodeList(nil), model.EncodeList(nil)
		} else {
			perms, apps := in.Permissions, in.Apps
			if perms == nil {
				perms = model.DecodeList(cur.Permissions) // 未存储过时为空，下方按默认值处理
			}
			if apps == nil {
				apps = model.DecodeList(cur.Apps)
			}
			p, a, err := s.grants(next.Role, perms, apps)
			if err != nil {
				return err
			}
			next.Permissions, next.Apps = p, a
		}
		if err := keepAdmin(tx, id, next); err != nil {
			return err
		}
		cols := map[string]any{"role": next.Role, "permissions": next.Permissions, "apps": next.Apps, "enabled": next.Enabled, "updated": s.nowTime()}
		if newHash != "" {
			cols["password_hash"] = newHash
		}
		if err := tx.Model(&model.Admin{}).Where("id = ?", id).Updates(cols).Error; err != nil {
			return err
		}
		// 停用或修改密码后，原有会话全部失效
		if (cur.Enabled && !next.Enabled) || newHash != "" {
			if err := tx.Where("admin_id = ?", id).Delete(&model.Session{}).Error; err != nil {
				return err
			}
		}
		out = &next
		return nil
	})
	return out, err
}

// ResetPassword 重置用户密码，其全部会话立即失效。
func (s *Service) ResetPassword(ctx context.Context, id uint64, newPassword string) error {
	if err := model.CheckPassword(newPassword); err != nil {
		return apperr.BadRequest("新密码不合法：%s", err.Error())
	}
	hash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.Admin{}).Where("id = ?", id).Updates(map[string]any{"password_hash": hash, "updated": s.nowTime()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrUserNotFound
		}
		return tx.Where("admin_id = ?", id).Delete(&model.Session{}).Error
	})
}

// Delete 删除用户及其全部会话。最后一个启用的管理员不可删除。
func (s *Service) Delete(ctx context.Context, id uint64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockEnabled(tx); err != nil {
			return err
		}
		var cur model.Admin
		if err := tx.First(&cur, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		// 删除后该用户不再存在：按「已停用」处理，检查是否仍有启用的管理员
		after := cur
		after.Enabled = false
		if err := keepAdmin(tx, id, after); err != nil {
			return err
		}
		if err := tx.Where("admin_id = ?", id).Delete(&model.Session{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Admin{}, id).Error
	})
}

var errBadRole = apperr.New(http.StatusBadRequest, "角色仅支持 admin（管理员）或 user（普通用户）")

func validRole(role string) bool { return role == model.RoleAdmin || role == model.RoleUser }

// grants 按角色计算要存储的功能和应用清单：管理员的这两列为空，普通用户的清单经整理后存储。返回的 err 对应 400。
func (s *Service) grants(role string, perms, apps []string) (string, string, error) {
	if role == model.RoleAdmin {
		return model.EncodeList(nil), model.EncodeList(nil), nil
	}
	if !validRole(role) {
		return "", "", errBadRole
	}
	if perms == nil {
		perms = model.DefaultPerms()
	}
	perms, err := model.NormalizePerms(perms)
	if err != nil {
		return "", "", apperr.BadRequest("%s", err.Error())
	}
	seen := map[string]bool{}
	var unique []string
	for _, app := range apps {
		app = strings.TrimSpace(app)
		if !model.ValidName(app) {
			return "", "", apperr.BadRequest("应用名 %s 不合法：%s", app, model.NameRule)
		}
		if !seen[app] {
			seen[app] = true
			unique = append(unique, app)
		}
	}
	return model.EncodeList(perms), model.EncodeList(unique), nil
}

// lockEnabled 锁定已启用的用户行：使后续统计「启用的管理员数量」时，并发修改须等待本次事务完成。
func lockEnabled(tx *gorm.DB) error {
	var ids []uint64
	return tx.Model(&model.Admin{}).Clauses(clause.Locking{Strength: "UPDATE"}).Where("enabled = ?", true).Pluck("id", &ids).Error
}

// keepAdmin 确认用户 id 变更为 next 之后仍存在启用的管理员。
func keepAdmin(tx *gorm.DB, id uint64, next model.Admin) error {
	if next.Enabled && next.IsAdmin() {
		return nil
	}
	var others int64
	if err := tx.Model(&model.Admin{}).
		Where("id <> ? AND enabled = ? AND (role = ? OR role = '')", id, true, model.RoleAdmin).Count(&others).Error; err != nil {
		return err
	}
	if others == 0 {
		return ErrLastAdmin
	}
	return nil
}
