package router

import (
	"encoding/json"
	"math/rand"
	"sort"

	"relay/internal/app"
	"relay/internal/store"
)

// Candidate 是一次选路结果。
type Candidate struct {
	Ch            *app.ChannelRuntime
	UpstreamModel string // 经 model_mapping 转换后的上游模型名
}

// Pick 返回按优先级排好序的候选渠道（同一优先级内加权随机）。
// tried 里的渠道会被跳过（用于重试）。
func Pick(a *app.App, group, model string, tried map[int64]bool) []Candidate {
	out := pick(a, group, model, tried, false)
	if len(out) == 0 {
		// 全组都在熔断里：放开熔断兜底，避免把「上游其实可用」变成 502。
		out = pick(a, group, model, tried, true)
	}
	return out
}

func pick(a *app.App, group, model string, tried map[int64]bool, allowCooling bool) []Candidate {
	s := a.Snap()
	if s == nil {
		return nil
	}

	type bucket struct {
		priority int
		items    []Candidate
	}
	var buckets []*bucket
	byPriority := map[int]*bucket{}

	for _, ch := range s.Channels {
		if ch.Ch.Status != store.ChannelStatusEnabled {
			continue
		}
		if tried != nil && tried[ch.Ch.ID] {
			continue
		}
		if !ch.GroupSet[group] {
			continue
		}
		upModel, ok := matchModel(ch, model)
		if !ok {
			continue
		}
		if !allowCooling && a.InCooldown(ch.Ch.ID) {
			continue
		}
		b, ok := byPriority[ch.Priority]
		if !ok {
			b = &bucket{priority: ch.Priority}
			byPriority[ch.Priority] = b
			buckets = append(buckets, b)
		}
		b.items = append(b.items, Candidate{Ch: ch, UpstreamModel: upModel})
	}

	if len(buckets) == 0 {
		return nil
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].priority > buckets[j].priority })

	var out []Candidate
	for _, b := range buckets {
		out = append(out, weightedShuffle(b.items)...)
	}
	return out
}

// CandidateByID 按渠道 ID 精确取一个候选（粘性会话命中时用），
// 渠道必须支持该分组与模型，否则返回 false。
func CandidateByID(a *app.App, group, model string, chID int64) (Candidate, bool) {
	s := a.Snap()
	if s == nil {
		return Candidate{}, false
	}
	ch := s.ChannelByID[chID]
	if ch == nil || ch.Ch.Status != store.ChannelStatusEnabled {
		return Candidate{}, false
	}
	if !ch.GroupSet[group] {
		return Candidate{}, false
	}
	upModel, ok := matchModel(ch, model)
	if !ok {
		return Candidate{}, false
	}
	return Candidate{Ch: ch, UpstreamModel: upModel}, true
}

// matchModel 判断渠道是否支持该模型，并给出映射后的上游模型名。
func matchModel(ch *app.ChannelRuntime, model string) (string, bool) {
	if ch.Ch.ModelMapping != "" {
		var m map[string]string
		if err := json.Unmarshal([]byte(ch.Ch.ModelMapping), &m); err == nil {
			if to, ok := m[model]; ok {
				return to, true
			}
		}
	}
	if ch.ModelSet[model] {
		return model, true
	}
	return "", false
}

func weightedShuffle(items []Candidate) []Candidate {
	if len(items) <= 1 {
		return items
	}
	remaining := make([]Candidate, len(items))
	copy(remaining, items)
	out := make([]Candidate, 0, len(items))
	for len(remaining) > 0 {
		total := 0
		for _, it := range remaining {
			w := it.Ch.Weight
			if w <= 0 {
				w = 1
			}
			total += w
		}
		r := rand.Intn(total)
		idx := 0
		for i, it := range remaining {
			w := it.Ch.Weight
			if w <= 0 {
				w = 1
			}
			if r < w {
				idx = i
				break
			}
			r -= w
		}
		out = append(out, remaining[idx])
		remaining = append(remaining[:idx], remaining[idx+1:]...)
	}
	return out
}

// AvailableModels 返回某分组下所有可用模型名（去重、稳定排序）。
func AvailableModels(a *app.App, group string) []string {
	s := a.Snap()
	if s == nil {
		return nil
	}
	set := map[string]bool{}
	for _, ch := range s.Channels {
		if ch.Ch.Status != store.ChannelStatusEnabled || !ch.GroupSet[group] {
			continue
		}
		for m := range ch.ModelSet {
			set[m] = true
		}
	}
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}
