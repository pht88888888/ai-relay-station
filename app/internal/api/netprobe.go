package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"relay/internal/store"
)

// netProbeTarget 是一条被监控的线路。
type netProbeTarget struct {
	Name  string
	Addr  string
	Proxy string // 非空：经该代理做 HTTP 探测（用于「踏板→上游」）
	URL   string
}

// netProbeTargets 默认监控的线路：美国源站 + 香港入口，再加一个公共对照。
// 可用环境变量 RELAY_NET_PROBE="名称=IP,名称=IP" 覆盖。
// 直连走 ping；「踏板→上游」由 options 里的 net.pedal_proxy 决定，用经代理的 HTTP 探测。
var netProbeTargets = []netProbeTarget{
	// 2026-12-22 Bingshan VIP 已停用，当前 Bingshan 渠道全部走主站 bingshan.xyz
	{Name: "直连上游", Addr: "bingshan.xyz"},
	{Name: "我们→踏板", Addr: "<BACKUP_IP>"},
	{Name: "对照 8.8.8.8", Addr: "8.8.8.8"},
}

const pedalProbeName = "踏板→上游"

func init() {
	raw := strings.TrimSpace(os.Getenv("RELAY_NET_PROBE"))
	if raw == "" {
		return
	}
	var out []netProbeTarget
	for _, part := range strings.Split(raw, ",") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 || strings.TrimSpace(kv[1]) == "" {
			continue
		}
		out = append(out, netProbeTarget{Name: strings.TrimSpace(kv[0]), Addr: strings.TrimSpace(kv[1])})
	}
	if len(out) > 0 {
		netProbeTargets = out
	}
}

var (
	pingSentRe = regexp.MustCompile(`(\d+) packets transmitted, (\d+) (?:packets )?received`)
	pingRTTRe  = regexp.MustCompile(`= ([\d.]+)/([\d.]+)/([\d.]+)/`)
)

// StartNetProbe 每 60 秒 ping 一轮并入库；stop 关闭时退出。
func StartNetProbe(st *store.Store, stop <-chan struct{}) {
	run := func() {
		targets := append([]netProbeTarget{}, netProbeTargets...)
		if opts, err := st.GetOptions("net.pedal_proxy"); err == nil {
			if p := strings.TrimSpace(opts["net.pedal_proxy"]); p != "" {
				u := "https://bingshan.xyz/api/v1/keys"
				if o2, err := st.GetOptions("net.pedal_upstream_url"); err == nil && strings.TrimSpace(o2["net.pedal_upstream_url"]) != "" {
					u = strings.TrimSpace(o2["net.pedal_upstream_url"])
				}
				targets = append(targets, netProbeTarget{Name: pedalProbeName, Addr: "bingshan.xyz", Proxy: p, URL: u})
			}
		}
		for _, t := range targets {
			go func(t netProbeTarget) {
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				var sent, recv int
				var avg, max float64
				if t.Proxy != "" {
					sent, recv, avg, max = runProxyProbe(ctx, t.Proxy, t.URL, 8)
				} else {
					sent, recv, avg, max = runPing(ctx, t.Addr)
				}
				if sent <= 0 {
					slog.Warn("线路探测失败", "target", t.Name, "addr", t.Addr)
					return
				}
				if _, err := st.WDB().Exec(
					`insert into net_probes(target, addr, ts, sent, recv, rtt_avg, rtt_max) values(?,?,?,?,?,?,?)`,
					t.Name, t.Addr, time.Now().Unix(), sent, recv, avg, max); err != nil {
					slog.Warn("线路探测入库失败", "err", err)
				}
			}(t)
		}
	}

	run()
	tick := time.NewTicker(60 * time.Second)
	defer tick.Stop()
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			run()
		case <-prune.C:
			cutoff := time.Now().Add(-7 * 24 * time.Hour).Unix()
			_, _ = st.WDB().Exec(`delete from net_probes where ts < ?`, cutoff)
		}
	}
}

