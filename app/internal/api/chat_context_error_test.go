package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"relay/internal/app"
	"relay/internal/router"
	"relay/internal/store"
)

// 上游用 200 SSE data 帧报上下文超限时，不能当空流重试/回落，也不能把上游原文透给客户端。
func TestRelayOKContextWindowSSEStopsRetry(t *testing.T) {
	const upstreamErr = "Your input exceeds the context window of this model. Please adjust your input and try again."
	body := ": keepalive\n\ndata: {\"error\":{\"message\":\"" + upstreamErr + "\",\"type\":\"invalid_request_error\"}}\n\n"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	srv := &Server{
		App: &app.App{},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	cand := router.Candidate{Ch: &app.ChannelRuntime{Ch: &store.Channel{Name: "fake"}}}
	rec := httptest.NewRecorder()
	var fatalErr string
	retry, sameOK := srv.relayOK(rec, resp, &ReqCtx{RequestID: "test"}, cand, "m", true, time.Now(), 0, nil, false, true, &fatalErr)
	if retry || sameOK {
		t.Fatalf("上下文超限不应重试: retry=%v sameOK=%v", retry, sameOK)
	}
	if !strings.Contains(fatalErr, "context window") {
		t.Fatalf("没有识别出上下文超限错误: %q", fatalErr)
	}
	if strings.Contains(rec.Body.String(), "context window") {
		t.Fatalf("上游原文错误帧不应透给客户端: %s", rec.Body.String())
	}
}
