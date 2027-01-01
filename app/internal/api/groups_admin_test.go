package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/app"
	"relay/internal/store"
)

func newGroupAdminServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := New(app.New(st))
	if err := srv.App.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	return srv, st
}

func postAdminGroup(t *testing.T, srv *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/group/save", strings.NewReader(body))
	rr := httptest.NewRecorder()
	srv.HandleAdminGroupSave(rr, req)
	return rr
}

func TestAdminGroupCreateDefaults(t *testing.T) {
	srv, _ := newGroupAdminServer(t)
	rr := postAdminGroup(t, srv, `{"name":"  Claude Opus 5.5  ","create":true}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("create status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	g := srv.App.Snap().Groups["Claude Opus 5.5"]
	if g == nil {
		t.Fatal("created group missing from reloaded snapshot")
	}
	if g.DisplayName != "Claude Opus 5.5" || g.Ratio != 1 || !g.Listable || g.Category != "" || g.RPMLimit != 0 {
		t.Fatalf("defaults = %+v", *g)
	}
}

func TestAdminGroupCreateAllFieldsAndUpdate(t *testing.T) {
	srv, st := newGroupAdminServer(t)
	rr := postAdminGroup(t, srv, `{
		"name":"Claude Opus 5.5","create":true,"display_name":"Claude Opus 5.5 · 0.5倍",
		"ratio":0.5,"listable":false,"category":"claude","rpm_limit":12
	}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("create status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	g := srv.App.Snap().Groups["Claude Opus 5.5"]
	if g == nil || g.DisplayName != "Claude Opus 5.5 · 0.5倍" || g.Ratio != 0.5 || g.Listable ||
		g.Category != "claude" || g.RPMLimit != 12 {
		t.Fatalf("created group = %+v", g)
	}
	var count int
	if err := st.DB().QueryRow(`select count(*) from groups where name=?`, "Claude Opus 5.5").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("stored rows = %d, want 1", count)
	}

	// 不带 create 的旧调用继续表示更新，未提交字段保持不变。
	rr = postAdminGroup(t, srv, `{"name":"Claude Opus 5.5","ratio":0.6,"listable":true}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("update status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	g = srv.App.Snap().Groups["Claude Opus 5.5"]
	if g == nil || g.Ratio != 0.6 || !g.Listable || g.DisplayName != "Claude Opus 5.5 · 0.5倍" ||
		g.Category != "claude" || g.RPMLimit != 12 {
		t.Fatalf("updated group = %+v", g)
	}
}

func TestAdminGroupCreateRejectsDuplicateAndInvalidName(t *testing.T) {
	srv, _ := newGroupAdminServer(t)
	if rr := postAdminGroup(t, srv, `{"name":"新分组","create":true}`); rr.Code != http.StatusOK {
		t.Fatalf("initial create = %d; body=%s", rr.Code, rr.Body.String())
	}
	rr := postAdminGroup(t, srv, `{"name":"新分组","create":true,"ratio":0.1}`)
	if rr.Code != http.StatusConflict {
		t.Fatalf("duplicate create = %d, want %d; body=%s", rr.Code, http.StatusConflict, rr.Body.String())
	}
	if g := srv.App.Snap().Groups["新分组"]; g == nil || g.Ratio != 1 {
		t.Fatalf("duplicate overwrote existing group: %+v", g)
	}

	for _, name := range []string{"", "带,逗号", "带\n换行", strings.Repeat("长", 121)} {
		body := `{"name":` + quoteJSON(name) + `,"create":true}`
		rr := postAdminGroup(t, srv, body)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("name %q status = %d, want %d; body=%s", name, rr.Code, http.StatusBadRequest, rr.Body.String())
		}
	}
}

func TestAdminGroupSaveValidatesFields(t *testing.T) {
	srv, _ := newGroupAdminServer(t)
	bad := []string{
		`{"name":"bad1","create":true,"ratio":-0.1}`,
		`{"name":"bad2","create":true,"ratio":100.1}`,
		`{"name":"bad3","create":true,"rpm_limit":-1}`,
		`{"name":"bad4","create":true,"category":"no-such-category"}`,
	}
	for _, body := range bad {
		rr := postAdminGroup(t, srv, body)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want %d; body=%s", body, rr.Code, http.StatusBadRequest, rr.Body.String())
		}
	}
	rr := postAdminGroup(t, srv, `{"name":"不存在","ratio":0.5}`)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown update = %d, want %d; body=%s", rr.Code, http.StatusNotFound, rr.Body.String())
	}
}

func quoteJSON(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s) + `"`
}
