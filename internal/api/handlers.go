package api

import (
	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// adminView 是接口里管理员的写法。
type adminView struct {
	ID        uint64     `json:"id"`
	UserName  string     `json:"userName"`
	CreatedAt model.Time `json:"createdAt"`
}

func viewAdmin(a *model.Admin) adminView {
	return adminView{ID: a.ID, UserName: a.Username, CreatedAt: a.Created}
}

type loginRequest struct {
	UserName string `json:"userName"`
	Password string `json:"password"`
}

// tokensResponse 是登录、刷新成功后发回的一对令牌。
type tokensResponse struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	TokenType    string    `json:"token_type"` // 固定是 Bearer
	ExpiresIn    int       `json:"expires_in"` // 访问令牌多少秒后过期
	Admin        adminView `json:"admin"`
}

type refreshTokenRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type changePasswordRequest struct {
	OldPassword string `json:"oldPassword"`
	NewPassword string `json:"newPassword"`
}

// POST /api/v1/auth/login：用用户名和密码换一对令牌。
func (a *API) login(c *gin.Context) {
	var req loginRequest
	if !respond.Bind(c, &req) {
		return
	}
	admin, tokens, err := a.auth.Login(c.Request.Context(), req.UserName, req.Password, c.ClientIP())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.log.Info("管理员登录", "user", admin.Username, "ip", c.ClientIP())
	respond.OK(c, tokensResponse{
		AccessToken:  tokens.AccessToken,
		RefreshToken: tokens.RefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    tokens.ExpiresIn,
		Admin:        viewAdmin(admin),
	})
}

// POST /api/v1/auth/refresh：用刷新令牌换一对新的令牌。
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

// POST /api/v1/auth/logout：作废这对令牌。请求体里可以带上 refresh_token；不带就只作废请求头里的访问令牌和与它配对的那个。
func (a *API) logout(c *gin.Context) {
	var req refreshTokenRequest
	_ = c.ShouldBindJSON(&req) // 可以没有请求体
	if err := a.auth.Logout(c.Request.Context(), auth.BearerToken(c.GetHeader("Authorization")), req.RefreshToken); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, nil)
}

// GET /api/v1/auth/profile：当前登录的管理员。
func (a *API) profile(c *gin.Context) {
	respond.OK(c, viewAdmin(auth.Admin(c)))
}

// PUT /api/v1/auth/password：改当前登录管理员的密码。改完所有登录都失效，要重新登录。
func (a *API) changePassword(c *gin.Context) {
	var req changePasswordRequest
	if !respond.Bind(c, &req) {
		return
	}
	admin := auth.Admin(c)
	if err := a.auth.ChangePassword(c.Request.Context(), admin, req.OldPassword, req.NewPassword); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.log.Info("管理员修改了密码", "user", admin.Username, "ip", c.ClientIP())
	respond.OK(c, nil)
}

type systemInfo struct {
	Version       string     `json:"version"`
	GoVersion     string     `json:"goVersion"`
	StartedAt     model.Time `json:"startedAt"`
	ServerTime    model.Time `json:"serverTime"`
	DBDriver      string     `json:"dbDriver"`
	AutoCreate    bool       `json:"autoCreate"`
	RetentionDays int        `json:"retentionDays"`
	Leader        bool       `json:"leader"` // 这个实例是不是调度主实例
}

// GET /api/v1/system/info：中心的运行信息，页面的「系统信息」用它。
func (a *API) systemInfo(c *gin.Context) {
	leader := true
	if a.Leader != nil {
		leader = a.Leader()
	}
	respond.OK(c, systemInfo{
		Version:       a.version,
		GoVersion:     a.goVersion,
		StartedAt:     model.FromTime(a.started),
		ServerTime:    model.Now(),
		DBDriver:      config.DriverName(a.cfg.Database),
		AutoCreate:    a.cfg.AutoCreate,
		RetentionDays: a.cfg.RetentionDays,
		Leader:        leader,
	})
}
