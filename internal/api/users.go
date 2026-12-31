package api

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// GET /api/v1/users?page=&pageSize=&keyword=：分页列出用户，按用户名升序；keyword 在用户名中模糊匹配，
// 不区分大小写。响应为 listResponse，items 中每一项与单个用户接口相同。仅管理员可调用。
func (a *API) listUsers(c *gin.Context) {
	page, size, ok := paging(c)
	if !ok {
		return
	}
	users, total, err := a.auth.List(c.Request.Context(), c.Query("keyword"), page, size)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	items := make([]adminView, 0, len(users))
	for i := range users {
		items = append(items, viewAdmin(&users[i]))
	}
	respond.OK(c, listResponse{Items: items, Total: total, Page: page, PageSize: size})
}

// userOption 是下拉框使用的用户最小信息。
type userOption struct {
	UserName string `json:"userName"`
	Enabled  bool   `json:"enabled"`
}

// GET /api/v1/users/options：全部用户的最小清单（用户名、启用状态），按用户名升序，供下拉框使用。仅管理员可调用。
func (a *API) userOptions(c *gin.Context) {
	users, err := a.auth.Options(c.Request.Context())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	items := make([]userOption, 0, len(users))
	for i := range users {
		items = append(items, userOption{UserName: users[i].Username, Enabled: users[i].Enabled})
	}
	respond.OK(c, items)
}

// GET /api/v1/users/:id：按编号获取用户，结构与列表中的每一项相同。仅管理员可调用。
func (a *API) getUser(c *gin.Context) {
	id, ok := userIDParam(c)
	if !ok {
		return
	}
	user, err := a.auth.Find(c.Request.Context(), id)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, viewAdmin(user))
}

// POST /api/v1/users：创建用户。部署后首次启动时创建的用户为管理员，此处创建的用户默认为普通用户。
func (a *API) createUser(c *gin.Context) {
	var req auth.UserInput
	if !respond.Bind(c, &req) {
		return
	}
	a.operate(c, Entry{Module: model.ModuleUser, Operation: model.OpCreate, Description: "创建用户 " + req.UserName, Params: userParams(req)})
	user, err := a.auth.Create(c.Request.Context(), req)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, viewAdmin(user))
}

// PUT /api/v1/users/:id：修改用户的角色、菜单权限、应用权限和启用状态。
// 请求体中提供的项被修改，未提供的项保持不变。
// 停用用户后，其所有登录立即失效。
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
	a.operate(c, Entry{Module: model.ModuleUser, Operation: model.OpUpdate, Description: "修改用户", Params: userParams(req)})
	user, err := a.auth.Update(c.Request.Context(), id, req)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.operate(c, Entry{Module: model.ModuleUser, Operation: model.OpUpdate, Description: "修改用户 " + user.Username, Params: userParams(req)})
	respond.OK(c, viewAdmin(user))
}

type resetPasswordRequest struct {
	NewPassword string `json:"newPassword" binding:"required"`
}

// POST /api/v1/users/:id/password：重置用户密码，其所有登录立即失效。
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
	a.operate(c, Entry{Module: model.ModuleUser, Operation: model.OpPassword, Description: "重置用户 " + user.Username + " 的密码", Params: map[string]any{"userId": id, "userName": user.Username}})
	if err := a.auth.ResetPassword(c.Request.Context(), id, req.NewPassword); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, nil)
}

// DELETE /api/v1/users/:id：删除用户及其全部登录。最后一个启用的管理员无法被删除。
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
	a.operate(c, Entry{Module: model.ModuleUser, Operation: model.OpDelete, Description: "删除用户 " + user.Username, Params: map[string]any{"userId": id, "userName": user.Username}})
	if err := a.auth.Delete(c.Request.Context(), id); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, nil)
}

// userIDParam 从路径读取用户编号；不合法时直接返回 400。
func userIDParam(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		respond.Fail(c, nil, apperr.BadRequest("用户编号不合法"))
		return 0, false
	}
	return id, true
}

// roleOf 返回接口中用户的角色：管理员或普通用户。
func roleOf(a *model.Admin) string {
	if a.IsAdmin() {
		return model.RoleAdmin
	}
	return model.RoleUser
}

// userParams 是操作日志记录的用户参数：密码只记录是否提供，不记录明文。
func userParams(req auth.UserInput) map[string]any {
	m := map[string]any{"userName": req.UserName}
	if req.Password != "" {
		m["password"] = "******"
	}
	if req.Role != nil {
		m["role"] = *req.Role
	}
	if req.Permissions != nil {
		m["permissions"] = req.Permissions
	}
	if req.Apps != nil {
		m["apps"] = req.Apps
	}
	if req.Enabled != nil {
		m["enabled"] = *req.Enabled
	}
	return m
}
