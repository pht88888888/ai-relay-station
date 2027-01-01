package app

import (
	"testing"
	"time"
)

func newTestApp() *App {
	return New(nil)
}

func TestHalfOpenProbe(t *testing.T) {
	a := newTestApp()

	if a.InCooldown(9) {
		t.Fatal("初始不应在冷却")
	}

	a.CoolDown(9, 20*time.Millisecond)
	if !a.InCooldown(9) {
		t.Fatal("刚冷却时应在冷却")
	}

	time.Sleep(40 * time.Millisecond)
	// 冷却到期：第一个请求被放行当探活，第二个仍然被挡
	if a.InCooldown(9) {
		t.Fatal("到期后第一个请求应放行做探活")
	}
	if !a.InCooldown(9) {
		t.Fatal("探活进行中，其他请求应继续被挡")
	}

	// 探测失败：继续冷却且仍需一次探测
	a.MarkProbeFailure(9)
	if !a.InCooldown(9) {
		t.Fatal("探测失败后应重新冷却")
	}

	// 探测失败后按 120s 继续冷却，这里手动缩短以便验证下一次到期仍会放行探活
	a.CoolDown(9, 20*time.Millisecond)
	time.Sleep(40 * time.Millisecond)
	if a.InCooldown(9) {
		t.Fatal("第二次到期后应放行探活")
	}
	// 探测成功：彻底恢复
	a.MarkSuccess(9)
	if a.InCooldown(9) {
		t.Fatal("成功后应完全恢复")
	}
	if n := a.CooldownRemaining(9); n != 0 {
		t.Fatalf("成功后剩余冷却应为 0，得到 %d", n)
	}
}

func TestMarkFailureTripsBreaker(t *testing.T) {
	a := newTestApp()
	a.MarkFailure(3)
	a.MarkFailure(3)
	if a.InCooldown(3) {
		t.Fatal("两次失败还不该熔断")
	}
	a.MarkFailure(3)
	if !a.InCooldown(3) {
		t.Fatal("连续三次失败应熔断")
	}
	if n := a.CooldownRemaining(3); n < 55 || n > 61 {
		t.Fatalf("默认冷却应约 60s，得到 %d", n)
	}
}

func TestCooldownChannels(t *testing.T) {
	a := newTestApp()
	a.CoolDown(1, time.Minute)
	a.CoolDown(2, time.Minute)
	ids := a.CooldownChannels()
	if len(ids) != 2 {
		t.Fatalf("应有两个冷却渠道，得到 %v", ids)
	}
}

// 选路时可能认领了探活却没真正发请求；租约到期后必须允许别的请求接手，
// 否则这条渠道会永久卡在「探测中」。
func TestProbeLeaseExpires(t *testing.T) {
	old := probeLease
	defer func() { probeLease = old }()
	probeLease = 25 * time.Millisecond

	a := newTestApp()
	a.CoolDown(5, 10*time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	if a.InCooldown(5) {
		t.Fatal("到期后第一个请求应放行做探活")
	}
	if !a.InCooldown(5) {
		t.Fatal("租约内其他请求应继续被挡")
	}
	time.Sleep(35 * time.Millisecond)
	if a.InCooldown(5) {
		t.Fatal("租约到期后应允许重新探活")
	}
}
