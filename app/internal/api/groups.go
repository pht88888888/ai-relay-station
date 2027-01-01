package api

import (
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"relay/internal/store"
)

// 分类标识只允许小写字母数字与短横线下划线，便于当作 key 用。
var categoryNameRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// splitComma 把「逗号分隔」的配置字段展开成集合。
func splitComma(v string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out[part] = true
		}
	}
	return out
}

// groupPayloads 是分组在控制面的统一出参，按名称排序。
func groupPayloads(s *Server, includeHidden bool) []map[string]any {
	snap := s.App.Snap()
	names := make([]string, 0, len(snap.Groups))
	for name := range snap.Groups {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		g := snap.Groups[name]
		if g == nil || (!includeHidden && !g.Listable) {
			continue
		}
		out = append(out, map[string]any{
			"name":         g.Name,
			"display_name": g.DisplayName,
			"ratio":        g.Ratio,
			"listable":     g.Listable,
			"category":     g.Category,
			"rpm_limit":    g.RPMLimit,
			"max_context_tokens": g.MaxContextTokens,
		})
	}
	return out
}

// sortedGroups 让同一分类内的分组按显示名排序，「未分类」兜底。
func sortedGroups(groups []map[string]any) []map[string]any {
	sort.SliceStable(groups, func(i, j int) bool {
		li := groups[i]["display_name"].(string)
		if li == "" {
			li = groups[i]["name"].(string)
		}
		lj := groups[j]["display_name"].(string)
		if lj == "" {
			lj = groups[j]["name"].(string)
		}
		if li == lj {
			return groups[i]["name"].(string) < groups[j]["name"].(string)
		}
		return li < lj
	})
	return groups
}

// categoryTree 组装「分类 → 分组」两层结构；空分类不返回，未分类排在最后。
func categoryTree(s *Server, includeHidden bool) []map[string]any {
	snap := s.App.Snap()
	byCat := map[string][]map[string]any{}
	for _, g := range groupPayloads(s, includeHidden) {
		cat, _ := g["category"].(string)
		byCat[cat] = append(byCat[cat], g)
	}
	out := make([]map[string]any, 0, len(snap.Categories)+1)
	for _, c := range snap.Categories {
		groups := byCat[c.Name]
		if groups == nil {
			groups = []map[string]any{}
		}
		// 空分类对普通用户没有意义，但管理端要能看到并继续维护它。
		if len(groups) == 0 && !includeHidden {
			continue
		}
		out = append(out, map[string]any{
			"name":         c.Name,
			"display_name": c.DisplayName,
			"description":  c.Description,
			"icon":         c.Icon,
			"sort":         c.Sort,
			"groups":       sortedGroups(groups),
		})
	}
	if rest := byCat[""]; len(rest) > 0 {
		out = append(out, map[string]any{
			"name":         "",
			"display_name": "未分类",
			"description":  "还没有归到分类里的分组",
			"icon":         "🗂",
			"sort":         9999,
			"groups":       sortedGroups(rest),
		})
	}
	return out
}

// HandleGroupList 列出分组；管理员带 ?all=1 时连隐藏分组一起返回。
func (s *Server) HandleGroupList(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	all := r.URL.Query().Get("all") == "1" && u != nil && u.IsAdmin()
	writeJSON(w, http.StatusOK, map[string]any{"data": groupPayloads(s, all)})
}

// HandleGroupCategories 返回分类树，模型广场与分组选择器共用。
func (s *Server) HandleGroupCategories(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"data": categoryTree(s, u != nil && u.IsAdmin())})
}

