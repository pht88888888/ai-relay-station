package relay

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// ErrStartupTimeout 表示上游已经返回响应头，但在约定的时限内没吐出可用内容。
// 这是「渠道卡死」最常见的样子：要么一个字节都不给（旧逻辑要等空闲守卫 180s），
// 要么先发一帧只带 role 的空 delta 就不再动。两种情况对用户都是干等。
var ErrStartupTimeout = errors.New("上游首内容超时")

// StartupGuard 给上游响应体套两道时钟：
//
//   - byteTimeout：第一字节多久没来就判死（绝对卡死）；
//   - contentTimeout：从开始读算起多久没拿到「正文/思考/工具调用」就判死
//     （先发 role 帧再挂住的渠道只有这道钟能发现）。
//
// 两道钟都只在还没往客户端写出内容时才有意义，所以调用方要配合：
// 收到内容帧就调用 DisarmContent()，然后交给空闲守卫去管流中途停顿。
type StartupGuard struct {
	rc             io.ReadCloser
	byteTimeout    time.Duration
	contentTimeout time.Duration

	once         sync.Once
	byteTimer    *time.Timer
	contentTimer *time.Timer

	fired    atomic.Bool
	seenByte atomic.Bool
	content  atomic.Bool
}

// NewStartupGuard 任意时限 <=0 表示关闭对应的那道钟。
func NewStartupGuard(rc io.ReadCloser, byteTimeout, contentTimeout time.Duration) *StartupGuard {
	return &StartupGuard{rc: rc, byteTimeout: byteTimeout, contentTimeout: contentTimeout}
}

func (g *StartupGuard) arm() {
	if g.byteTimeout > 0 {
		g.byteTimer = time.AfterFunc(g.byteTimeout, func() {
			if !g.seenByte.Load() {
				g.trip()
			}
		})
	}
	if g.contentTimeout > 0 {
		g.contentTimer = time.AfterFunc(g.contentTimeout, func() {
			if !g.content.Load() {
				g.trip()
			}
		})
	}
}

func (g *StartupGuard) trip() {
	g.fired.Store(true)
	_ = g.rc.Close()
}

func (g *StartupGuard) Read(p []byte) (int, error) {
	if g.byteTimeout > 0 || g.contentTimeout > 0 {
		g.once.Do(g.arm)
	}
	n, err := g.rc.Read(p)
	if n > 0 && g.seenByte.CompareAndSwap(false, true) && g.byteTimer != nil {
		g.byteTimer.Stop()
	}
	if g.fired.Load() {
		return n, ErrStartupTimeout
	}
	return n, err
}

// DisarmContent 在收到第一帧真正的正文/思考/工具调用时调用，拆掉内容时钟。
func (g *StartupGuard) DisarmContent() {
	if g.content.CompareAndSwap(false, true) && g.contentTimer != nil {
		g.contentTimer.Stop()
	}
}

// SawContent 表示是否已经拿到过内容帧。
func (g *StartupGuard) SawContent() bool { return g.content.Load() }

// Expired 表示某道时钟已经触发（上游被判卡死）。
func (g *StartupGuard) Expired() bool { return g.fired.Load() }

// Stop 停掉所有时钟（body 读完/提前放弃时调用）。
func (g *StartupGuard) Stop() {
	if g.byteTimer != nil {
		g.byteTimer.Stop()
	}
	if g.contentTimer != nil {
		g.contentTimer.Stop()
	}
}

func (g *StartupGuard) Close() error {
	g.Stop()
	return g.rc.Close()
}
