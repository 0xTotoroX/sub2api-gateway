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
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	cfg, configPath, err := LoadRuntimeConfig()
	if err != nil {
		logger.Error("load_config_failed", "error", err)
		os.Exit(1)
	}
	loader := func() (Config, error) {
		if configPath == "" {
			next := DefaultConfig()
			if err := applyEnvironment(&next); err != nil {
				return Config{}, err
			}
			return next, validateConfig(next)
		}
		next, err := LoadConfigFile(configPath)
		if err != nil {
			return Config{}, err
		}
		if err := applyEnvironment(&next); err != nil {
			return Config{}, err
		}
		return next, validateConfig(next)
	}

	router, err := NewGateway(cfg, WithLogger(logger), WithConfigLoader(loader))
	if err != nil {
		logger.Error("initialize_gateway_failed", "error", err)
		os.Exit(1)
	}
	stopSignal, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	refreshContext, cancelRefresh := context.WithTimeout(stopSignal, time.Duration(cfg.ModelFetchTimeoutSeconds+5)*time.Second)
	if _, _, refreshErr := router.models(refreshContext, true); refreshErr != nil {
		logger.Warn("initial_model_refresh_failed", "error", refreshErr)
	}
	cancelRefresh()
	router.StartBackgroundRefresh(stopSignal)

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           router.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	go func() {
		<-stopSignal.Done()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			logger.Error("gateway_shutdown_failed", "error", err)
		}
	}()

	logger.Info("gateway_listening",
		"address", cfg.ListenAddr,
		"upstream_url", sanitizedURL(cfg.UpstreamURL),
		"group_count", len(cfg.Groups),
	)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("gateway_serve_failed", "error", err)
		os.Exit(1)
	}
}
