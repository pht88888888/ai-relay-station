package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/app"
	"relay/internal/store"
)

func TestAdminTopupApproveCreditsOnce(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.WDB().Exec(`insert into users(id,username,password,email,role,status) values
		(1,'admin','x','admin@example.invalid',10,1),(2,'u','x','u@example.invalid',1,1)`); err != nil {
		t.Fatal(err)
	}
	const order = "JL00000000000000000000000000000001"
	if _, err := st.WDB().Exec(`insert into topups(id,user_id,cents,micros,method,created_at,status,pay_code)
		values(?,2,1000,10000000,'wxpay',1,'pending','JL12345678')`, order); err != nil {
		t.Fatal(err)
	}
	srv := New(app.New(st))
	approve := func(admin *store.User, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/topup/approve", strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), userCtxKey{}, admin))
		rr := httptest.NewRecorder()
		srv.HandleAdminTopupApprove(rr, req)
		return rr
	}

	// 非管理员不能调用（正常路由还有 AdminOnly 兜底）。
	rr := approve(&store.User{ID: 2, Username: "u", Role: 1}, `{"id":"`+order+`","note":"x"}`)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want %d; body=%s", rr.Code, http.StatusForbidden, rr.Body.String())
	}

	rr = approve(&store.User{ID: 1, Username: "admin", Role: 10}, `{"id":"`+order+`","note":"微信已收款，留言漏填短码"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("approve status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	var balance int64
	var status, trade, note string
	if err := st.DB().QueryRow(`select balance from users where id=2`).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`select status,trade_no from topups where id=?`, order).Scan(&status, &trade); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`select note from topup_approvals where topup_id=?`, order).Scan(&note); err != nil {
		t.Fatal(err)
	}
	if balance != 10000000 || status != "paid" || !strings.HasPrefix(trade, "manual-admin-1-") || note != "微信已收款，留言漏填短码" {
		t.Fatalf("balance=%d status=%s trade=%s note=%s", balance, status, trade, note)
	}

	// 重复审批必须幂等：不返回错误，也不能再次加余额。
	rr = approve(&store.User{ID: 1, Username: "admin", Role: 10}, `{"id":"`+order+`","note":"重复"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("duplicate approve status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	if err := st.DB().QueryRow(`select balance from users where id=2`).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if balance != 10000000 {
		t.Fatalf("duplicate approve changed balance to %d", balance)
	}
	var approvals int
	if err := st.DB().QueryRow(`select count(*) from topup_approvals where topup_id=?`, order).Scan(&approvals); err != nil {
		t.Fatal(err)
	}
	if approvals != 1 {
		t.Fatalf("approval rows = %d, want 1", approvals)
	}
}
