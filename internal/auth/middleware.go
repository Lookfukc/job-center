package auth

import (
	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// adminKey 是 gin 上下文中存储本次请求用户的键。
const adminKey = "job-center/admin"

// Middleware 是控制台接口的登录校验：请求头 Authorization 携带有效访问令牌时放行，
// 否则返回 401。放行后可通过 Admin 获取本次请求的用户。
func (s *Service) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		admin, err := s.Authenticate(c.Request.Context(), BearerToken(c.GetHeader("Authorization")))
		if err != nil {
			respond.Fail(c, nil, err)
			c.Abort()
			return
		}
		c.Set(adminKey, admin)
		c.Next()
	}
}

// Admin 返回本次请求的用户。仅在挂载了 Middleware 的接口中可用。
func Admin(c *gin.Context) *model.Admin {
	admin, _ := c.Get(adminKey)
	a, _ := admin.(*model.Admin)
	return a
}
