package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"relay/internal/api"
	"relay/internal/app"
	"relay/internal/store"
)

func main() {
	var (
		listen  = flag.String("listen", envOr("RELAY_LISTEN", ":3000"), "监听地址")
		dbPath  = flag.String("db", envOr("RELAY_DB", "/mnt/data/relay/data/relay.db"), "SQLite 路径")
		logJSON = flag.Bool("log-json", false, "JSON 日志")
		initDB  = flag.Bool("init", false, "只初始化数据库后退出")
	)
	flag.Parse()

	lvl := slog.LevelInfo
	if os.Getenv("RELAY_DEBUG") != "" {
		lvl = slog.LevelDebug
	}
	var h slog.Handler
	if *logJSON {
		h = slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})
	} else {
		h = slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})
	}
	slog.SetDefault(slog.New(h))

	if err := os.MkdirAll(filepath.Dir(*dbPath), 0o755); err != nil {
		slog.Error("创建数据目录失败", "err", err)
		os.Exit(1)
	}

	st, err := store.Open(*dbPath)
	if err != nil {
		slog.Error("打开数据库失败", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	if *initDB {
		slog.Info("数据库初始化完成", "path", *dbPath)
		return
	}

	a := app.New(st)
	if err := a.Reload(); err != nil {
		slog.Error("加载配置失败", "err", err)
		os.Exit(1)
	}

	stop := make(chan struct{})
	go a.RunFlusher(stop)
	go reloadLoop(a, stop)
	go rollupLoop(st, stop)
	go api.StartNetProbe(st, stop)
	go api.StartBalanceAlert(st, stop)

	srv := api.New(a)
	mux := srv.Routes()

	addr := *listen
	if len(addr) > 0 && addr[0] == ':' {
		slog.Info("relay 启动", "listen", addr, "db", *dbPath)
	} else {
		slog.Info("relay 启动", "listen", addr, "db", *dbPath)
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("HTTP 服务异常退出", "err", err)
			os.Exit(1)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig

	slog.Info("收到退出信号，开始排空")
	close(stop)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	if err := a.Flush(); err != nil {
		slog.Error("结算队列落库失败", "err", err)
	}
	slog.Info("已退出")
}

// rollupLoop 维护统计用的按小时预聚合表：启动时回填历史，之后每分钟重算最近几小时。
func rollupLoop(st *store.Store, stop <-chan struct{}) {
	if err := st.BackfillRollup(); err != nil {
		slog.Error("预聚合回填失败", "err", err)
		return
	}
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if err := st.RefreshRollup(time.Now().Unix()/3600*3600 - 3*3600); err != nil {
				slog.Error("预聚合刷新失败", "err", err)
			}
		}
	}
}

func reloadLoop(a *app.App, stop <-chan struct{}) {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if err := a.Reload(); err != nil {
				slog.Error("定时重载配置失败", "err", err)
			}
		}
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
