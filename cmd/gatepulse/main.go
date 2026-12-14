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
	"path/filepath"
	"syscall"
	"time"

	"github.com/Zzhihon/gatepulse/internal/adapters/cchp"
	"github.com/Zzhihon/gatepulse/internal/adapters/demo"
	"github.com/Zzhihon/gatepulse/internal/adapters/loki"
	"github.com/Zzhihon/gatepulse/internal/adapters/prometheus"
	"github.com/Zzhihon/gatepulse/internal/collector"
	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/explain"
	"github.com/Zzhihon/gatepulse/internal/httpapi"
	"github.com/Zzhihon/gatepulse/internal/notify"
	"github.com/Zzhihon/gatepulse/internal/ports"
	"github.com/Zzhihon/gatepulse/internal/projection"
	"github.com/Zzhihon/gatepulse/internal/publicserver"
	"github.com/Zzhihon/gatepulse/internal/store"
	webassets "github.com/Zzhihon/gatepulse/web"
)

const version = "0.1.0-dev"

func main() {
	var (
		cfgPath        string
		role           string
		publicSnapPath string
		healthcheck    bool
		showVersion    bool
	)
	flag.StringVar(&cfgPath, "config", "", "path to YAML config file (optional; defaults to demo/env)")
	flag.StringVar(&role, "role", "all", "runtime role: internal | public | all (production should separate internal and public processes)")
	flag.StringVar(&publicSnapPath, "public-snapshot", "./data/public/status.json", "path to atomic sanitized PublicSnapshot JSON file")
	flag.BoolVar(&healthcheck, "healthcheck", false, "run HTTP healthcheck against local server and exit")
	flag.BoolVar(&showVersion, "version", false, "print version and exit")
	flag.Parse()

	if showVersion {
		fmt.Printf("gatepulse %s\n", version)
		return
	}
	if healthcheck {
		os.Exit(runHealthcheck(cfgPath))
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	webFS, _ := webassets.FS()

	// Role = public: physically isolated process (NEVER opens private DB, gateway credentials, LLM, or notifiers).
	if role == "public" {
		cfg, err := loadPublicOnlyConfig(cfgPath)
		if err != nil {
			logger.Error("load public config failed", "err", err)
			os.Exit(1)
		}
		pubSrv := publicserver.New(
			publicSnapPath,
			cfg.Server.TrustedProxies,
			webFS,
			cfg.PublicStatus.RateLimitRPS*60,
			cfg.PublicStatus.RateLimitBurst,
		)
		go pubSrv.StartReloader(ctx, 5*time.Second)

		srv := &http.Server{
			Addr:         cfg.Server.ListenAddr,
			Handler:      pubSrv.Handler(),
			ReadTimeout:  cfg.Server.ReadTimeout,
			WriteTimeout: cfg.Server.WriteTimeout,
		}
		logger.Info("gatepulse public status server listening", "addr", srv.Addr, "snapshot", publicSnapPath)
		serveUntilSignal(ctx, srv, logger)
		return
	}

	// Role = internal | all
	cfg, err := config.Load(cfgPath)
	if err != nil {
		logger.Error("load config failed", "err", err)
		os.Exit(1)
	}

	st, err := store.Open(cfg.Storage)
	if err != nil {
		logger.Error("open store failed", "err", err)
		os.Exit(1)
	}
	defer func() { _ = st.Close() }()

	var gw ports.GatewayAdapter
	switch cfg.Gateway.Type {
	case "cchp":
		a, err := cchp.New(ctx, "cchp-prod", cfg.Gateway)
		if err != nil {
			logger.Error("init cchp adapter failed", "err", err)
			os.Exit(1)
		}
		defer a.Close()
		gw = a
	default:
		gw = demo.New("demo-cchp")
	}

	var met ports.MetricsAdapter
	if cfg.Metrics.Enabled && cfg.Metrics.URL != "" {
		met = prometheus.New(cfg.Metrics)
	}
	var lgs ports.LogsAdapter
	if cfg.Logs.Enabled && cfg.Logs.URL != "" {
		l, err := loki.New(cfg.Logs)
		if err != nil {
			logger.Warn("init loki adapter failed; continuing without logs", "err", err)
		} else {
			lgs = l
		}
	}

	var notifiers []ports.Notifier
	if cfg.Notify.SreNautix.Enabled {
		notifiers = append(notifiers, notify.NewSreNautixNotifier(cfg.Notify.SreNautix))
	}
	if cfg.Notify.Telegram.Enabled {
		notifiers = append(notifiers, notify.NewTelegramNotifier(cfg.Notify.Telegram))
	}
	if cfg.Notify.Webhook.Enabled {
		notifiers = append(notifiers, notify.NewGenericWebhookNotifier(cfg.Notify.Webhook))
	}
	disp := notify.NewDispatcher(st, notifiers...)

	absSnapPath, _ := filepath.Abs(publicSnapPath)
	pubBuilder := projection.NewBuilder(cfg.PublicStatus, absSnapPath)
	runner := collector.NewRunner(cfg, gw, met, lgs, st, pubBuilder, disp, logger)
	if err := runner.SeedDefaults(ctx); err != nil {
		logger.Warn("seed defaults warning", "err", err)
	}
	go runner.Run(ctx)

	var pubHandler http.Handler
	if role == "all" && cfg.PublicStatus.Enabled {
		pubSrv := publicserver.New(
			absSnapPath,
			cfg.Server.TrustedProxies,
			webFS,
			cfg.PublicStatus.RateLimitRPS*60,
			cfg.PublicStatus.RateLimitBurst,
		)
		go pubSrv.StartReloader(ctx, 3*time.Second)
		pubHandler = pubSrv.Handler()
		logger.Info("combined mode enabled (--role=all); for strict process isolation deploy --role=internal and --role=public separately")
	}

	explainer := explain.New(cfg.LLM)
	apiSrv := httpapi.New(cfg, st, runner, explainer, webFS, gw.ID())

	srv := &http.Server{
		Addr:         cfg.Server.ListenAddr,
		Handler:      apiSrv.Handler(pubHandler),
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
	}
	logger.Info("gatepulse server listening", "role", role, "addr", srv.Addr, "gateway", cfg.Gateway.Type, "storage", cfg.Storage.Driver)
	serveUntilSignal(ctx, srv, logger)
}

func loadPublicOnlyConfig(path string) (config.Config, error) {
	if path == "" {
		cfg := config.Default()
		if v := os.Getenv("GATEPULSE_LISTEN_ADDR"); v != "" {
			cfg.Server.ListenAddr = v
		}
		return cfg, nil
	}
	return config.Load(path)
}

func serveUntilSignal(ctx context.Context, srv *http.Server, logger *slog.Logger) {
	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	case err := <-errCh:
		if err != nil {
			logger.Error("http server exited", "err", err)
			os.Exit(1)
		}
	}
}

func runHealthcheck(cfgPath string) int {
	addr := ":8080"
	if cfg, err := config.Load(cfgPath); err == nil && cfg.Server.ListenAddr != "" {
		addr = cfg.Server.ListenAddr
	}
	if addr[0] == ':' {
		addr = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		return 1
	}
	_ = resp.Body.Close()
	return 0
}
