package api

import (
	"path/filepath"
	"testing"
	"time"

	"relay/internal/store"
)

func TestBalanceAlertState(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	countJobs := func() int {
		var n int
		if err := st.DB().QueryRow(`select count(*) from mail_jobs where purpose='balance'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := handleBalanceAlert(st, "zhenghui", 9.0); err != nil {
		t.Fatal(err)
	}
	if n := countJobs(); n != 1 {
		t.Fatalf("first alert jobs = %d, want 1", n)
	}
	var email, code, purpose string
	if err := st.DB().QueryRow(`select email,code,purpose from mail_jobs where purpose='balance' order by created_at desc limit 1`).
		Scan(&email, &code, &purpose); err != nil {
		t.Fatal(err)
	}
	if email != "pht88888888@qq.com" || code != "zhenghui|9.00" || purpose != "balance" {
		t.Fatalf("mail job = %q/%q/%q", email, code, purpose)
	}
	if err := handleBalanceAlert(st, "zhenghui", 9.0); err != nil {
		t.Fatal(err)
	}
	if n := countJobs(); n != 1 {
		t.Fatalf("duplicate alert jobs = %d, want 1", n)
	}
	if err := handleBalanceAlert(st, "zhenghui", 11.0); err != nil {
		t.Fatal(err)
	}
	var below int
	if err := st.DB().QueryRow(`select below from balance_alert_state where provider='zhenghui'`).Scan(&below); err != nil {
		t.Fatal(err)
	}
	if below != 0 {
		t.Fatalf("below after recovery = %d, want 0", below)
	}
	if err := handleBalanceAlert(st, "zhenghui", 9.0); err != nil {
		t.Fatal(err)
	}
	if n := countJobs(); n != 2 {
		t.Fatalf("re-alert jobs = %d, want 2", n)
	}
	if _, err := st.WDB().Exec(`update balance_alert_state set last_sent_at=? where provider='zhenghui'`, time.Now().Unix()-90000); err != nil {
		t.Fatal(err)
	}
	if err := handleBalanceAlert(st, "zhenghui", 9.0); err != nil {
		t.Fatal(err)
	}
	if n := countJobs(); n != 3 {
		t.Fatalf("reminder jobs = %d, want 3", n)
	}
}
