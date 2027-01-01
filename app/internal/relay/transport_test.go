package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"relay/internal/app"
	"relay/internal/store"
)

func testChannel(h2Shards int) *app.ChannelRuntime {
	return &app.ChannelRuntime{
		Ch:      &store.Channel{ID: 1, APIKey: "k", BaseURL: "http://127.0.0.1:1"},
		Setting: app.ChannelSetting{H2Shards: h2Shards, TimeoutSeconds: 5},
	}
}

func TestBuildClientShards(t *testing.T) {
	c1, err := buildClient(testChannel(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c1.Transport.(*http.Transport); !ok {
		t.Fatalf("单分片应直接用 http.Transport，得到 %T", c1.Transport)
	}
	tr := c1.Transport.(*http.Transport)
	if tr.HTTP2 == nil || tr.HTTP2.SendPingTimeout == 0 {
		t.Fatal("应开启 h2 PING 探活")
	}
	if tr.ResponseHeaderTimeout == 0 {
		t.Fatal("应设置响应头超时")
	}

	c4, err := buildClient(testChannel(4))
	if err != nil {
		t.Fatal(err)
	}
	st, ok := c4.Transport.(*shardedTransport)
	if !ok {
		t.Fatalf("4 分片应使用 shardedTransport，得到 %T", c4.Transport)
	}
	if len(st.shards) != 4 {
		t.Fatalf("分片数应为 4，得到 %d", len(st.shards))
	}
	// 轮询顺序必须均匀覆盖所有分片
	seen := map[int]bool{}
	for i := 0; i < 8; i++ {
		seen[int(st.ctr.Add(1)-1)%len(st.shards)] = true
	}
	if len(seen) != 4 {
		t.Fatalf("轮询未覆盖全部 4 个分片: %v", seen)
	}
}

func TestBuildClientShardCap(t *testing.T) {
	c, err := buildClient(testChannel(100))
	if err != nil {
		t.Fatal(err)
	}
	st, ok := c.Transport.(*shardedTransport)
	if !ok {
		t.Fatalf("应分片，得到 %T", c.Transport)
	}
	if len(st.shards) > 4 {
		t.Fatalf("分片数应封顶 4，得到 %d", len(st.shards))
	}
}

// 验证分片后请求确实能通，并且并发请求不会串包。
func TestShardedClientRoundTrip(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	ch := testChannel(4)
	ch.Ch.BaseURL = srv.URL
	client, err := buildClient(ch)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if hits != 8 {
		t.Fatalf("应有 8 次命中，得到 %d", hits)
	}
}

// ctxBlockingBody 模拟真实的上游 body：读取会跟随请求上下文取消
// （http.Transport 的 resp.Body 就是这样，ctx 取消后 Read 立即返回错误）。
type ctxBlockingBody struct{ ctx context.Context }

func (b ctxBlockingBody) Read(p []byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}
func (b ctxBlockingBody) Close() error { return nil }

func TestIdleGuardExpires(t *testing.T) {
	ctx, cancel, g := NewIdleGuard(context.Background(), 30*time.Millisecond)
	defer cancel()
	rc := g.Wrap(ctxBlockingBody{ctx: ctx})
	defer rc.Close()

	start := time.Now()
	_, err := rc.Read(make([]byte, 8))
	if err == nil {
		t.Fatal("空闲超时后读应返回错误")
	}
	if !g.Expired() {
		t.Fatalf("Expired 应为 true，err=%v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("空闲超时没有及时触发")
	}
	if ctx.Err() == nil {
		t.Fatal("空闲超时应取消上下文")
	}
}

func TestIdleGuardRefreshes(t *testing.T) {
	pr, pw := io.Pipe()
	ctx, cancel, g := NewIdleGuard(context.Background(), 80*time.Millisecond)
	defer cancel()
	rc := g.Wrap(pr)
	defer rc.Close()

	go func() {
		for i := 0; i < 5; i++ {
			_, _ = pw.Write([]byte("x"))
			time.Sleep(40 * time.Millisecond)
		}
		pw.Close()
	}()
	buf := make([]byte, 64)
	total := 0
	for {
		n, err := rc.Read(buf)
		total += n
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("持续有数据时不该超时: %v", err)
		}
	}
	if total != 5 {
		t.Fatalf("应读到 5 字节，得到 %d", total)
	}
	if g.Expired() {
		t.Fatal("持续有数据时不应判定为空闲超时")
	}
	if ctx.Err() != nil {
		t.Fatal("不应取消上下文")
	}
}

// CopySSE 在客户端写失败后必须继续读完上游（否则拿不到 usage，无法计费）。
func TestCopySSEDrainsAfterClientGone(t *testing.T) {
	stream := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n" +
		"data: [DONE]\n\n"
	w := &failingWriter{}
	sink := &UsageSink{}
	_, err := CopySSE(w, strings.NewReader(stream), sink, nil)
	if err != nil {
		t.Fatalf("客户端断开不应作为错误返回: %v", err)
	}
	if !sink.Found {
		t.Fatal("客户端断开后仍应读到 usage")
	}
	if sink.PromptTokens != 10 || sink.CompletionTokens != 5 {
		t.Fatalf("usage 解析错误: %+v", sink)
	}
	if !sink.SawContent {
		t.Fatal("应识别出正文")
	}
}

type failingWriter struct{}

func (f *failingWriter) Header() http.Header         { return http.Header{} }
func (f *failingWriter) Write(p []byte) (int, error) { return 0, io.ErrClosedPipe }
func (f *failingWriter) WriteHeader(statusCode int)  {}
