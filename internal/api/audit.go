package api

import (
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/audit"
	"github.com/Lookfukc/job-center/internal/respond"
)

// GET /api/v1/audit?userName=&keyword=&from=&to=&page=&pageSize=：操作记录，新的在前。
// userName 精确匹配；keyword 在「做了什么」和「对谁做的」里找；from、to 限定时刻（RFC 3339，from 含、to 不含），可以只给一个。
func (a *API) listAudit(c *gin.Context) {
	page, size, ok := paging(c)
	if !ok {
		return
	}
	f := audit.Filter{
		UserName: strings.TrimSpace(c.Query("userName")),
		Action:   strings.TrimSpace(c.Query("keyword")),
		Page:     page,
		PageSize: size,
	}
	if f.From, ok = queryTime(c, "from"); !ok {
		return
	}
	if f.To, ok = queryTime(c, "to"); !ok {
		return
	}
	items, total, err := a.records.List(c.Request.Context(), f)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, listResponse{Items: items, Total: total, Page: page, PageSize: size})
}
