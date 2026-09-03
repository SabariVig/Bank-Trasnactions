package config

import (
	"fmt"
	"os"
	"strconv"
)

type Config struct {
	DatabaseURL         string
	HTTPAddr            string
	EmbeddingURL        string
	EmbeddingModel      string
	EmbeddingDimensions int
	EmbeddingBatchSize  int
}

func Load() (Config, error) {
	dimensions, err := envInt("EMBEDDING_DIMENSIONS", 1024)
	if err != nil || dimensions < 1 || dimensions > 16000 {
		return Config{}, fmt.Errorf("EMBEDDING_DIMENSIONS must be an integer between 1 and 16000")
	}

	batchSize, err := envInt("EMBEDDING_BATCH_SIZE", 100)
	if err != nil || batchSize < 1 || batchSize > 2048 {
		return Config{}, fmt.Errorf("EMBEDDING_BATCH_SIZE must be an integer between 1 and 2048")
	}

	return Config{
		DatabaseURL:         env("DATABASE_URL", "postgres://bank:bank@localhost:5432/bank?sslmode=disable"),
		HTTPAddr:            env("HTTP_ADDR", ":8081"),
		EmbeddingURL:        env("EMBEDDING_URL", "http://127.0.0.1:8080/v1/embeddings"),
		EmbeddingModel:      env("EMBEDDING_MODEL", "Qwen/Qwen3-Embedding-0.6B-GGUF"),
		EmbeddingDimensions: dimensions,
		EmbeddingBatchSize:  batchSize,
	}, nil
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func envInt(name string, fallback int) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	return strconv.Atoi(value)
}
