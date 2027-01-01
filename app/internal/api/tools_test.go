package api

import "testing"

func TestToolUnits(t *testing.T) {
	cases := []struct {
		model string
		req   string
		resp  string
		want  int64
	}{
		{"deepseek-search", `{"query":"x"}`, `{"results":[]}`, 1},
		{"deepseek-fetch", `{"url":"https://example.com"}`, `{"content":"x"}`, 1},
		{"deepseek-tts", `{"text":"你好，这是小啾的测试。"}`, "", 11},
		{"deepseek-tts", `{"input":"hello"}`, "", 5},
		{"deepseek-tts", `{}`, "", 1},
		{"deepseek-asr", "", `{"duration_ms":1000,"text":""}`, 1},
		{"deepseek-asr", "", `{"duration_ms":61500,"text":"x"}`, 62},
		{"deepseek-asr", "", `{"text":"x"}`, 1},
		{"deepseek-ocr", "", `{"page_count":1,"pages":[]}`, 1},
		{"deepseek-ocr", "", `{"page_count":12,"pages":[]}`, 12},
		{"deepseek-ocr", "", `{}`, 1},
	}
	for _, c := range cases {
		if got := toolUnits(c.model, []byte(c.req), []byte(c.resp)); got != c.want {
			t.Errorf("toolUnits(%s, %s, %s) = %d, want %d", c.model, c.req, c.resp, got, c.want)
		}
	}
}
