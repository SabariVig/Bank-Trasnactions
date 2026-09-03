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

	"pg-bank-embeddings/internal/config"
	"pg-bank-embeddings/internal/database"
	"pg-bank-embeddings/internal/embedding"
	"pg-bank-embeddings/internal/httpapi"
	"pg-bank-embeddings/internal/service"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	db, err := database.Open(cfg.DatabaseURL)
	if err != nil {
		logger.Error("database startup failed", "error", err)
		os.Exit(1)
	}
	if err := database.Migrate(db, cfg.EmbeddingDimensions); err != nil {
		logger.Error("database migration failed", "error", err)
		os.Exit(1)
	}

	embedder := embedding.NewClient(cfg.EmbeddingURL, cfg.EmbeddingModel, cfg.EmbeddingDimensions)
	bankService := service.New(db, embedder, cfg.EmbeddingModel, cfg.EmbeddingBatchSize)
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.New(bankService, logger),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       1 * time.Minute,
	}

	go func() {
		logger.Info("bank transaction API listening", "address", cfg.HTTPAddr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			os.Exit(1)
		}
	}()

	shutdownSignal, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-shutdownSignal.Done()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
}
