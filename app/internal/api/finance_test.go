package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestFinanceDayBounds(t *testing.T) {
	start, end, err := financeDayBounds("2026-12-24")
	if err != nil {
		t.Fatal(err)
	}
	if start != 1798041600 || end != 1798128000 {
		t.Fatalf("bounds=%d..%d", start, end)
	}
	if _, _, err := financeDayBounds("2026-02-30"); err == nil {
		t.Fatal("非法日期应报错")
	}
}

func TestFinanceProviderOf(t *testing.T) {
	cases := []struct {
		base string
		name string
		want string
	}{
		{"https://bingshan.xyz", "", "bingshan"},
		{"https://nb.vip.bingshan.xyz", "", "bingshan_vip"},
		{"https://api.zhenghui.ai", "", "zhenghui"},
		{"https://claudex.org", "", "claudex"},
		{"", "Zhenghui·GPT(组109)", "zhenghui"},
		{"", "Claudex 备用", "claudex"},
		{"", "Bingshan 主站", "bingshan"},
		{"", "未知渠道", ""},
	}
	for _, c := range cases {
		if got := financeProviderOf(c.base, c.name); got != c.want {
			t.Errorf("providerOf(%q,%q)=%q want %q", c.base, c.name, got, c.want)
		}
	}
}

func TestFinanceGroupIDFromName(t *testing.T) {
	if id, ok := financeGroupIDFromName("Zhenghui·GPT不降智(组109)"); !ok || id != 109 {
		t.Fatalf("got %d %v", id, ok)
	}
	if _, ok := financeGroupIDFromName("Bingshan 主站"); ok {
		t.Fatal("没有组号不应匹配")
	}
}

func TestFinanceLogBaseUSD(t *testing.T) {
	row := financeLogRow{Prompt: 1_000_000, Completion: 500_000, CacheRead: 200_000, CacheWrite: 100_000}
	price := financePrice{Input: 2, Output: 10, CacheRead: 0.5, CacheWrite: 3}
	// (0.8M*2 + 0.5M*10 + 0.2M*0.5 + 0.1M*3) / 1M = 7.0
	if got := financeLogBaseUSD(row, price, true); got < 6.999999 || got > 7.000001 {
		t.Fatalf("got %v", got)
	}
	row.CostMicro = 3_000_000
	if got := financeLogBaseUSD(row, financePrice{}, false); got != 3 {
		t.Fatalf("无价格时应退回实付: %v", got)
	}
}

func TestFinanceKeyIndexJSON(t *testing.T) {
	var out struct {
		Items []financeProviderKey `json:"items"`
	}
	if err := json.Unmarshal([]byte(`{"items":[{"id":2037,"key_prefix":"abc12345","group_id":142},{"id":2038,"group_id":42},{"id":2039,"group_id":42}]}`), &out); err != nil {
		t.Fatal(err)
	}
	idx := financeKeyIndexFor(out.Items)
	if id, ok := financeResolveKeyID("abc12345-rest", 0, idx); !ok || id != 2037 {
		t.Fatalf("prefix mapping: %d %v", id, ok)
	}
	if id, ok := financeResolveKeyID("no-match", 142, idx); !ok || id != 2037 {
		t.Fatalf("唯一 group 兜底: %d %v", id, ok)
	}
	if _, ok := financeResolveKeyID("no-match", 42, idx); ok {
		t.Fatal("同组多把 key 时不应乱猜")
	}
}

