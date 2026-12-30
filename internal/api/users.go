package api

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// GET /api/v1/users：全部账号。只有管理员能调。
func (a *API) listUsers(c *gin.Context) {
	users, err := a.auth.List(c.Request.Context())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	items := make([]adminView, 0, len(users))
	for i := range users {
		items = append(items, viewAdmin(&users[i]))
	}
	respond.OK(c, items)
}

// POST /api/v1/users：新建一个账号。部署后第一次启动建的那个账号是管理员，这里新建的默认是普通用户。
func (a *API) createUser(c *gin.Context) {
	var req auth.UserInput
	if !respond.Bind(c, &req) {
		return
	}
	user, err := a.auth.Create(c.Request.Context(), req)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "新建了用户", "userName", user.Username, "role", roleOf(user))
	respond.OK(c, viewAdmin(user))
}

// PUT /api/v1/users/:id：改一个账号的角色、功能勾选、应用范围、启停。请求体里给了的项被改，没给的不动。
// 停用一个账号，它所有的登录立刻失效。
func (a *API) updateUser(c *gin.Context) {
	id, ok := userIDParam(c)
	if !ok {
		return
	}
	var req auth.UserInput
	if !respond.Bind(c, &req) {
		return
	}
	if id == auth.Admin(c).ID && req.Enabled != nil && !*req.Enabled {
		respond.Fail(c, nil, auth.ErrSelfLockout)
		return
	}
	user, err := a.auth.Update(c.Request.Context(), id, req)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "修改了用户", "userName", user.Username, "role", roleOf(user), "enabled", user.Enabled)
	respond.OK(c, viewAdmin(user))
}

type resetPasswordRequest struct {
	NewPassword string `json:"newPassword" binding:"required"`
}

// POST /api/v1/users/:id/password：给一个账号重置密码，它所有的登录立刻失效。
func (a *API) resetPassword(c *gin.Context) {
	id, ok := userIDParam(c)
	if !ok {
		return
	}
	var req resetPasswordRequest
	if !respond.Bind(c, &req) {
		return
	}
	user, err := a.auth.Find(c.Request.Context(), id)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	if err := a.auth.ResetPassword(c.Request.Context(), id, req.NewPassword); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "重置了用户的密码", "userName", user.Username)
	respond.OK(c, nil)
}

// DELETE /api/v1/users/:id：删掉一个账号和它的全部登录。启用的最后一个管理员删不掉。
func (a *API) deleteUser(c *gin.Context) {
	id, ok := userIDParam(c)
	if !ok {
		return
	}
	if id == auth.Admin(c).ID {
		respond.Fail(c, nil, auth.ErrSelfLockout)
		return
	}
	user, err := a.auth.Find(c.Request.Context(), id)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	if err := a.auth.Delete(c.Request.Context(), id); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "删除了用户", "userName", user.Username)
	respond.OK(c, nil)
}

// userIDParam 读地址里的用户编号；不合法的直接回 400。
func userIDParam(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		respond.Fail(c, nil, apperr.BadRequest("用户编号不合法"))
		return 0, false
	}
	return id, true
}

// roleOf 是接口里账号的角色：管理员，或者普通用户。
func roleOf(a *model.Admin) string {
	if a.IsAdmin() {
		return model.RoleAdmin
	}
	return model.RoleUser
}
