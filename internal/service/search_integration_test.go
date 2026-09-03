package service

import (
	"context"
	"os"
	"slices"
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
	Category        string          `gorm:"type:text;not null;default:''"`
	UpdatedAt       time.Time       `gorm:"not null"`
}

func (searchTestTransaction) TableName() string { return searchTestTransactionsTable }

type searchTestEmbedding struct {
	TransactionID                uint64          `gorm:"primaryKey"`
	Embedding                    pgvector.Vector `gorm:"type:vector(3);not null"`
	DescriptionEmbedding         pgvector.Vector `gorm:"type:vector(3);not null"`
	Model                        string          `gorm:"type:text;not null"`
	DescriptionSnapshot          string          `gorm:"type:text;not null"`
	DescriptionEmbeddingSnapshot string          `gorm:"type:text;not null"`
	CategorySnapshot             string          `gorm:"type:text;not null;default:''"`
	EmbeddedAt                   time.Time       `gorm:"not null"`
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
		{ID: 1, Date: january5, Description: "Payment to Green Supermarket", Amount: decimal.RequireFromString("42.75"), TransactionType: "debit"},
		{ID: 2, Date: march5, Description: "Payment to Green Supermarket", Amount: decimal.RequireFromString("51.20"), TransactionType: "debit"},
		{ID: 3, Date: january8, Description: "Monthly salary credited", Amount: decimal.RequireFromString("1000.00"), TransactionType: "credit"},
	}
	if err := db.Create(&transactions).Error; err != nil {
		t.Fatalf("insert mock transactions through GORM: %v", err)
	}
	embeddings := []searchTestEmbedding{
		{TransactionID: 1, Embedding: pgvector.NewVector([]float32{1, 0, 0}), DescriptionEmbedding: pgvector.NewVector([]float32{1, 0, 0}), Model: "mock-model", DescriptionSnapshot: transactions[0].Description, DescriptionEmbeddingSnapshot: transactions[0].Description, EmbeddedAt: january5},
		{TransactionID: 2, Embedding: pgvector.NewVector([]float32{1, 0, 0}), DescriptionEmbedding: pgvector.NewVector([]float32{1, 0, 0}), Model: "mock-model", DescriptionSnapshot: transactions[1].Description, DescriptionEmbeddingSnapshot: transactions[1].Description, EmbeddedAt: march5},
		{TransactionID: 3, Embedding: pgvector.NewVector([]float32{0, 1, 0}), DescriptionEmbedding: pgvector.NewVector([]float32{0, 1, 0}), Model: "mock-model", DescriptionSnapshot: transactions[2].Description, DescriptionEmbeddingSnapshot: transactions[2].Description, EmbeddedAt: january8},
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

	updatedIDs, err := service.UpdateSimilarCategories(context.Background(), []uint64{1, 3}, "Groceries", 0.99)
	if err != nil {
		t.Fatalf("propagate category: %v", err)
	}
	if len(updatedIDs) != 3 || updatedIDs[0] != 1 || updatedIDs[1] != 2 || updatedIDs[2] != 3 {
		t.Fatalf("categorized IDs = %v, want [1 2 3]", updatedIDs)
	}
	var categorized []searchTestTransaction
	if err := db.Order("id").Find(&categorized).Error; err != nil {
		t.Fatalf("read propagated categories through GORM: %v", err)
	}
	if categorized[0].Category != "Groceries" || categorized[1].Category != "Groceries" || categorized[2].Category != "Groceries" {
		t.Fatalf("category was not limited to similar transactions: %#v", categorized)
	}
	var refreshed []searchTestEmbedding
	if err := db.Order("transaction_id").Find(&refreshed).Error; err != nil {
		t.Fatalf("read refreshed embeddings through GORM: %v", err)
	}
	if refreshed[0].CategorySnapshot != "Groceries" || refreshed[1].CategorySnapshot != "Groceries" || refreshed[2].CategorySnapshot != "Groceries" {
		t.Fatalf("category embedding snapshots were not refreshed: %#v", refreshed)
	}

	unchangedVector := append([]float32(nil), refreshed[0].Embedding.Slice()...)
	unchangedAt := refreshed[0].EmbeddedAt
	unchangedCategory := refreshed[0].CategorySnapshot
	service.embedder = fixedEmbedder{vector: []float32{0, 0, 1}}
	singleIDs, err := service.UpdateCategories(context.Background(), []uint64{2, 3}, "Special")
	if err != nil {
		t.Fatalf("categorize only selected transactions: %v", err)
	}
	if len(singleIDs) != 2 || singleIDs[0] != 2 || singleIDs[1] != 3 {
		t.Fatalf("selected categorized IDs = %v, want [2 3]", singleIDs)
	}
	if err := db.Order("id").Find(&categorized).Error; err != nil {
		t.Fatalf("read selected category update through GORM: %v", err)
	}
	if categorized[0].Category != "Groceries" || categorized[1].Category != "Special" || categorized[2].Category != "Special" {
		t.Fatalf("selected category update affected the wrong transactions: %#v", categorized)
	}
	if err := db.Order("transaction_id").Find(&refreshed).Error; err != nil {
		t.Fatalf("read embeddings after selected update through GORM: %v", err)
	}
	if !slices.Equal(refreshed[0].Embedding.Slice(), unchangedVector) ||
		!refreshed[0].EmbeddedAt.Equal(unchangedAt) ||
		refreshed[0].CategorySnapshot != unchangedCategory {
		t.Fatalf("selected update changed non-selected embedding %d", refreshed[0].TransactionID)
	}
	for _, embedding := range refreshed[1:] {
		if embedding.CategorySnapshot != "Special" || !slices.Equal(embedding.Embedding.Slice(), []float32{0, 0, 1}) {
			t.Fatalf("selected transaction embedding was not refreshed: %#v", embedding)
		}
	}

	autoTransactions := []searchTestTransaction{
		{ID: 4, Date: march5, Description: "Airline ticket one", Amount: decimal.RequireFromString("100"), TransactionType: "debit", Category: "Travel"},
		{ID: 5, Date: march5, Description: "Airline ticket two", Amount: decimal.RequireFromString("110"), TransactionType: "debit", Category: "Travel"},
		{ID: 6, Date: march5, Description: "Airline ticket three", Amount: decimal.RequireFromString("120"), TransactionType: "debit", Category: "Travel"},
		{ID: 7, Date: march5, Description: "Flight booking", Amount: decimal.RequireFromString("130"), TransactionType: "debit"},
	}
	if err := db.Create(&autoTransactions).Error; err != nil {
		t.Fatalf("insert auto-categorization transactions through GORM: %v", err)
	}
	autoEmbeddings := make([]searchTestEmbedding, len(autoTransactions))
	for index, transaction := range autoTransactions {
		vector := pgvector.NewVector([]float32{0, 1, 0})
		autoEmbeddings[index] = searchTestEmbedding{
			TransactionID: transaction.ID, Embedding: vector, DescriptionEmbedding: vector,
			Model: "mock-model", DescriptionSnapshot: transaction.Description,
			DescriptionEmbeddingSnapshot: transaction.Description, CategorySnapshot: transaction.Category,
			EmbeddedAt: march5,
		}
	}
	if err := db.Create(&autoEmbeddings).Error; err != nil {
		t.Fatalf("insert auto-categorization embeddings through GORM: %v", err)
	}
	unembedded := searchTestTransaction{
		ID: 8, Date: march5, Description: "New transaction without a vector",
		Amount: decimal.RequireFromString("25"), TransactionType: "debit",
	}
	if err := db.Create(&unembedded).Error; err != nil {
		t.Fatalf("insert unembedded uncategorized transaction: %v", err)
	}
	manualUpdateCandidate := searchTestTransaction{
		ID: 9, Date: march5, Description: "Another special purchase",
		Amount: decimal.RequireFromString("35"), TransactionType: "debit",
	}
	if err := db.Create(&manualUpdateCandidate).Error; err != nil {
		t.Fatalf("insert manual-update suggestion candidate: %v", err)
	}
	manualUpdateEmbedding := searchTestEmbedding{
		TransactionID: 9, Embedding: pgvector.NewVector([]float32{0, 0, 1}),
		DescriptionEmbedding: pgvector.NewVector([]float32{0, 0, 1}), Model: "mock-model",
		DescriptionSnapshot:          manualUpdateCandidate.Description,
		DescriptionEmbeddingSnapshot: manualUpdateCandidate.Description, EmbeddedAt: march5,
	}
	if err := db.Create(&manualUpdateEmbedding).Error; err != nil {
		t.Fatalf("insert manual-update candidate embedding: %v", err)
	}
	_, reviewSuggestions, err := service.CategorySuggestions(context.Background(), 100, 5, 1, 0.85)
	if err != nil {
		t.Fatalf("suggest categories after manual update: %v", err)
	}
	manualCategoryFound := false
	for _, suggestion := range reviewSuggestions {
		if suggestion.TransactionID == 9 && suggestion.Category == "Special" && suggestion.Agreement >= 1 {
			manualCategoryFound = true
		}
	}
	if !manualCategoryFound {
		t.Fatalf("manual category update did not inform suggestions: %#v", reviewSuggestions)
	}
	pending, suggestions, err := service.CategorySuggestions(context.Background(), 100, 5, 3, 0.85)
	if err != nil {
		t.Fatalf("preview category suggestions: %v", err)
	}
	if len(pending) != 3 || len(suggestions) != 1 || suggestions[0].TransactionID != 7 || suggestions[0].Category != "Travel" {
		t.Fatalf("unexpected category preview: pending=%#v suggestions=%#v", pending, suggestions)
	}
	var stillUncategorized searchTestTransaction
	if err := db.First(&stillUncategorized, 7).Error; err != nil {
		t.Fatalf("read transaction after preview: %v", err)
	}
	if stillUncategorized.Category != "" {
		t.Fatalf("category preview mutated transaction: %q", stillUncategorized.Category)
	}

	assignments, skipped, err := service.AutoCategorize(context.Background(), 100, 5, 3, 0.85)
	if err != nil {
		t.Fatalf("auto-categorize: %v", err)
	}
	if skipped != 2 || len(assignments) != 1 || assignments[0].TransactionID != 7 || assignments[0].Category != "Travel" || assignments[0].Agreement != 3 {
		t.Fatalf("unexpected auto-categorization result: assignments=%#v skipped=%d", assignments, skipped)
	}
	var automaticallyCategorized searchTestTransaction
	if err := db.First(&automaticallyCategorized, 7).Error; err != nil {
		t.Fatalf("read automatically categorized transaction: %v", err)
	}
	if automaticallyCategorized.Category != "Travel" {
		t.Fatalf("automatic category = %q, want Travel", automaticallyCategorized.Category)
	}
	categories, err := service.ListCategories(context.Background())
	if err != nil {
		t.Fatalf("list categories: %v", err)
	}
	if !slices.Equal(categories, []string{"Groceries", "Special", "Travel"}) {
		t.Fatalf("categories = %#v, want all distinct non-empty categories", categories)
	}
}

func TestEmbeddingInputIncludesCategory(t *testing.T) {
	if got := embeddingInput(" Coffee shop ", " Dining "); got != "Coffee shop\nCategory: Dining" {
		t.Fatalf("embeddingInput() = %q", got)
	}
	if got := embeddingInput(" Coffee shop ", " "); got != "Coffee shop" {
		t.Fatalf("embeddingInput() without category = %q", got)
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
