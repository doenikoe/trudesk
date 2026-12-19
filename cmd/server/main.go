package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/config"
	"github.com/doenikoe/trudesk/internal/db"
	"github.com/doenikoe/trudesk/internal/server"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	if cmd == "migrate" || cmd == "seed" {
		if cfg.DatabaseURL == "" {
			logger.Error("DATABASE_URL is required for database commands")
			os.Exit(1)
		}
		pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
		if err != nil {
			logger.Error("failed to initialize database pool", "error", err)
			os.Exit(1)
		}
		defer pool.Close()

		switch cmd {
		case "migrate":
			action := "up"
			if len(os.Args) > 2 {
				action = os.Args[2]
			}
			switch action {
			case "up":
				err = db.MigrateUp(ctx, pool)
			case "down":
				err = db.MigrateDown(ctx, pool)
			case "status":
				err = db.MigrateStatus(ctx, pool)
			default:
				logger.Error("unknown migrate action", "action", action)
				os.Exit(1)
			}
		case "seed":
			err = db.Seed(ctx, pool, db.SeedOptions{
				AdminEmail:    cfg.AdminEmail,
				AdminPassword: cfg.AdminPassword,
			})
		}

		if err != nil {
			logger.Error("database command failed", "command", cmd, "error", err)
			os.Exit(1)
		}
		logger.Info("database command completed", "command", cmd)
		return
	}

	var pinger server.DBPinger
	var pool *pgxpool.Pool
	if cfg.DatabaseURL != "" {
		pool, err = pgxpool.New(ctx, cfg.DatabaseURL)
		if err != nil {
			logger.Error("failed to initialize database pool", "error", err)
			os.Exit(1)
		}
		defer pool.Close()
		pinger = pool
	}

	// Note: Global WriteTimeout is intentionally omitted so future SSE endpoints (#17) stay open.
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           server.NewRouter(cfg, pinger),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		logger.Info("starting server", "port", cfg.Port, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server error", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("shutdown signal received")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
	logger.Info("server stopped cleanly")
}
