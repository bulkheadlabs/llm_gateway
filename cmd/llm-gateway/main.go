// Command llm-gateway is an OpenAI-compatible reverse proxy that adds virtual
// keys, PII redaction, caching, budgets and provider failover.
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

	"github.com/velocebackend/llm_gateway/internal/budget"
	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/gateway"
	"github.com/velocebackend/llm_gateway/internal/ledger"
	"github.com/velocebackend/llm_gateway/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "./config.yaml", "path to config.yaml")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	cfg, err := config.Load(*configPath, os.Getenv)
	if err != nil {
		return err
	}
	logger.Info("config loaded",
		"path", *configPath,
		"providers", len(cfg.Providers),
		"model_routes", len(cfg.ModelRoutes),
		"virtual_keys", len(cfg.VirtualKeys),
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.Server.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	guard := budget.NewGuard(nil)
	if err := guard.Seed(ctx, st.Reader); err != nil {
		return err
	}
	lw := ledger.NewWriter(st.Writer, ledger.WithWriterLogger(logger))
	// Runs after the HTTP server has stopped, before st.Close: every queued
	// ledger entry is written before the process exits.
	defer lw.Close()
	logger.Info("database ready", "path", cfg.Server.DBPath)

	gw := gateway.New(cfg,
		gateway.WithLogger(logger),
		gateway.WithBudget(guard),
		gateway.WithLedger(lw),
	)
	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Server.Port),
		Handler:           gw.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: streamed responses can legitimately run long and
		// are bounded by each provider's timeout instead.
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", srv.Addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		// Long streams are still running. Close their connections, which
		// cancels their requests, so they finish and record their cost.
		logger.Warn("graceful shutdown timed out; closing open connections", "error", shutdownErr)
		_ = srv.Close()
	}
	// Handlers may still be recording their ledger entries; the database
	// must stay open until they have.
	drainCtx, cancelDrain := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDrain()
	if err := gw.Drain(drainCtx); err != nil {
		logger.Error("exiting with requests still running; their ledger rows may be lost", "error", err)
	}
	lw.Close()
	if shutdownErr != nil {
		return fmt.Errorf("graceful shutdown: %w", shutdownErr)
	}
	logger.Info("stopped")
	return nil
}