// runProxyProbe 经 HTTP 代理连打 n 次上游健康地址，返回成功次数与耗时（毫秒）。
// 用来衡量「踏板→上游」这一段：401/200 都算通，超时/连接失败算丢。
func runProxyProbe(ctx context.Context, proxyURL, target string, n int) (sent, recv int, avg, max float64) {
	pu, err := url.Parse(proxyURL)
	if err != nil {
		slog.Warn("踏板探测代理地址非法", "err", err)
		return 0, 0, 0, 0
	}
	tr := &http.Transport{Proxy: http.ProxyURL(pu), TLSHandshakeTimeout: 6 * time.Second, IdleConnTimeout: 30 * time.Second}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	var total float64
	for i := 0; i < n; i++ {
		if ctx.Err() != nil {
			break
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if rerr != nil {
			break
		}
		sent++
		t0 := time.Now()
		resp, derr := client.Do(req)
		d := float64(time.Since(t0).Milliseconds())
		if derr != nil {
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		recv++
		total += d
		if d > max {
			max = d
		}
	}
	if recv > 0 {
		avg = total / float64(recv)
	}
	return sent, recv, avg, max
}

// runPing 调系统 ping 跑 20 个包，返回发包数、收包数、平均与最大 RTT（毫秒）。
func runPing(ctx context.Context, addr string) (sent, recv int, avg, max float64) {
	out, err := exec.CommandContext(ctx, "ping", "-c", "20", "-i", "0.2", "-W", "1", addr).CombinedOutput()
	text := string(out)
	if m := pingSentRe.FindStringSubmatch(text); len(m) == 3 {
		sent, _ = strconv.Atoi(m[1])
		recv, _ = strconv.Atoi(m[2])
	}
	if m := pingRTTRe.FindStringSubmatch(text); len(m) == 4 {
		avg, _ = strconv.ParseFloat(m[2], 64)
		max, _ = strconv.ParseFloat(m[3], 64)
	}
	if err != nil && sent == 0 {
		slog.Debug("ping 执行失败", "addr", addr, "err", err)
	}
	return sent, recv, avg, max
}

type netProbePoint struct {
	TS   int64   `json:"ts"`
	Loss float64 `json:"loss"` // 0-100
	RTT  float64 `json:"rtt"`
}

type netProbeSeries struct {
	Name       string          `json:"name"`
	Addr       string          `json:"addr"`
	Loss       float64         `json:"loss"`        // 最近一次单轮
	RecentLoss float64         `json:"recent_loss"` // 最近 10 分钟聚合（约 10 轮 200 包）
	RTT        float64         `json:"rtt"`         // 最近一次
	AvgLoss    float64         `json:"avg_loss"`    // 窗口平均
	AvgRTT     float64         `json:"avg_rtt"`
	Points     []netProbePoint `json:"points"`
}

// HandleAdminNetProbe 返回最近 N 小时的线路丢包/RTT 序列（按目标聚合、降采样）。
// GET /api/admin/netprobe?hours=6
func (s *Server) HandleAdminNetProbe(w http.ResponseWriter, r *http.Request) {
	hours := 6
	if v := r.URL.Query().Get("hours"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 48 {
			hours = n
		}
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour).Unix()
	rows, err := s.App.Store().DB().Query(
		`select target, addr, ts, sent, recv, rtt_avg from net_probes where ts >= ? order by ts asc`, since)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	defer rows.Close()

	type agg struct {
		name     string
		addr     string
		lsum     float64
		lrsum    float64
		n        int
		rSent    int
		rRecv    int
		pts      []netProbePoint
		recentTs int64
	}
	m := map[string]*agg{}
	recentFrom := time.Now().Add(-10 * time.Minute).Unix()
	for rows.Next() {
		var name, addr string
		var ts int64
		var sent, recv int
		var rtt float64
		if err := rows.Scan(&name, &addr, &ts, &sent, &recv, &rtt); err != nil {
			continue
		}
		loss := 0.0
		if sent > 0 {
			loss = float64(sent-recv) / float64(sent) * 100
		}
		a := m[name]
		if a == nil {
			a = &agg{name: name, addr: addr}
			m[name] = a
		}
		a.pts = append(a.pts, netProbePoint{TS: ts, Loss: round1(loss), RTT: round1(rtt)})
		a.lsum += loss
		a.lrsum += rtt
		a.n++
		if ts >= recentFrom {
			a.rSent += sent
			a.rRecv += recv
		}
	}

	out := make([]netProbeSeries, 0, len(m))
	for _, a := range m {
		pts := downsample(a.pts, 240)
		latest := netProbePoint{}
		if len(pts) > 0 {
			latest = pts[len(pts)-1]
		}
		item := netProbeSeries{Name: a.name, Addr: a.addr, Points: pts}
		if a.n > 0 {
			item.AvgLoss = round1(a.lsum / float64(a.n))
			item.AvgRTT = round1(a.lrsum / float64(a.n))
		}
		item.Loss = latest.Loss
		item.RTT = latest.RTT
		if a.rSent > 0 {
			item.RecentLoss = round1(float64(a.rSent-a.rRecv) / float64(a.rSent) * 100)
		}
		out = append(out, item)
	}
	// 保持配置顺序（美国源站、香港入口、对照）
	order := map[string]int{}
	for i, t := range netProbeTargets {
		order[t.Name] = i
	}
	if _, ok := order[pedalProbeName]; !ok {
		if i, ok := order["对照 8.8.8.8"]; ok {
			order[pedalProbeName] = i
			order["对照 8.8.8.8"] = i + 1
		} else {
			order[pedalProbeName] = len(order)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		oi, iok := order[out[i].Name]
		oj, jok := order[out[j].Name]
		if iok && jok {
			return oi < oj
		}
		if iok != jok {
			return iok
		}
		return out[i].Name < out[j].Name
	})
	writeJSON(w, http.StatusOK, map[string]any{"hours": hours, "series": out})
}

func downsample(pts []netProbePoint, limit int) []netProbePoint {
	if len(pts) <= limit {
		return pts
	}
	out := make([]netProbePoint, 0, limit)
	step := float64(len(pts)) / float64(limit)
	for i := 0; i < limit; i++ {
		out = append(out, pts[int(float64(i)*step)])
	}
	return out
}

func round1(v float64) float64 {
	if v != v { // NaN
		return 0
	}
	return float64(int64(v*10+0.5)) / 10
}
