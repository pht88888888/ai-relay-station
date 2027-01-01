package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// stickyStore 维护「会话 → 渠道」的粘性绑定。
//
// 为什么需要：上游都是账号池，同一会话如果每次落到不同账号，
// prompt cache 互不可见，缓存命中率会从 90%+ 掉到 10% 左右；
// 同时粘住同一条渠道也减少 TLS/h2 冷启动。
type stickyStore struct {
	mu    sync.Mutex
	m     map[string]stickyEntry
	ttl   time.Duration
	max   int
	hits  atomic.Int64
	miss  atomic.Int64
	saved atomic.Int64 // 因粘性命中而省下的换渠道次数（近似）
}

type stickyEntry struct {
	chID int64
	exp  time.Time
}

func newStickyStore() *stickyStore {
	return &stickyStore{m: make(map[string]stickyEntry, 4096), ttl: time.Hour, max: 100_000}
}

// configure 让配置（TTL/容量）随管理端选项变化生效；ttl<=0 表示关闭粘性。
func (st *stickyStore) configure(ttl time.Duration, max int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.ttl = ttl
	if max > 0 {
		st.max = max
	}
	if ttl <= 0 {
		st.m = make(map[string]stickyEntry, 16)
	}
}

func (st *stickyStore) get(key string) (int64, bool) {
	if key == "" {
		return 0, false
	}
	st.mu.Lock()
	e, ok := st.m[key]
	if ok && time.Now().After(e.exp) {
		delete(st.m, key)
		ok = false
	}
	st.mu.Unlock()
	if ok {
		st.hits.Add(1)
	} else {
		st.miss.Add(1)
	}
	return e.chID, ok
}

func (st *stickyStore) set(key string, chID int64) {
	if key == "" || chID <= 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.ttl <= 0 {
		return
	}
	if len(st.m) >= st.max {
		now := time.Now()
		for k, v := range st.m {
			if now.After(v.exp) {
				delete(st.m, k)
			}
		}
		if len(st.m) >= st.max {
			// 还是满的：清掉最早的一批，避免无界增长
			n := 0
			for k := range st.m {
				delete(st.m, k)
				if n++; n >= st.max/10+1 {
					break
				}
			}
		}
	}
	st.m[key] = stickyEntry{chID: chID, exp: time.Now().Add(st.ttl)}
}

func (st *stickyStore) del(key string) {
	if key == "" {
		return
	}
	st.mu.Lock()
	delete(st.m, key)
	st.mu.Unlock()
}

type stickyStats struct {
	Entries int   `json:"entries"`
	Hits    int64 `json:"hits"`
	Misses  int64 `json:"misses"`
	TTLSec  int64 `json:"ttl_seconds"`
}

func (st *stickyStore) stats() stickyStats {
	st.mu.Lock()
	n := len(st.m)
	ttl := int64(st.ttl.Seconds())
	st.mu.Unlock()
	return stickyStats{Entries: n, Hits: st.hits.Load(), Misses: st.miss.Load(), TTLSec: ttl}
}

// conversationSeed 从请求里提取「会话标识」。
//
// 优先级与成熟中转站一致：
//  1. body 的 prompt_cache_key（Codex / OpenAI Responses 原生会话键）
//  2. body 的 metadata.user_id（Claude Code 的会话键）
//  3. 客户端头 session_id / thread_id / conversation_id / x-session-affinity
//
// 都没有就返回空串：不做粘性，避免把无关请求绑死在同一渠道。
func conversationSeed(parsed map[string]any, h http.Header) string {
	if parsed != nil {
		if v, _ := parsed["prompt_cache_key"].(string); strings.TrimSpace(v) != "" {
			return "pc:" + strings.TrimSpace(v)
		}
		if meta, ok := parsed["metadata"].(map[string]any); ok {
			if v, _ := meta["user_id"].(string); strings.TrimSpace(v) != "" {
				return "uid:" + strings.TrimSpace(v)
			}
		}
		// Responses API 的会话字段
		if v, _ := parsed["conversation"].(map[string]any); v != nil {
			if id, _ := v["id"].(string); strings.TrimSpace(id) != "" {
				return "conv:" + strings.TrimSpace(id)
			}
		}
		if v, _ := parsed["previous_response_id"].(string); strings.TrimSpace(v) != "" {
			return "prev:" + strings.TrimSpace(v)
		}
	}
	if h != nil {
		for _, name := range []string{"Session_id", "Session-Id", "Thread_id", "Thread-Id",
			"Conversation_id", "Conversation-Id", "X-Session-Affinity"} {
			if v := strings.TrimSpace(h.Get(name)); v != "" {
				return "hdr:" + v
			}
		}
	}
	return ""
}

// stickyKeyFor 生成落库/内存用的键：会话标识 + token + 模型，
// 避免不同用户（或不同模型）互相串味。
func stickyKeyFor(tokenID int64, model, seed string) string {
	if seed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("relay-sticky-v1|" + itoa64(tokenID) + "|" + model + "|" + seed))
	return hex.EncodeToString(sum[:12])
}

// parseBodyMap 尽量把请求体解析成 map，失败就返回 nil（不影响主流程）。
func parseBodyMap(raw []byte) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}