// HandleModelMarket 是模型广场的数据源：模型定价 + 能路由到它的分组。
func (s *Server) HandleModelMarket(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	all := u != nil && u.IsAdmin()
	snap := s.App.Snap()

	// 渠道决定「哪个分组能用哪个模型」。
	modelGroups := map[string]map[string]bool{}
	for _, ch := range snap.Channels {
		models := splitComma(ch.Ch.Models)
		groups := splitComma(ch.Ch.Group)
		for m := range models {
			if modelGroups[m] == nil {
				modelGroups[m] = map[string]bool{}
			}
			for g := range groups {
				if grp := snap.Groups[g]; grp != nil && (all || grp.Listable) {
					modelGroups[m][g] = true
				}
			}
		}
	}

	names := make([]string, 0, len(snap.Models))
	for name := range snap.Models {
		names = append(names, name)
	}
	sort.Strings(names)

	// 每个模型的近期健康度：今日调用量（决定排序）+ 最近 50 次调用的结果。
	// 工具能力（/v1/tools/*，含 /v1/messages 上的服务端搜索）不计入对话模型的健康度。
	stats := s.modelHealthStats(names, modelGroups)

	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		mr := snap.Models[name]
		if mr == nil || mr.Enabled == 0 || mr.Kind == "tool" {
			continue
		}
		groups := make([]string, 0, len(modelGroups[name]))
		for g := range modelGroups[name] {
			// 分组里只要有渠道明确挂了这个模型就照实展示（旧别名只要还能路由就保留，
			// 这样「0.6 倍率官key」这类分组不会因为同组也挂了新名而被吞掉）。
			groups = append(groups, g)
		}
		sort.Strings(groups)
		st := stats[name]
		todayReq, todayOK := int64(0), int64(0)
		groupStats := map[string]any{}
		if st != nil {
			todayReq, todayOK = st.todayReq, st.todayOK
			for g, gst := range st.groups {
				recent := gst.recent
				if recent == nil {
					recent = []map[string]any{}
				}
				groupStats[g] = map[string]any{
					"today_requests": gst.todayReq,
					"today_ok":       gst.todayOK,
					"recent":         recent,
				}
			}
		}
		out = append(out, map[string]any{
			"name":              mr.Name,
			"display_name":      mr.DisplayName,
			"description":       mr.Description,
			"input_price":       mr.InputPrice,
			"output_price":      mr.OutputPrice,
			"cache_read_price":  mr.CacheReadPrice,
			"cache_write_price": mr.CacheWritePrice,
			"per_request_price": mr.PerRequestPrice,
			"tiers":             mr.Model.Tiers,
			"enabled":           mr.Enabled != 0,
			"groups":            groups,
			"today_requests":    todayReq,
			"today_ok":          todayOK,
			"group_stats":       groupStats,
		})
	}
	// 按今日使用频率从高到低排；没用过的排后面按名字。
	sort.SliceStable(out, func(i, j int) bool {
		ri := out[i]["today_requests"].(int64)
		rj := out[j]["today_requests"].(int64)
		if ri != rj {
			return ri > rj
		}
		return out[i]["name"].(string) < out[j]["name"].(string)
	})
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "categories": categoryTree(s, all)})
}

// HandleAdminGroupCategorySave 新建、更新或删除分类。
func (s *Server) HandleAdminGroupCategorySave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
		Description string `json:"description"`
		Icon        string `json:"icon"`
		Sort        int64  `json:"sort"`
		Delete      bool   `json:"delete"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if !categoryNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "分类标识只能用小写字母、数字、下划线或短横线（1–32 位）")
		return
	}
	if req.Delete {
		if err := s.App.Store().DeleteGroupCategory(name); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "删除分类失败")
			return
		}
	} else {
		display := strings.TrimSpace(req.DisplayName)
		if display == "" {
			display = name
		}
		icon := strings.TrimSpace(req.Icon)
		if runes := []rune(icon); len(runes) > 2 {
			icon = string(runes[0])
		}
		if err := s.App.Store().SaveGroupCategory(store.GroupCategory{
			Name:        name,
			DisplayName: display,
			Description: strings.TrimSpace(req.Description),
			Icon:        icon,
			Sort:        req.Sort,
		}); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "保存分类失败")
			return
		}
	}
	s.App.BumpVersion()
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleAdminGroupSave 更新分组的展示层字段，或带 create=true 新建分组。
// name 是主键；新建后不可改名，避免渠道/令牌引用悬空。
func (s *Server) HandleAdminGroupSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string   `json:"name"`
		DisplayName *string  `json:"display_name"`
		Ratio       *float64 `json:"ratio"`
		Listable    *bool    `json:"listable"`
		Category    *string  `json:"category"`
		RPMLimit    *int     `json:"rpm_limit"`
		MaxContextTokens *int `json:"max_context_tokens"`
		Create      bool     `json:"create"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请填写分组名称")
		return
	}
	// 渠道的 group 字段用逗号分隔多个分组；换行/制表符/控制字符会破坏配置与展示。
	if len([]rune(name)) > 120 || strings.ContainsAny(name, ",\r\n\t\x00") {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "分组名最多 120 个字符，且不能包含逗号、制表符或换行")
		return
	}
	snap := s.App.Snap()
	cur := snap.Groups[name]
	var next store.Group
	if req.Create {
		if cur != nil {
			writeErr(w, http.StatusConflict, "group_exists", "分组已存在，请换一个名称")
			return
		}
		next = store.Group{Name: name, DisplayName: name, Ratio: 1, Listable: true}
	} else {
		if cur == nil {
			writeErr(w, http.StatusNotFound, "not_found", "分组不存在")
			return
		}
		next = *cur
	}
	if req.DisplayName != nil {
		next.DisplayName = strings.TrimSpace(*req.DisplayName)
	}
	if req.Create && next.DisplayName == "" {
		next.DisplayName = name
	}
	if req.Ratio != nil {
		if *req.Ratio < 0 || *req.Ratio > 100 {
			writeErr(w, http.StatusBadRequest, "invalid_request_error", "倍率需要在 0–100 之间")
			return
		}
		next.Ratio = *req.Ratio
	}
	if req.Listable != nil {
		next.Listable = *req.Listable
	}
	if req.RPMLimit != nil {
		if *req.RPMLimit < 0 {
			writeErr(w, http.StatusBadRequest, "invalid_request_error", "RPM 限制不能为负数")
			return
		}
		next.RPMLimit = *req.RPMLimit
	}
	if req.MaxContextTokens != nil {
		if *req.MaxContextTokens < 0 {
			writeErr(w, http.StatusBadRequest, "invalid_request_error", "max_context_tokens 不能为负数")
			return
		}
		next.MaxContextTokens = *req.MaxContextTokens
	}
	if req.Category != nil {
		cat := strings.TrimSpace(*req.Category)
		if cat != "" {
			found := false
			for _, c := range snap.Categories {
				if c.Name == cat {
					found = true
					break
				}
			}
			if !found {
				writeErr(w, http.StatusBadRequest, "invalid_request_error", "分类不存在")
				return
			}
		}
		next.Category = cat
	}
	if req.Create {
		if err := s.App.Store().CreateGroup(next); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "创建分组失败")
			return
		}
	} else if err := s.App.Store().SaveGroup(next); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not_found", "分组不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", "保存分组失败")
		return
	}
	s.App.BumpVersion()
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// modelGroupStat 是某个模型在某个分组下的健康度：今日调用量 + 最近 50 次结果。
type modelGroupStat struct {
	todayReq int64
	todayOK  int64
	recent   []map[string]any
}

