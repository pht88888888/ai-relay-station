package api

import (
	"net/http"
	"relay/internal/relay"
)

// relayStatus 是「请求链路」的运行状态：熔断、粘性、超时参数。
// 管理端用来看当前链路是否健康，以及最近调过的参数是否真的生效。
type relayStatus struct {
	Sticky struct {
		Entries int   `json:"entries"`
		Hits    int64 `json:"hits"`
		Misses  int64 `json:"misses"`
		TTLSec  int64 `json:"ttl_seconds"`
		HitRate int   `json:"hit_rate"`
	} `json:"sticky"`
	Cooldowns []channelCooldown `json:"cooldowns"`
	Params    struct {
		H2PingSeconds     int   `json:"h2_ping_seconds"`
		H2PingTimeout     int   `json:"h2_ping_timeout"`
		StreamIdleSeconds int64 `json:"stream_idle_seconds"`
		DrainSeconds      int64 `json:"drain_seconds"`
		RetryBackoffMS    int64 `json:"retry_backoff_ms"`
		MaxRetry          int64 `json:"max_retry"`
	} `json:"params"`
	Channels []channelTransport `json:"channels"`
}

type channelCooldown struct {
	ChannelID int64 `json:"channel_id"`
	Remaining int64 `json:"remaining_seconds"`
}

type channelTransport struct {
	ChannelID int64  `json:"channel_id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Shards    int    `json:"shards"`
	Cooldown  int64  `json:"cooldown_seconds"`
}

// HandleAdminRelayStatus 返回请求链路的实时状态。
func (s *Server) HandleAdminRelayStatus(w http.ResponseWriter, r *http.Request) {
	resp := relayStatus{}
	st := s.sticky.stats()
	resp.Sticky.Entries = st.Entries
	resp.Sticky.Hits = st.Hits
	resp.Sticky.Misses = st.Misses
	resp.Sticky.TTLSec = st.TTLSec
	if total := st.Hits + st.Misses; total > 0 {
		resp.Sticky.HitRate = int(st.Hits * 100 / total)
	}

	resp.Params.H2PingSeconds = relay.H2PingSeconds
	resp.Params.H2PingTimeout = relay.H2PingTimeout
	resp.Params.StreamIdleSeconds = snapInt(s, "relay.stream_idle_seconds", 180)
	resp.Params.DrainSeconds = snapInt(s, "relay.drain_seconds", 180)
	resp.Params.RetryBackoffMS = snapInt(s, "relay.retry_backoff_ms", 300)
	resp.Params.MaxRetry = snapInt(s, "relay.max_retry", 2)

	resp.Cooldowns = []channelCooldown{}
	for _, id := range s.App.CooldownChannels() {
		remain := s.App.CooldownRemaining(id)
		if remain <= 0 {
			remain = 1
		}
		resp.Cooldowns = append(resp.Cooldowns, channelCooldown{ChannelID: id, Remaining: remain})
	}

	snap := s.App.Snap()
	if snap != nil {
		for _, ch := range snap.Channels {
			shards := ch.Setting.H2Shards
			if shards <= 0 {
				shards = 1
			}
			if shards > 4 {
				shards = 4
			}
			resp.Channels = append(resp.Channels, channelTransport{
				ChannelID: ch.Ch.ID,
				Name:      ch.Ch.Name,
				Type:      ch.Ch.Type,
				Shards:    shards,
				Cooldown:  s.App.CooldownRemaining(ch.Ch.ID),
			})
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
