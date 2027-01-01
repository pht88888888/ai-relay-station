package api

import (
	"testing"
	"time"
)

func TestAllowGroupRPM(t *testing.T) {
	s := New(nil)
	now := time.Unix(1700000000, 0)
	for i := 0; i < 18; i++ {
		if ok, _ := s.allowGroupRPM("福利组0.001x", 1001, 18, now); !ok {
			t.Fatalf("request %d should be allowed", i+1)
		}
	}
	ok, retry := s.allowGroupRPM("福利组0.001x", 1001, 18, now)
	if ok {
		t.Fatal("19th request should be denied")
	}
	if retry < time.Second || retry > time.Minute {
		t.Fatalf("retry after = %v, want within (1s, 1m]", retry)
	}
	// 同组其他用户有各自独立的额度。
	for i := 0; i < 18; i++ {
		if ok, _ := s.allowGroupRPM("福利组0.001x", 1002, 18, now); !ok {
			t.Fatalf("other user's request %d should be allowed", i+1)
		}
	}
	// 同一用户换分组也分别计数。
	if ok, _ := s.allowGroupRPM("其他组", 1001, 18, now); !ok {
		t.Fatal("other group should have its own window")
	}
	// 窗口滑过后恢复。
	if ok, _ := s.allowGroupRPM("福利组0.001x", 1001, 18, now.Add(time.Minute)); !ok {
		t.Fatal("request after window should be allowed")
	}
	// 0 表示不限制。
	if ok, _ := s.allowGroupRPM("不限组", 1001, 0, now); !ok {
		t.Fatal("limit 0 should allow everything")
	}
}

func TestRPMCountedPath(t *testing.T) {
	counted := []string{
		"/v1/chat/completions", "/v1/completions", "/v1/messages", "/v1/responses",
		"/v1/images/generations", "/v1/images/edits", "/v1/images/variations",
		"/v1/tools/search", "/v1/tools/ocr",
	}
	for _, p := range counted {
		if !rpmCountedPath(p) {
			t.Errorf("%s should count toward RPM", p)
		}
	}
	notCounted := []string{
		"/v1/models", "/v1/messages/count_tokens", "/v1/user/balance",
		"/user/balance", "/v1/dashboard/billing/usage",
	}
	for _, p := range notCounted {
		if rpmCountedPath(p) {
			t.Errorf("%s should not count toward RPM", p)
		}
	}
}
