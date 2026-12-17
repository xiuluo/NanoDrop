package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dumbdrop/internal/config"
	"dumbdrop/internal/server"
	"dumbdrop/internal/upload"
)

func main() {
	probe := flag.Bool("healthcheck", false, "run HTTP healthcheck against local server and exit")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(1)
	}
	if *probe {
		os.Exit(checkHealth(cfg.Port))
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	mgr, err := upload.NewManager(cfg, log)
	if err != nil {
		log.Error("failed to initialize upload manager", "err", err)
		os.Exit(1)
	}
	defer mgr.Close()

	srv, err := server.New(cfg, mgr, log)
	if err != nil {
		log.Error("failed to initialize server", "err", err)
		os.Exit(1)
	}

	httpSrv := &http.Server{
		Addr: fmt.Sprintf(":%d", cfg.Port), Handler: srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go runLoop(ctx, 15*time.Minute, false, func() {
		mgr.CleanupStale(2 * time.Hour)
		srv.CleanupMaintenance()
	})
	if cfg.AutoCleanupEnabled && cfg.AutoCleanupAfter > 0 {
		go runLoop(ctx, cfg.AutoCleanupInterval, true, func() { mgr.CleanupExpiredFiles() })
	}

	serveErr := make(chan error, 1)
	go func() {
		log.Info("DumbDrop started",
			"version", server.Version, "port", cfg.Port, "upload_dir", cfg.UploadDir,
			"max_file_size_mb", cfg.MaxFileSizeMB, "pin_enabled", cfg.PIN != "",
			"auto_cleanup_enabled", cfg.AutoCleanupEnabled, "auto_cleanup_after", cfg.AutoCleanupAfter.String(),
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		if err != nil {
			log.Error("server exited with error", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		log.Info("shutting down gracefully...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutCtx); err != nil {
			log.Error("graceful shutdown failed", "err", err)
		}
	}
}

func runLoop(ctx context.Context, interval time.Duration, immediate bool, fn func()) {
	if immediate {
		fn()
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}

func checkHealth(port int) int {
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return 0
	}
	return 1
}
