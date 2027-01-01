package relay

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// 上游一直不吐字节：守卫必须在时限内把 Read 打断并报 ErrStartupTimeout。
func TestStartupGuardTimesOutWithoutBytes(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	g := NewStartupGuard(pr, 80*time.Millisecond, 0)

	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 32)
		_, err := g.Read(buf)
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, ErrStartupTimeout) {
			t.Fatalf("期望 ErrStartupTimeout，实际 %v", err)
		}
		if !g.Expired() {
			t.Fatal("Expired() 应为 true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("守卫没有在时限内打断 Read")
	}
}

// 正常吐数据的流不受影响，且计时器会被拆掉。
func TestStartupGuardPassesThroughData(t *testing.T) {
	g := NewStartupGuard(io.NopCloser(strings.NewReader("data: hello\n\n")), 80*time.Millisecond, 0)
	buf := make([]byte, 64)
	n, err := g.Read(buf)
	if err != nil || n == 0 {
		t.Fatalf("读取失败: n=%d err=%v", n, err)
	}
	if g.Expired() {
		t.Fatal("有数据时不应判超时")
	}
	// 数据之后挂住也不该再触发首字节超时（交给空闲守卫处理）
	time.Sleep(150 * time.Millisecond)
	if g.Expired() {
		t.Fatal("首字节已收到，计时器应已拆除")
	}
}

// d<=0 表示关闭保护。
func TestStartupGuardDisabled(t *testing.T) {
	g := NewStartupGuard(io.NopCloser(strings.NewReader("x")), 0, 0)
	buf := make([]byte, 4)
	if _, err := g.Read(buf); err != nil {
		t.Fatalf("未启用保护时不该报错: %v", err)
	}
	if g.Expired() {
		t.Fatal("未启用保护时 Expired 应为 false")
	}
}

// 关键场景：上游先发一帧只有 role 的空 delta，然后就再也不动。
// 首字节时钟已经停在第一帧上，只有「首内容时钟」能把它判死。
func TestStartupGuardContentTimeoutAfterRoleFrame(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	g := NewStartupGuard(pr, 0, 80*time.Millisecond)

	go func() {
		// 先写一帧 role-only 的 delta，然后挂住不写
		_, _ = pw.Write([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n"))
		time.Sleep(2 * time.Second)
	}()
	buf := make([]byte, 256)
	if n, err := g.Read(buf); err != nil || n == 0 {
		t.Fatalf("第一帧应正常读到: n=%d err=%v", n, err)
	}
	if g.Expired() {
		t.Fatal("刚拿到 role 帧时不该判超时")
	}
	time.Sleep(200 * time.Millisecond)
	if !g.Expired() {
		t.Fatal("迟迟没有正文，首内容时钟应当判死")
	}
}

// 收到正文就拆掉内容时钟。
func TestStartupGuardDisarmOnContent(t *testing.T) {
	rc := io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
	g := NewStartupGuard(rc, 0, 60*time.Millisecond)
	buf := make([]byte, 256)
	n, err := g.Read(buf)
	if err != nil || n == 0 {
		t.Fatalf("读取失败 n=%d err=%v", n, err)
	}
	g.DisarmContent()
	time.Sleep(150 * time.Millisecond)
	if g.Expired() {
		t.Fatal("已经拿到正文，不该再判超时")
	}
	if !g.SawContent() {
		t.Fatal("SawContent 应为 true")
	}
}
