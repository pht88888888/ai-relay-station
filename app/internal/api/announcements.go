package api

import (
	"net/http"
	"strings"

	"relay/internal/store"
)

var announcementLevels = map[string]bool{"info": true, "success": true, "warn": true, "danger": true}

// HandleAnnouncementList 用户端：已发布且未过期的公告 + 未读数。
func (s *Server) HandleAnnouncementList(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	list, err := s.App.Store().LiveAnnouncements(u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取通知失败")
		return
	}
	unread := 0
	for _, a := range list {
		if !a.Read {
			unread++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list, "unread": unread})
}

// HandleAnnouncementRead 标记已读；ids 为空表示全部已读。
func (s *Server) HandleAnnouncementRead(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	var req struct {
		IDs []int64 `json:"ids"`
		All bool    `json:"all"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	ids := req.IDs
	if req.All {
		ids = nil
	}
	if err := s.App.Store().MarkAnnouncementsRead(u.ID, ids); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleAdminAnnouncementList 管理端：包含草稿与已下线，附已读人数。
func (s *Server) HandleAdminAnnouncementList(w http.ResponseWriter, r *http.Request) {
	list, err := s.App.Store().AllAnnouncements()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取失败")
		return
	}
	var published, drafts int
	for _, a := range list {
		switch a.Status {
		case 1:
			published++
		case 0:
			drafts++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list, "published": published, "drafts": drafts})
}

// HandleAdminAnnouncementSave 新建或更新公告。
func (s *Server) HandleAdminAnnouncementSave(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	var req struct {
		ID        int64  `json:"id"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		Level     string `json:"level"`
		Status    int    `json:"status"`
		Pinned    bool   `json:"pinned"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	title := strings.TrimSpace(req.Title)
	body := strings.TrimSpace(req.Body)
	if title == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "标题不能为空")
		return
	}
	if len([]rune(title)) > 60 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "标题最多 60 个字")
		return
	}
	if len([]rune(body)) > 4000 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "正文最多 4000 个字")
		return
	}
	if !announcementLevels[req.Level] {
		req.Level = "info"
	}
	if req.Status != 0 && req.Status != 1 && req.Status != 2 {
		req.Status = 0
	}
	if req.Status == 1 && body == "" && title != "" {
		// 允许只发标题的短通知，这里不做拦截，仅保留占位说明
		_ = body
	}
	id, err := s.App.Store().SaveAnnouncement(store.Announcement{
		ID:        req.ID,
		Title:     title,
		Body:      body,
		Level:     req.Level,
		Status:    req.Status,
		Pinned:    req.Pinned,
		ExpiresAt: req.ExpiresAt,
		CreatedBy: u.ID,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) HandleAdminAnnouncementDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
	}
	if err := jsonBody(r, &req); err != nil || req.ID == 0 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if err := s.App.Store().DeleteAnnouncement(req.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