func TestFinanceAllocateSelfCost(t *testing.T) {
	inputs := financeBucketInputs{
		Buckets: map[financeBucketKey]*financeBucket{
			{Provider: "bingshan", APIKey: "a"}: {Base: 100, SelfBase: 50},
			{Provider: "bingshan", APIKey: "b"}: {Base: 100, SelfBase: 0},
		},
		ProviderBase: map[string]float64{"bingshan": 200},
	}
	res := map[string]financeProviderResult{
		"bingshan": {
			Provider:  "bingshan",
			Cost:      5,
			CostOK:    true,
			KeyCosts:  map[string]float64{"a": 2, "b": 3},
			BalanceOK: true,
		},
	}
	got, incomplete, warnings := financeAllocateSelfCost(inputs, res)
	if incomplete || len(warnings) != 0 {
		t.Fatalf("不应标记不完整: %v %v", incomplete, warnings)
	}
	if got < 0.999999 || got > 1.000001 {
		t.Fatalf("self=%v", got)
	}

	// 有自用量的 key 没拿到账单时，用账号账单按占比兜底估算并标记不完整。
	res["bingshan"] = financeProviderResult{Provider: "bingshan", Cost: 5, CostOK: true, KeyCosts: map[string]float64{"b": 2}}
	got, incomplete, warnings = financeAllocateSelfCost(inputs, res)
	if !incomplete || len(warnings) == 0 {
		t.Fatal("缺自用 key 账单应标记不完整")
	}
	if got < 1.249999 || got > 1.250001 { // 5 * 50/200
		t.Fatalf("fallback self=%v", got)
	}
}

func TestFinanceReadSite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "finance.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stmts := []string{
		`create table logs (channel_id integer, channel_name text, "group" text, model text, user_id integer, prompt_tokens integer, completion_tokens integer, cache_read_tokens integer, cache_write_tokens integer, cost integer, created_at integer)`,
		`create table channels (id integer, name text, base_url text, api_key text)`,
		`create table models (name text, input_price real, output_price real, cache_read_price real, cache_write_price real)`,
		`create table users (role integer, balance integer)`,
		`insert into channels(id,name,base_url,api_key) values(10,'Bingshan 主站(组24)','https://bingshan.xyz','key-10')`,
		`insert into channels(id,name,base_url,api_key) values(11,'Zhenghui·GPT(组109)','https://api.zhenghui.ai','key-11')`,
		`insert into models(name,input_price,output_price,cache_read_price,cache_write_price) values('gpt-6',1,2,0.1,0.5)`,
		`insert into users(role,balance) values(10,5000000),(1,7000000),(1,1000000)`,
		`insert into logs(channel_id,channel_name,"group",model,user_id,prompt_tokens,completion_tokens,cache_read_tokens,cache_write_tokens,cost,created_at) values(10,'Bingshan 主站(组24)','g','gpt-6',1,1000,100,0,0,2000000,1798041601)`,
		`insert into logs(channel_id,channel_name,"group",model,user_id,prompt_tokens,completion_tokens,cache_read_tokens,cache_write_tokens,cost,created_at) values(11,'Zhenghui·GPT(组109)','g','gpt-6',2,1000,100,0,0,3000000,1798127999)`,
		`insert into logs(channel_id,channel_name,"group",model,user_id,prompt_tokens,completion_tokens,cache_read_tokens,cache_write_tokens,cost,created_at) values(11,'Zhenghui·GPT(组109)','g','gpt-6',2,1000,100,0,0,999000000,1798128000)`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q[:40], err)
		}
	}
	data := financeReadSite(context.Background(), db, "new", "新站", 1798041600, 1798128000)
	if data.Err != nil || data.Summary.Error != "" {
		t.Fatalf("read err: %v / %s", data.Err, data.Summary.Error)
	}
	if data.Summary.GrossRevenue != 5 || data.Summary.BossRevenue != 2 || data.Summary.NetRevenue != 3 {
		t.Fatalf("revenue=%+v", data.Summary)
	}
	if data.Summary.Requests != 2 || data.Summary.UserCount != 2 || data.Summary.UserBalance != 8 || data.Summary.AdminBalance != 5 {
		t.Fatalf("summary=%+v", data.Summary)
	}
	if len(data.Logs) != 2 {
		t.Fatalf("logs=%d", len(data.Logs))
	}
	// 确认渠道 key / base_url 也按预期读入，供后续按 key 分摊。
	if data.Channels[10].APIKey != "key-10" || data.Channels[11].BaseURL != "https://api.zhenghui.ai" {
		t.Fatalf("channels=%+v", data.Channels)
	}
}
