package api

import (
	"net/http"
	"strconv"
	"strings"
)

// HandlePublicSite 暴露给未登录访客的站点配置：登录页/注册页据此决定展示什么。
// 只放「不影响安全」的字段，绝不返回密钥、渠道、用户等数据。
func (s *Server) HandlePublicSite(w http.ResponseWriter, r *http.Request) {
	snap := s.App.Snap()
	name := strings.TrimSpace(snap.Option("site.name", ""))
	if name == "" {
		name = "啾灵"
	}
	newUserQuota, _ := strconv.ParseInt(snap.Option("register.gift_quota", "0"), 10, 64)
	writeJSON(w, http.StatusOK, map[string]any{
		"site": map[string]any{
			"name":             name,
			"register_enabled": snap.Option("register.enabled", "true") == "true",
			// 注册赠送额度（µ$），前端用来在注册页提示；0 表示不赠送
			"gift_quota":    newUserQuota,
			"default_group": snap.Option("default.group", ""),
		},
	})
}
