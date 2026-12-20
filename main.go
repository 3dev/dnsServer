package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	dnsapi "github.com/3dev/dnsServer/api/dns"
	httpapi "github.com/3dev/dnsServer/api/http"
	"github.com/3dev/dnsServer/config"
	"github.com/3dev/dnsServer/db"
	"github.com/3dev/dnsServer/model"
	"github.com/3dev/dnsServer/service"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := NewRootCmd(runServer)
	if err := cmd.ExecuteContext(ctx); err != nil {
		slog.Error("command exited with error", "error", err)
		os.Exit(1)
	}
}

func runServer(ctx context.Context, cfg *config.Config) error {
	logger := config.NewLogger(cfg, os.Stdout)
	slog.SetDefault(logger)

	store, err := db.NewJSONFileStore(cfg.DataFile)
	if err != nil {
		return fmt.Errorf("initialize store: %w", err)
	}

	defaultUpstream := model.UpstreamSettings{
		Enabled: cfg.UpstreamEnabled,
		Address: cfg.UpstreamAddr,
	}
	svc := service.NewDNSService(store, nil, defaultUpstream, cfg.DefaultTTL, logger)

	dnsServer := dnsapi.NewServer(cfg.DNSAddr, svc, logger)
	if err := dnsServer.Start(ctx); err != nil {
		return fmt.Errorf("start dns server: %w", err)
	}

	e := echo.New()
	e.Logger = logger
	e.Use(middleware.Recover())
	e.Use(middleware.RequestLogger())

	handler := httpapi.NewHandler(svc, cfg.DNSAddr)
	if err := handler.RegisterRoutes(e, nil); err != nil {
		return fmt.Errorf("register http routes: %w", err)
	}

	logger.InfoContext(ctx, "web ui started", "http", cfg.HTTPAddr, "data_file", cfg.DataFile)

	sc := echo.StartConfig{
		Address:         cfg.HTTPAddr,
		GracefulTimeout: 5 * time.Second,
		HideBanner:      true,
	}
	if err := sc.Start(ctx, e); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server error: %w", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := dnsServer.Shutdown(shutdownCtx); err != nil {
		logger.Warn("dns server shutdown warning", "error", err)
	}

	return nil
}
