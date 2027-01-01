package relay

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// IdleGuard 给流式响应加「空闲超时」：只要上游还在吐数据就续期，
// 连续 d 没有读到任何字节就取消请求上下文（Read 立即返回错误）。
//
// 这一层和 Transport.ResponseHeaderTimeout 是互补的：后者只管「等到响应头」，
// 上游吐了头之后挂住不动的情况只有 IdleGuard 能发现。
type IdleGuard struct {
	d      time.Duration
	cancel context.CancelFunc
	timer  *time.Timer
	closed atomic.Bool
	mu     sync.Mutex
}

// NewIdleGuard 基于父 ctx 派生出可取消上下文，并启动空闲计时。
// d <= 0 时返回的 guard 不做任何事（Wrap 原样返回）。
func NewIdleGuard(parent context.Context, d time.Duration) (context.Context, context.CancelFunc, *IdleGuard) {
	ctx, cancel := context.WithCancel(parent)
	if d <= 0 {
		return ctx, cancel, &IdleGuard{cancel: cancel, d: 0}
	}
	g := &IdleGuard{d: d, cancel: cancel}
	g.timer = time.AfterFunc(d, func() {
		g.closed.Store(true)
		cancel()
	})
	return ctx, cancel, g
}

// Wrap 把上游 body 包成会续期的 reader；传入 nil 时原样返回 nil。
func (g *IdleGuard) Wrap(rc io.ReadCloser) io.ReadCloser {
	if g == nil || g.d <= 0 || rc == nil {
		return rc
	}
	return &idleReadCloser{rc: rc, g: g}
}

// Expired 表示这次中断是空闲超时导致的（而不是上游报错或客户端取消）。
func (g *IdleGuard) Expired() bool {
	return g != nil && g.d > 0 && g.closed.Load()
}

// Stop 结束计时，避免读完流后 timer 仍然 fire。
func (g *IdleGuard) Stop() {
	if g == nil || g.timer == nil {
		return
	}
	g.timer.Stop()
}

func (g *IdleGuard) touch() {
	if g.timer == nil {
		return
	}
	g.timer.Reset(g.d)
}

type idleReadCloser struct {
	rc io.ReadCloser
	g  *IdleGuard
}

func (r *idleReadCloser) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if n > 0 {
		r.g.touch()
	}
	return n, err
}

func (r *idleReadCloser) Close() error {
	r.g.Stop()
	return r.rc.Close()
}
