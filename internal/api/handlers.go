package api

import (
	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// adminView 是接口返回的用户信息。
type adminView struct {
	ID          uint64     `json:"id"`
	UserName    string     `json:"userName"`
	Role        string     `json:"role"` // admin：管理员；user：普通用户
	Enabled     bool       `json:"enabled"`
	Permissions []string   `json:"permissions"` // 普通用户拥有的菜单权限；管理员为空数组
	Apps        []string   `json:"apps"`        // 普通用户可见的应用；管理员为空数组（可见全部应用）
	CreatedAt   model.Time `json:"createdAt"`
	UpdatedAt   model.Time `json:"updatedAt"`
}

func viewAdmin(a *model.Admin) adminView {
	perms, apps := []string{}, []string{}
	role := model.RoleAdmin
	if !a.IsAdmin() {
		role = model.RoleUser
		perms, apps = model.DecodeList(a.Permissions), model.DecodeList(a.Apps)
		if perms == nil {
			perms = []string{}
		}
		if apps == nil {
			apps = []string{}
		}
	}
	return adminView{
		ID: a.ID, UserName: a.Username, Role: role, Enabled: a.Enabled, Permissions: perms, Apps: apps,
		CreatedAt: a.Created, UpdatedAt: a.Updated,
	}
}

type loginRequest struct {
	UserName string `json:"userName"`
	Password string `json:"password"`
}

// tokensResponse 是登录、刷新成功后返回的令牌对。
type tokensResponse struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	TokenType    string    `json:"token_type"` // 固定为 Bearer
	ExpiresIn    int       `json:"expires_in"` // 访问令牌的有效秒数
	Admin        adminView `json:"admin"`
}

type refreshTokenRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type changePasswordRequest struct {
	OldPassword string `json:"oldPassword"`
	NewPassword string `json:"newPassword"`
}

// POST /api/v1/auth/login：以用户名和密码换取令牌对。
func (a *API) login(c *gin.Context) {
	var req loginRequest
	if !respond.Bind(c, &req) {
		return
	}
	name := clip(req.UserName, 64) // 未登录时提交的用户名不可信：写进日志和操作记录前先截短
	a.operate(c, Entry{Module: model.ModuleAuth, Operation: model.OpLogin, Description: "登录", UserName: name, Params: map[string]any{"userName": name}})
	admin, tokens, err := a.auth.Login(c.Request.Context(), req.UserName, req.Password, c.ClientIP())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.operate(c, Entry{Module: model.ModuleAuth, Operation: model.OpLogin, Description: "登录", UserID: admin.ID, UserName: admin.Username, Params: map[string]any{"userName": admin.Username}})
	respond.OK(c, tokensResponse{
		AccessToken:  tokens.AccessToken,
		RefreshToken: tokens.RefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    tokens.ExpiresIn,
		Admin:        viewAdmin(admin),
	})
}

// POST /api/v1/auth/refresh：以刷新令牌换取新的令牌对。
func (a *API) refresh(c *gin.Context) {
	var req refreshTokenRequest
	if !respond.Bind(c, &req) {
		return
	}
	admin, tokens, err := a.auth.Refresh(c.Request.Context(), req.RefreshToken, c.ClientIP())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, tokensResponse{
		AccessToken:  tokens.AccessToken,
		RefreshToken: tokens.RefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    tokens.ExpiresIn,
		Admin:        viewAdmin(admin),
	})
}

// POST /api/v1/auth/logout：作废令牌对。请求体可附带 refresh_token；
// 未提供时只作废请求头中的访问令牌及其配对的刷新令牌。
func (a *API) logout(c *gin.Context) {
	var req refreshTokenRequest
	_ = c.ShouldBindJSON(&req) // 请求体可选
	if err := a.auth.Logout(c.Request.Context(), auth.BearerToken(c.GetHeader("Authorization")), req.RefreshToken); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, nil)
}

// GET /api/v1/auth/profile：当前登录用户及其角色、菜单权限、应用权限；控制台据此决定菜单和按钮的显示。
func (a *API) profile(c *gin.Context) {
	respond.OK(c, viewAdmin(auth.Admin(c)))
}

// PUT /api/v1/auth/password：修改当前登录用户的密码。修改后所有登录失效，需要重新登录。
func (a *API) changePassword(c *gin.Context) {
	var req changePasswordRequest
	if !respond.Bind(c, &req) {
		return
	}
	admin := auth.Admin(c)
	a.operate(c, Entry{Module: model.ModuleAuth, Operation: model.OpPassword, Description: "修改密码"})
	if err := a.auth.ChangePassword(c.Request.Context(), admin, req.OldPassword, req.NewPassword); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, nil)
}

type systemInfo struct {
	Version    string     `json:"version"`
	GoVersion  string     `json:"goVersion"`
	StartedAt  model.Time `json:"startedAt"`
	ServerTime model.Time `json:"serverTime"`
	DBDriver   string     `json:"dbDriver"`
	Leader     bool       `json:"leader"` // 当前实例是否为调度主实例
}

// GET /api/v1/system/info：中心的运行信息，供控制台的「系统信息」使用。
func (a *API) systemInfo(c *gin.Context) {
	leader := true
	if a.Leader != nil {
		leader = a.Leader()
	}
	respond.OK(c, systemInfo{
		Version:    a.version,
		GoVersion:  a.goVersion,
		StartedAt:  model.FromTime(a.started),
		ServerTime: model.Now(),
		DBDriver:   config.DriverName(a.cfg.Database),
		Leader:     leader,
	})
}
