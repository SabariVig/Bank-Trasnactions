package service

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"
	"github.com/shopspring/decimal"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"pg-bank-embeddings/internal/embedding"
)

// This opt-in evaluation exercises the real suggestion query with actual model
// embeddings. Temporary tables are scoped to a single transaction and rolled back.
func TestSyntheticCategoryAccuracy(t *testing.T) {
	dsn, endpoint, model := os.Getenv("TEST_DATABASE_URL"), os.Getenv("EVAL_EMBEDDING_URL"), os.Getenv("EVAL_EMBEDDING_MODEL")
	if dsn == "" || endpoint == "" || model == "" {
		t.Skip("set TEST_DATABASE_URL, EVAL_EMBEDDING_URL, EVAL_EMBEDDING_MODEL and EVAL_EMBEDDING_DIMENSIONS")
	}
	dim, err := strconv.Atoi(os.Getenv("EVAL_EMBEDDING_DIMENSIONS"))
	if err != nil || dim < 1 {
		t.Fatal("invalid EVAL_EMBEDDING_DIMENSIONS")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	for _, q := range []string{
		`CREATE TEMP TABLE eval_transactions (id bigint primary key, date date not null, description text not null, amount numeric not null, transaction_type text not null, category text not null, updated_at timestamptz not null) ON COMMIT DROP`,
		fmt.Sprintf(`CREATE TEMP TABLE eval_embeddings (transaction_id bigint primary key, embedding vector(%d) not null, description_embedding vector(%d) not null, model text not null, description_snapshot text not null, description_embedding_snapshot text not null, category_snapshot text not null, embedded_at timestamptz not null) ON COMMIT DROP`, dim, dim),
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	type group struct {
		category string
		phrases  [5]string
	}
	groups := []group{
		{"Groceries", [5]string{"supermarket groceries", "fresh vegetables market", "grocery store food", "fruit and vegetables", "weekly food shopping"}},
		{"Dining", [5]string{"restaurant dinner", "cafe coffee and pastry", "lunch at restaurant", "takeaway meal", "pizza restaurant order"}},
		{"Transport", [5]string{"taxi ride", "bus ticket", "train fare", "metro transit ticket", "cab transportation"}},
		{"Utilities", [5]string{"electricity bill", "water utility bill", "household gas bill", "power utility payment", "electric utility charge"}},
		{"Healthcare", [5]string{"pharmacy medicine", "doctor consultation", "medical clinic appointment", "prescription medication", "dental treatment"}},
		{"Entertainment", [5]string{"cinema movie ticket", "concert admission", "theatre show ticket", "streaming subscription", "museum admission"}},
		{"Shopping", [5]string{"clothing store purchase", "shoe shop purchase", "apparel retailer", "clothes and accessories", "fashion boutique"}},
		{"Travel", [5]string{"hotel room booking", "flight ticket booking", "airline fare", "holiday hotel stay", "airport flight reservation"}},
		{"Education", [5]string{"university tuition payment", "online course fee", "school tuition", "education class registration", "training course payment"}},
		{"Rent", [5]string{"monthly apartment rent", "rental payment apartment", "house rent payment", "residential lease payment", "monthly housing rent"}},
	}
	// Each category has 20 distinct fictional merchants, 16 for reference and
	// four held out. Ten descriptions per merchant yield 2,000 examples.
	var rows []searchTestTransaction
	truth := map[uint64]string{}
	for _, g := range groups {
		for merchant := 0; merchant < 20; merchant++ {
			for variant := 0; variant < 10; variant++ {
				id := uint64(len(rows) + 1)
				// Opaque merchant IDs avoid revealing the category in the description.
				description := fmt.Sprintf("%s at merchant %03d ref %02d", g.phrases[variant%5], len(rows)/200*20+merchant, variant)
				category := g.category
				if merchant >= 16 {
					truth[id] = category
					category = ""
				}
				rows = append(rows, searchTestTransaction{ID: id, Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Description: description, Amount: decimal.NewFromInt(10), TransactionType: "debit", Category: category})
			}
		}
	}
	if err := tx.Table("eval_transactions").CreateInBatches(rows, 200).Error; err != nil {
		t.Fatal(err)
	}
	client := embedding.NewClient(endpoint, model, dim)
	for start := 0; start < len(rows); start += 50 {
		end := min(start+50, len(rows))
		inputs := make([]string, end-start)
		for i := start; i < end; i++ {
			inputs[i-start] = rows[i].Description
		}
		vectors, err := client.Embed(context.Background(), inputs)
		if err != nil {
			t.Fatal(err)
		}
		values := make([]searchTestEmbedding, 0, end-start)
		for i := start; i < end; i++ {
			v := pgvector.NewVector(vectors[i-start])
			values = append(values, searchTestEmbedding{TransactionID: rows[i].ID, Embedding: v, DescriptionEmbedding: v, Model: model, DescriptionSnapshot: rows[i].Description, DescriptionEmbeddingSnapshot: rows[i].Description, CategorySnapshot: rows[i].Category, EmbeddedAt: time.Now()})
		}
		if err := tx.Table("eval_embeddings").CreateInBatches(values, 50).Error; err != nil {
			t.Fatal(err)
		}
	}
	svc := New(tx, client, model, 50)
	svc.transactionsTable = "eval_transactions"
	svc.embeddingsTable = "eval_embeddings"
	for _, setting := range []struct {
		name      string
		agreement int
		threshold float64
	}{{"review", 1, -1}, {"automatic", 3, 0.85}} {
		pending, suggestions, err := svc.CategorySuggestions(context.Background(), len(truth), 5, setting.agreement, setting.threshold)
		if err != nil {
			t.Fatal(err)
		}
		correct := 0
		byCategory := map[string][3]int{}
		for _, row := range pending {
			v := byCategory[truth[row.ID]]
			v[0]++
			byCategory[truth[row.ID]] = v
		}
		for _, suggestion := range suggestions {
			expected := truth[suggestion.TransactionID]
			v := byCategory[expected]
			v[1]++
			if suggestion.Category == expected {
				correct++
				v[2]++
			}
			byCategory[expected] = v
		}
		t.Logf("%s: pending=%d suggested=%d correct=%d coverage=%.2f%% precision=%.2f%% overall=%.2f%%", setting.name, len(pending), len(suggestions), correct, 100*float64(len(suggestions))/float64(len(pending)), 100*float64(correct)/float64(max(1, len(suggestions))), 100*float64(correct)/float64(len(pending)))
		for _, g := range groups {
			v := byCategory[g.category]
			t.Logf("%s %s: total=%d suggested=%d correct=%d", setting.name, g.category, v[0], v[1], v[2])
		}
		if len(pending) != len(truth) {
			t.Fatalf("expected %d held-out transactions, got %d", len(truth), len(pending))
		}
	}
}