// modelHealthStat 是模型广场卡片用的健康度数据（按分组拆开，不同分组质量不同）。
type modelHealthStat struct {
	todayReq int64
	todayOK  int64
	groups   map[string]*modelGroupStat
}

// modelHealthStats 汇总每个对话模型「今日调用量」与「每个分组的最近 50 次调用结果」。
// 工具能力（endpoint 以 /v1/tools/ 开头，含服务端搜索）不算对话健康度。
func (s *Server) modelHealthStats(names []string, modelGroups map[string]map[string]bool) map[string]*modelHealthStat {
	out := map[string]*modelHealthStat{}
	db := s.App.Store().DB()

	cst := time.FixedZone("CST", 8*3600)
	now := time.Now().In(cst)
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, cst).Unix()

	// 今日调用量（模型 + 分组）。工具能力有独立的模型名（deepseek-search 等，
	// kind=tool），不会落到对话模型名下，所以这里不用再按 endpoint 过滤。
	rows, err := db.Query(`select model,coalesce("group",''),count(*),
		sum(case when status=1 then 1 else 0 end)
		from logs indexed by idx_logs_day_model_group where created_at>=?
		group by model,"group"`, dayStart)
	if err == nil {
		for rows.Next() {
			var name, group string
			var total, ok int64
			if rows.Scan(&name, &group, &total, &ok) != nil {
				continue
			}
			st := out[name]
			if st == nil {
				st = &modelHealthStat{groups: map[string]*modelGroupStat{}}
				out[name] = st
			}
			st.todayReq += total
			st.todayOK += ok
			gst := st.groups[group]
			if gst == nil {
				gst = &modelGroupStat{}
				st.groups[group] = gst
			}
			gst.todayReq += total
			gst.todayOK += ok
		}
		rows.Close()
	}

	// 每个「模型 + 分组」单独取最近 50 次调用（走 logs(model,"group",id) 索引）。
	for _, name := range names {
		st := out[name]
		if st == nil {
			st = &modelHealthStat{groups: map[string]*modelGroupStat{}}
			out[name] = st
		}
		for group := range modelGroups[name] {
			gst := st.groups[group]
			if gst == nil {
				gst = &modelGroupStat{}
				st.groups[group] = gst
			}
			rows2, err := db.Query(`select status,duration_ms,first_token_ms,created_at
				from logs where model=? and "group"=? order by id desc limit 50`, name, group)
			if err != nil {
				continue
			}
			for rows2.Next() {
				var status, dur, frt, created int64
				if rows2.Scan(&status, &dur, &frt, &created) != nil {
					continue
				}
				gst.recent = append(gst.recent, map[string]any{
					"t":  created,
					"ok": status == 1,
					"ms": dur,
					"f":  frt,
				})
			}
			rows2.Close()
		}
	}
	return out
}
