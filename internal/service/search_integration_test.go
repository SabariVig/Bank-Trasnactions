package service

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"
	"github.com/shopspring/decimal"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"pg-bank-embeddings/internal/model"
)

const (
	searchTestTransactionsTable = "search_test_transactions"
	searchTestEmbeddingsTable   = "search_test_embeddings"
)

type searchTestTransaction struct {
	ID              uint64          `gorm:"primaryKey;autoIncrement:false"`
	Date            time.Time       `gorm:"type:date;not null"`
	Description     string          `gorm:"type:text;not null"`
	Amount          decimal.Decimal `gorm:"type:numeric(18,2);not null"`
	TransactionType string          `gorm:"type:text;not null"`
	Comments        string          `gorm:"type:text;not null"`
	UpdatedAt       time.Time       `gorm:"not null"`
}

func (searchTestTransaction) TableName() string { return searchTestTransactionsTable }

type searchTestEmbedding struct {
	TransactionID       uint64          `gorm:"primaryKey"`
	Embedding           pgvector.Vector `gorm:"type:vector(3);not null"`
	Model               string          `gorm:"type:text;not null"`
	DescriptionSnapshot string          `gorm:"type:text;not null"`
	EmbeddedAt          time.Time       `gorm:"not null"`
}

func (searchTestEmbedding) TableName() string { return searchTestEmbeddingsTable }

type fixedEmbedder struct{ vector []float32 }

func (embedder fixedEmbedder) Embed(_ context.Context, inputs []string) ([][]float32, error) {
	result := make([][]float32, len(inputs))
	for index := range inputs {
		result[index] = append([]float32(nil), embedder.vector...)
	}
	return result, nil
}

func TestSemanticAndFuzzySearchRespectDateRange(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run isolated PostgreSQL integration tests")
	}

	db, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{})
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}

	// All setup and cleanup uses GORM and is restricted to dedicated mock tables.
	_ = db.Migrator().DropTable(&searchTestEmbedding{}, &searchTestTransaction{})
	t.Cleanup(func() {
		_ = db.Migrator().DropTable(&searchTestEmbedding{}, &searchTestTransaction{})
	})
	if err := db.Exec("CREATE EXTENSION IF NOT EXISTS vector").Error; err != nil {
		t.Fatalf("enable vector through GORM: %v", err)
	}
	if err := db.Exec("CREATE EXTENSION IF NOT EXISTS pg_trgm").Error; err != nil {
		t.Fatalf("enable pg_trgm through GORM: %v", err)
	}
	if err := db.AutoMigrate(&searchTestTransaction{}, &searchTestEmbedding{}); err != nil {
		t.Fatalf("create mock tables through GORM: %v", err)
	}

	january5 := time.Date(2026, time.January, 5, 0, 0, 0, 0, time.UTC)
	january8 := time.Date(2026, time.January, 8, 0, 0, 0, 0, time.UTC)
	march5 := time.Date(2026, time.March, 5, 0, 0, 0, 0, time.UTC)
	transactions := []searchTestTransaction{
		{ID: 1, Date: january5, Description: "Payment to Green Supermarket", Amount: decimal.RequireFromString("42.75"), TransactionType: "debit", Comments: ""},
		{ID: 2, Date: march5, Description: "Payment to Green Supermarket", Amount: decimal.RequireFromString("51.20"), TransactionType: "debit", Comments: ""},
		{ID: 3, Date: january8, Description: "Monthly salary credited", Amount: decimal.RequireFromString("1000.00"), TransactionType: "credit", Comments: ""},
	}
	if err := db.Create(&transactions).Error; err != nil {
		t.Fatalf("insert mock transactions through GORM: %v", err)
	}
	embeddings := []searchTestEmbedding{
		{TransactionID: 1, Embedding: pgvector.NewVector([]float32{1, 0, 0}), Model: "mock-model", DescriptionSnapshot: transactions[0].Description, EmbeddedAt: january5},
		{TransactionID: 2, Embedding: pgvector.NewVector([]float32{1, 0, 0}), Model: "mock-model", DescriptionSnapshot: transactions[1].Description, EmbeddedAt: march5},
		{TransactionID: 3, Embedding: pgvector.NewVector([]float32{0, 1, 0}), Model: "mock-model", DescriptionSnapshot: transactions[2].Description, EmbeddedAt: january8},
	}
	if err := db.Create(&embeddings).Error; err != nil {
		t.Fatalf("insert mock embeddings through GORM: %v", err)
	}

	service := New(db, fixedEmbedder{vector: []float32{1, 0, 0}}, "mock-model", 10)
	service.transactionsTable = searchTestTransactionsTable
	service.embeddingsTable = searchTestEmbeddingsTable
	from := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, time.January, 31, 0, 0, 0, 0, time.UTC)

	semantic, err := service.Search(context.Background(), "grocery shopping", &from, &to, 10)
	if err != nil {
		t.Fatalf("semantic search: %v", err)
	}
	assertOnlyJanuaryResults(t, semantic)

	fuzzy, err := service.FuzzySearch(context.Background(), "suprmarket", &from, &to, 10)
	if err != nil {
		t.Fatalf("fuzzy search: %v", err)
	}
	assertOnlyJanuaryResults(t, fuzzy)
	if len(fuzzy) == 0 || !strings.Contains(fuzzy[0].Description, "Supermarket") {
		t.Fatalf("fuzzy search did not rank the typo match first: %#v", fuzzy)
	}

	if err := service.UpdateComments(context.Background(), []uint64{1, 3}, "mock bulk comment"); err != nil {
		t.Fatalf("bulk comment update: %v", err)
	}
	var commented []searchTestTransaction
	if err := db.Where("id IN ?", []uint64{1, 3}).Order("id").Find(&commented).Error; err != nil {
		t.Fatalf("read mock comment results through GORM: %v", err)
	}
	if len(commented) != 2 || commented[0].Comments != "mock bulk comment" || commented[1].Comments != "mock bulk comment" {
		t.Fatalf("shared comment was not applied to both mock rows: %#v", commented)
	}
}

func assertOnlyJanuaryResults(t *testing.T, results []model.SearchResult) {
	t.Helper()
	if len(results) != 2 {
		t.Fatalf("results = %d, want exactly the two January mock rows", len(results))
	}
	for _, result := range results {
		if result.Date.Month() != time.January {
			t.Fatalf("result outside requested range: id=%d date=%s", result.ID, result.Date.Format(time.DateOnly))
		}
	}
}
