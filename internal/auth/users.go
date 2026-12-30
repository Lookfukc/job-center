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

// 管用户时的错误。
var (
	ErrUserNotFound = apperr.New(http.StatusNotFound, "用户不存在")
	ErrUserDisabled = apperr.New(http.StatusForbidden, "这个账号已被停用")
	ErrNameTaken    = apperr.New(http.StatusConflict, "这个用户名已经有了")
	ErrLastAdmin    = apperr.New(http.StatusBadRequest, "至少要留一个启用的管理员：最后一个管理员不能停用、降级成普通用户或删除")
	ErrSelfLockout  = apperr.New(http.StatusBadRequest, "不能停用或删除自己正登录着的账号")
)

// UserInput 是新建或修改一个用户时给的东西。新建时用户名和密码必填，其余不给用默认值；修改时没给的项不动。
type UserInput struct {
	UserName    string   `json:"userName"`
	Password    string   `json:"password"` // 新建时必填
	Role        *string  `json:"role"`     // admin 或 user；新建时不给是普通用户
	Permissions []string `json:"permissions"`
	Apps        []string `json:"apps"` // 普通用户能看的应用；不给就是都不给看
	Enabled     *bool    `json:"enabled"`
}

// List 列出全部账号，建得早的在前。
func (s *Service) List(ctx context.Context) ([]model.Admin, error) {
	var users []model.Admin
	err := s.db.WithContext(ctx).Order("created, id").Find(&users).Error
	return users, err
}

// Find 按编号取一个账号。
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

// Create 新建一个账号。部署后第一次启动建的那个账号是管理员（见 Bootstrap），之后新建的默认是普通用户。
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

// Update 改一个账号的角色、菜单权限、应用权限、启停、密码，没给的项不动。停用一个账号、改了它的密码，它所有的登录立刻失效。
func (s *Service) Update(ctx context.Context, id uint64, in UserInput) (*model.Admin, error) {
	if in.Role != nil && !validRole(*in.Role) {
		return nil, errBadRole
	}
	// 密码那一栏是空的算不改（页面上不改密码时不送）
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
			// 管理员不受菜单权限和应用权限的限制；角色一栏还空着的老账号顺手补上
			next.Role, next.Permissions, next.Apps = model.RoleAdmin, model.EncodeList(nil), model.EncodeList(nil)
		} else {
			perms, apps := in.Permissions, in.Apps
			if perms == nil {
				perms = model.DecodeList(cur.Permissions) // 没存过的是空的，下面按默认的算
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
		// 停用、改密码之后，原来登录着的都不算数了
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

// ResetPassword 给一个账号换密码，它所有的登录立刻失效。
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

// Delete 删掉一个账号和它的全部登录。启用的最后一个管理员删不掉。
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
		// 删掉之后这个账号就不在了：按「它被停用」算，看还剩不剩管理员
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

var errBadRole = apperr.New(http.StatusBadRequest, "角色只能是 admin（管理员）或 user（普通用户）")

func validRole(role string) bool { return role == model.RoleAdmin || role == model.RoleUser }

// grants 按角色算出要存进库里的功能和应用的清单：管理员的这两栏是空的，普通用户的理一遍。返回的 err 对应 400。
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

// lockEnabled 把启用着的账号这些行锁住：接下来数「还有几个管理员」时，并发的修改得等这一笔改完。
func lockEnabled(tx *gorm.DB) error {
	var ids []uint64
	return tx.Model(&model.Admin{}).Clauses(clause.Locking{Strength: "UPDATE"}).Where("enabled = ?", true).Pluck("id", &ids).Error
}

// keepAdmin 确认 id 这个账号改成 next 之后，还有启用的管理员。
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
