package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"relay/internal/store"
)

func TestNormalizeBlockedModels(t *testing.T) {
	got, ok := normalizeBlockedModels(" GPT-*, gpt-*, GPT-6.1-SOL, ,")
	if !ok || got != "gpt-*,gpt-6.1-sol" {
		t.Fatalf("normalize = %q, %v; want gpt-*,gpt-6.1-sol, true", got, ok)
	}
	for _, bad := range []string{"gpt-*x", "gpt-**,x", "*", "a b", strings.Repeat("a", 65)} {
		if got, ok := normalizeBlockedModels(bad); ok {
			t.Fatalf("normalize(%q) = %q, want invalid", bad, got)
		}
	}
}

func TestAccountModelBlocked(t *testing.T) {
	u := &store.User{BlockedModels: "gpt-*,claude-opus-5"}
	for _, model := range []string{"gpt-6.1-sol", "GPT-IMAGE-2.6", "claude-opus-5"} {
		if !accountModelBlocked(u, model) {
			t.Fatalf("model %q should be blocked", model)
		}
	}
	for _, model := range []string{"deepseek-v4.1-flash", "claude-opus-5-5", "grok-4.7"} {
		if accountModelBlocked(u, model) {
			t.Fatalf("model %q should be allowed", model)
		}
	}
	if accountModelBlocked(&store.User{}, "gpt-6.1-sol") {
		t.Fatal("empty blocked_models should not block")
	}
}

func TestModelAllowedAccountBlockOverridesEmptyTokenAllowlist(t *testing.T) {
	srv := &Server{}
	rc := &ReqCtx{
		User:  &store.User{BlockedModels: "gpt-*"},
		Token: &store.Token{ModelLimits: ""},
	}
	if srv.modelAllowed(rc, "gpt-6.1-sol") {
		t.Fatal("account block failed to override empty token allowlist")
	}
	if !srv.modelAllowed(rc, "deepseek-v4.1-flash") {
		t.Fatal("non-blocked model should remain allowed")
	}
	if got := modelForbiddenMessage(rc, "gpt-6.1-sol"); got != "当前账号已被禁止使用模型 gpt-6.1-sol" {
		t.Fatalf("message = %q", got)
	}

	rc.User.BlockedModels = ""
	rc.Token.ModelLimits = "deepseek-v4.1-flash"
	if srv.modelAllowed(rc, "gpt-6.1-sol") {
		t.Fatal("token allowlist should still reject model")
	}
	if got := modelForbiddenMessage(rc, "gpt-6.1-sol"); got != "该 API key 不允许使用模型 gpt-6.1-sol" {
		t.Fatalf("message = %q", got)
	}
}

func TestAdminUserSaveBlockedModels(t *testing.T) {
	srv, st := newGroupAdminServer(t)
	res, err := st.WDB().Exec(`insert into users(username,password,email,role,status) values('block-test','x','block-test@example.invalid',1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/user/save", strings.NewReader(body))
		rr := httptest.NewRecorder()
		srv.HandleAdminUserSave(rr, req)
		return rr
	}

	rr := post(`{"id":` + strconv.FormatInt(id, 10) + `,"blocked_models":" GPT-* , gpt-* , claude-opus-5 "}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("save status = %d; body=%s", rr.Code, rr.Body.String())
	}
	u := srv.App.Snap().Users[id]
	if u == nil || u.BlockedModels != "gpt-*,claude-opus-5" {
		t.Fatalf("snapshot user = %+v", u)
	}
	if rr := post(`{"id":` + strconv.FormatInt(id, 10) + `,"blocked_models":"gpt-*x"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid pattern status = %d; body=%s", rr.Code, rr.Body.String())
	}
	if got := srv.App.Snap().Users[id].BlockedModels; got != "gpt-*,claude-opus-5" {
		t.Fatalf("invalid pattern changed stored value to %q", got)
	}
	if rr := post(`{"id":` + strconv.FormatInt(id, 10) + `,"blocked_models":""}`); rr.Code != http.StatusOK {
		t.Fatalf("clear status = %d; body=%s", rr.Code, rr.Body.String())
	}
	if got := srv.App.Snap().Users[id].BlockedModels; got != "" {
		t.Fatalf("clear stored value = %q", got)
	}
}
