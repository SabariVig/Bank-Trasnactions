package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pgvector/pgvector-go"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"pg-bank-embeddings/internal/embedding"
	"pg-bank-embeddings/internal/model"
)

type Service struct {
	db                *gorm.DB
	embedder          embedding.Embedder
	modelName         string
	batchSize         int
	transactionsTable string
	embeddingsTable   string
}

func New(db *gorm.DB, embedder embedding.Embedder, modelName string, batchSize int) *Service {
	return &Service{
		db: db, embedder: embedder, modelName: modelName, batchSize: batchSize,
		transactionsTable: "bank_transactions",
		embeddingsTable:   "transaction_description_embeddings",
	}
}

func (s *Service) CreateTransaction(ctx context.Context, transaction *model.Transaction) error {
	if err := s.db.WithContext(ctx).Create(transaction).Error; err != nil {
		return fmt.Errorf("create transaction: %w", err)
	}
	return nil
}

func (s *Service) ImportTransactions(ctx context.Context, transactions []model.Transaction) error {
	if len(transactions) == 0 {
		return errors.New("CSV contains no transaction rows")
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.CreateInBatches(&transactions, 500).Error
	})
	if err != nil {
		return fmt.Errorf("import transactions: %w", err)
	}
	return nil
}

func (s *Service) ListTransactions(ctx context.Context, limit, offset int) ([]model.Transaction, error) {
	var transactions []model.Transaction
	err := s.db.WithContext(ctx).
		Order("id DESC").
		Limit(limit).
		Offset(offset).
		Find(&transactions).Error
	if err != nil {
		return nil, fmt.Errorf("list transactions: %w", err)
	}
	return transactions, nil
}

func (s *Service) ListTransactionsByDate(ctx context.Context, from, to time.Time) ([]model.Transaction, error) {
	var transactions []model.Transaction
	err := s.db.WithContext(ctx).
		Where("date >= ? AND date <= ?", from, to).
		Order("date DESC, id DESC").
		Find(&transactions).Error
	if err != nil {
		return nil, fmt.Errorf("list transactions by date: %w", err)
	}
	return transactions, nil
}

func (s *Service) UpdateComments(ctx context.Context, transactionIDs []uint64, comments string) error {
	if len(transactionIDs) == 0 {
		return errors.New("no comment updates supplied")
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Table(s.transactionsTable).
			Where("id IN ?", transactionIDs).
			Updates(map[string]any{"comments": comments, "updated_at": time.Now().UTC()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(transactionIDs)) {
			return fmt.Errorf("updated %d of %d requested transactions", result.RowsAffected, len(transactionIDs))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("update transaction comments: %w", err)
	}
	return nil
}

func (s *Service) Backfill(ctx context.Context) (int, error) {
	total := 0
	for {
		pending, err := s.pendingEmbeddings(ctx)
		if err != nil {
			return total, err
		}
		if len(pending) == 0 {
			return total, nil
		}

		inputs := make([]string, len(pending))
		for index := range pending {
			inputs[index] = pending[index].Description
		}

		vectors, err := s.embedder.Embed(ctx, inputs)
		if err != nil {
			return total, err
		}

		now := time.Now().UTC()
		embeddings := make([]model.TransactionEmbedding, len(pending))
		for index := range pending {
			embeddings[index] = model.TransactionEmbedding{
				TransactionID:       pending[index].ID,
				Embedding:           pgvector.NewVector(vectors[index]),
				Model:               s.modelName,
				DescriptionSnapshot: pending[index].Description,
				EmbeddedAt:          now,
			}
		}

		err = s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "transaction_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"embedding", "model", "description_snapshot", "embedded_at",
			}),
		}).Create(&embeddings).Error
		if err != nil {
			return total, fmt.Errorf("store embeddings: %w", err)
		}
		total += len(embeddings)
	}
}

func (s *Service) pendingEmbeddings(ctx context.Context) ([]model.PendingEmbedding, error) {
	var pending []model.PendingEmbedding
	err := s.db.WithContext(ctx).Raw(`
		SELECT t.id, t.description
		FROM bank_transactions AS t
		LEFT JOIN transaction_description_embeddings AS e
		  ON e.transaction_id = t.id
		WHERE btrim(t.description) <> ''
		  AND (
		    e.transaction_id IS NULL
		    OR e.model <> ?
		    OR e.description_snapshot IS DISTINCT FROM t.description
		  )
		ORDER BY t.id
		LIMIT ?`, s.modelName, s.batchSize).Scan(&pending).Error
	if err != nil {
		return nil, fmt.Errorf("find transactions needing embeddings: %w", err)
	}
	return pending, nil
}

func (s *Service) Search(ctx context.Context, query string, from, to *time.Time, limit int) ([]model.SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("search query cannot be empty")
	}

	vectors, err := s.embedder.Embed(ctx, []string{query})
	if err != nil {
		return nil, err
	}
	queryVector := pgvector.NewVector(vectors[0])

	statement := fmt.Sprintf(`
		SELECT
		  t.id,
		  t.date,
		  t.description,
		  t.amount,
		  t.transaction_type,
		  t.comments,
		  1 - (e.embedding <=> ?) AS similarity
		FROM %s AS e
		JOIN %s AS t ON t.id = e.transaction_id
		WHERE e.model = ?`, quotedTable(s.embeddingsTable), quotedTable(s.transactionsTable))
	arguments := []any{queryVector, s.modelName}
	if from != nil && to != nil {
		statement += " AND t.date >= ? AND t.date <= ?"
		arguments = append(arguments, *from, *to)
	}
	statement += " ORDER BY e.embedding <=> ? LIMIT ?"
	arguments = append(arguments, queryVector, limit)

	var results []model.SearchResult
	err = s.db.WithContext(ctx).Raw(statement, arguments...).Scan(&results).Error
	if err != nil {
		return nil, fmt.Errorf("semantic search: %w", err)
	}
	return results, nil
}

func (s *Service) FuzzySearch(ctx context.Context, query string, from, to *time.Time, limit int) ([]model.SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("search query cannot be empty")
	}

	statement := fmt.Sprintf(`
		SELECT
		  t.id,
		  t.date,
		  t.description,
		  t.amount,
		  t.transaction_type,
		  t.comments,
		  1 - (t.description <-> ?::text) AS similarity
		FROM %s AS t`, quotedTable(s.transactionsTable))
	arguments := []any{query}
	if from != nil && to != nil {
		statement += " WHERE t.date >= ? AND t.date <= ?"
		arguments = append(arguments, *from, *to)
	}
	statement += " ORDER BY t.description <-> ?::text, t.date DESC, t.id DESC LIMIT ?"
	arguments = append(arguments, query, limit)

	var results []model.SearchResult
	err := s.db.WithContext(ctx).Raw(statement, arguments...).Scan(&results).Error
	if err != nil {
		return nil, fmt.Errorf("fuzzy search: %w", err)
	}
	return results, nil
}

func (s *Service) Ping(ctx context.Context) error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

func quotedTable(name string) string {
	for _, character := range name {
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') && character != '_' {
			panic("unsafe internal table name")
		}
	}
	if name == "" {
		panic("empty internal table name")
	}
	return `"` + name + `"`
}
