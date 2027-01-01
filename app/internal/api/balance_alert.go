package api

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"relay/internal/store"
)

const (
	balanceAlertThreshold     = 10.0
	balanceAlertRecipient     = "pht88888888@qq.com"
	balanceAlertCheckInterval = 5 * time.Minute
	balanceAlertReminder      = 24 * time.Hour
	balanceOldCredsPath       = "/root/.upstream-creds-old-bingshan.json"
)

// 当前实际在用的上游账号；VIP 已停用，不计入提醒。
var balanceAlertProviders = []string{"bingshan", "zhenghui", "claudex"}

// StartBalanceAlert 启动上游余额巡检：低于 $10 时给站长发邮件，持续低于阈值每 24 小时提醒一次。
func StartBalanceAlert(st *store.Store, stop <-chan struct{}) {
	slog.Info("上游余额提醒监控已启动", "threshold", balanceAlertThreshold, "recipients", balanceAlertRecipient)
	check := func() { checkBalanceAlerts(st) }
	check()
	t := time.NewTicker(balanceAlertCheckInterval)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			check()
		}
	}
}

type balanceAlertResult struct {
	provider string
	balance  float64
	err      error
}

func checkBalanceAlerts(st *store.Store) {
	creds, err := loadUpstreamCreds()
	if err != nil {
		slog.Warn("读取上游凭据失败", "err", err)
	}
	results := make([]balanceAlertResult, len(balanceAlertProviders))
	var wg sync.WaitGroup
	for i, provider := range balanceAlertProviders {
		c, ok := creds[provider]
		if !ok {
			results[i] = balanceAlertResult{provider: provider, err: fmt.Errorf("凭据文件里没有这家")}
			continue
		}
		wg.Add(1)
		go func(i int, provider string, c upstreamCred) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			bal, err := fetchUpstreamBalance(ctx, provider, c)
			results[i] = balanceAlertResult{provider: provider, balance: bal, err: err}
		}(i, provider, c)
	}
	wg.Wait()
	for _, r := range results {
		if r.err != nil {
			slog.Warn("上游余额查询失败", "provider", r.provider, "err", r.err)
			continue
		}
		slog.Debug("上游余额", "provider", r.provider, "balance", r.balance)
		if err := handleBalanceAlert(st, r.provider, r.balance); err != nil {
			slog.Warn("上游余额提醒处理失败", "provider", r.provider, "err", err)
		}
	}
}

// handleBalanceAlert 原子地领取提醒并写入邮件任务；低于阈值时按 24 小时冷却去重。
func handleBalanceAlert(st *store.Store, provider string, balance float64) error {
	now := time.Now().Unix()
	if balance < balanceAlertThreshold {
		tx, err := st.WDB().Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.Exec(`insert into balance_alert_state(provider,below,last_sent_at,updated_at)
			values(?,1,?,?)
			on conflict(provider) do update set
				below=1, last_sent_at=excluded.last_sent_at, updated_at=excluded.updated_at
			where balance_alert_state.below=0 or balance_alert_state.last_sent_at<=?`,
			provider, now, now, now-int64(balanceAlertReminder/time.Second))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		jobID, err := randomHex(16)
		if err != nil {
			return err
		}
		code := fmt.Sprintf("%s|%.2f", provider, balance)
		if _, err := tx.Exec(`insert into mail_jobs(id,email,code,purpose,created_at) values(?,?,?,?,?)`,
			jobID, balanceAlertRecipient, code, "balance", now); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		slog.Info("上游余额不足提醒已入队", "provider", provider, "balance", balance)
		return nil
	}
	res, err := st.WDB().Exec(`update balance_alert_state set below=0,updated_at=? where provider=? and below=1`, now, provider)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		slog.Info("上游余额已恢复", "provider", provider, "balance", balance)
	}
	return nil
}
