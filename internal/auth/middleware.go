package auth

import (
	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// gin 上下文里存这次请求的管理员用的键。
const adminKey = "job-center/admin"

// Middleware 是控制台接口的登录校验：请求头 Authorization 里带着有效的访问令牌才放行，
// 否则回 401。放行后用 Admin 能取到这次请求的管理员。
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

// Admin 返回这次请求的管理员。只能在挂了 Middleware 的接口里用。
func Admin(c *gin.Context) *model.Admin {
	admin, _ := c.Get(adminKey)
	a, _ := admin.(*model.Admin)
	return a
}
