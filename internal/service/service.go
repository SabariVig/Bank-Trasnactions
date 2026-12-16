package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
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

var ErrTransactionNotFound = errors.New("transaction not found")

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

// CategoryTotals returns all-time debit spending grouped by category.
func (s *Service) CategoryTotals(ctx context.Context) ([]model.CategoryTotal, error) {
	totals := make([]model.CategoryTotal, 0)
	statement := fmt.Sprintf(`SELECT btrim(category) AS category, sum(amount) AS total, count(*) AS count FROM %s WHERE transaction_type = 'debit' GROUP BY btrim(category) ORDER BY sum(amount) DESC, category`, quotedTable(s.transactionsTable))
	if err := s.db.WithContext(ctx).Raw(statement).Scan(&totals).Error; err != nil {
		return nil, fmt.Errorf("category totals: %w", err)
	}
	return totals, nil
}

// ListCategories returns the non-empty categories currently used by transactions.
// Trimming and de-duplicating here gives every category picker the same canonical list.
func (s *Service) ListCategories(ctx context.Context) ([]string, error) {
	categories := make([]string, 0)
	statement := fmt.Sprintf(`
		SELECT DISTINCT btrim(category) AS category
		FROM %s
		WHERE btrim(category) <> ''
		ORDER BY category`, quotedTable(s.transactionsTable))
	err := s.db.WithContext(ctx).Raw(statement).Scan(&categories).Error
	if err != nil {
		return nil, fmt.Errorf("list transaction categories: %w", err)
	}
	return categories, nil
}

// UpdateSingleCategory is the one-row form of UpdateCategories.
func (s *Service) UpdateSingleCategory(ctx context.Context, transactionID uint64, category string) ([]uint64, error) {
	return s.UpdateCategories(ctx, []uint64{transactionID}, category)
}

// UpdateCategories updates and re-embeds exactly the selected transactions. It
// deliberately performs no similarity lookup, so every other stored vector and
// category remains unchanged.
func (s *Service) UpdateCategories(ctx context.Context, transactionIDs []uint64, category string) ([]uint64, error) {
	category = strings.TrimSpace(category)
	if len(transactionIDs) == 0 {
		return nil, errors.New("no transaction IDs supplied")
	}
	if category == "" {
		return nil, errors.New("category cannot be empty")
	}

	seen := make(map[uint64]struct{}, len(transactionIDs))
	for _, transactionID := range transactionIDs {
		if transactionID == 0 {
			return nil, errors.New("transaction_id must be greater than zero")
		}
		if _, duplicate := seen[transactionID]; duplicate {
			return nil, fmt.Errorf("transaction_id %d appears more than once", transactionID)
		}
		seen[transactionID] = struct{}{}
	}

	var selected []model.Transaction
	err := s.db.WithContext(ctx).Table(s.transactionsTable).
		Where("id IN ?", transactionIDs).Find(&selected).Error
	if err != nil {
		return nil, fmt.Errorf("load selected transactions for category: %w", err)
	}
	if len(selected) != len(transactionIDs) {
		return nil, fmt.Errorf("%w: found %d of %d selected transactions", ErrTransactionNotFound, len(selected), len(transactionIDs))
	}
	byID := make(map[uint64]model.Transaction, len(selected))
	for _, transaction := range selected {
		byID[transaction.ID] = transaction
	}

	now := time.Now().UTC()
	embeddings := make([]model.TransactionEmbedding, 0, len(transactionIDs))
	for start := 0; start < len(transactionIDs); start += s.batchSize {
		end := min(start+s.batchSize, len(transactionIDs))
		descriptionInputs := make([]string, end-start)
		searchInputs := make([]string, end-start)
		for index := start; index < end; index++ {
			description := byID[transactionIDs[index]].Description
			descriptionInputs[index-start] = description
			searchInputs[index-start] = embeddingInput(description, category)
		}
		descriptionVectors, embedErr := s.embedder.Embed(ctx, descriptionInputs)
		if embedErr != nil {
			return nil, embedErr
		}
		searchVectors, embedErr := s.embedder.Embed(ctx, searchInputs)
		if embedErr != nil {
			return nil, embedErr
		}
		for index := start; index < end; index++ {
			transaction := byID[transactionIDs[index]]
			embeddings = append(embeddings, model.TransactionEmbedding{
				TransactionID: transaction.ID, Embedding: pgvector.NewVector(searchVectors[index-start]),
				DescriptionEmbedding: pgvector.NewVector(descriptionVectors[index-start]), Model: s.modelName,
				DescriptionSnapshot: transaction.Description, DescriptionEmbeddingSnapshot: transaction.Description,
				CategorySnapshot: category, EmbeddedAt: now,
			})
		}
	}

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Table(s.transactionsTable).Where("id IN ?", transactionIDs).
			Updates(map[string]any{"category": category, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(transactionIDs)) {
			return fmt.Errorf("updated %d of %d requested transactions", result.RowsAffected, len(transactionIDs))
		}
		return tx.Table(s.embeddingsTable).Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "transaction_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"embedding", "description_embedding", "model", "description_snapshot",
				"description_embedding_snapshot", "category_snapshot", "embedded_at",
			}),
		}).CreateInBatches(&embeddings, s.batchSize).Error
	})
	if err != nil {
		return nil, fmt.Errorf("update selected transaction categories: %w", err)
	}
	return append([]uint64(nil), transactionIDs...), nil
}

// UpdateCategory is the one-seed form of UpdateSimilarCategories.
func (s *Service) UpdateCategory(ctx context.Context, transactionID uint64, category string, threshold float64) ([]uint64, error) {
	return s.UpdateSimilarCategories(ctx, []uint64{transactionID}, category, threshold)
}

// UpdateSimilarCategories applies category to every seed transaction and the
// union of their embedded cosine-similarity matches.
func (s *Service) UpdateSimilarCategories(ctx context.Context, transactionIDs []uint64, category string, threshold float64) ([]uint64, error) {
	category = strings.TrimSpace(category)
	if len(transactionIDs) == 0 {
		return nil, errors.New("no transaction IDs supplied")
	}
	if category == "" {
		return nil, errors.New("category cannot be empty")
	}
	if threshold < -1 || threshold > 1 {
		return nil, errors.New("similarity_threshold must be between -1 and 1")
	}

	seen := make(map[uint64]struct{}, len(transactionIDs))
	for _, transactionID := range transactionIDs {
		if transactionID == 0 {
			return nil, errors.New("transaction_id must be greater than zero")
		}
		if _, duplicate := seen[transactionID]; duplicate {
			return nil, fmt.Errorf("transaction_id %d appears more than once", transactionID)
		}
		seen[transactionID] = struct{}{}
	}
	var seeds []model.Transaction
	if err := s.db.WithContext(ctx).Table(s.transactionsTable).Where("id IN ?", transactionIDs).Find(&seeds).Error; err != nil {
		return nil, fmt.Errorf("load category seed transactions: %w", err)
	}
	if len(seeds) != len(transactionIDs) {
		return nil, fmt.Errorf("%w: found %d of %d category seeds", ErrTransactionNotFound, len(seeds), len(transactionIDs))
	}
	seedByID := make(map[uint64]model.Transaction, len(seeds))
	for _, seed := range seeds {
		seedByID[seed.ID] = seed
	}

	affectedByID := make(map[uint64]model.PendingEmbedding)
	statement := fmt.Sprintf(`
		SELECT t.id, t.description, t.category
		FROM %s AS e
		JOIN %s AS t ON t.id = e.transaction_id
		WHERE e.model = ?
		  AND e.description_embedding_snapshot = t.description
		  AND 1 - (e.description_embedding <=> ?) >= ?
		ORDER BY t.id`, quotedTable(s.embeddingsTable), quotedTable(s.transactionsTable))
	for _, transactionID := range transactionIDs {
		seed := seedByID[transactionID]
		var stored model.TransactionEmbedding
		err := s.db.WithContext(ctx).Table(s.embeddingsTable).
			Where("transaction_id = ? AND model = ?", transactionID, s.modelName).
			Take(&stored).Error
		var seedVector pgvector.Vector
		if err == nil && stored.DescriptionEmbeddingSnapshot == seed.Description {
			seedVector = stored.DescriptionEmbedding
		} else if err == nil || errors.Is(err, gorm.ErrRecordNotFound) {
			vectors, embedErr := s.embedder.Embed(ctx, []string{seed.Description})
			if embedErr != nil {
				return nil, embedErr
			}
			seedVector = pgvector.NewVector(vectors[0])
		} else {
			return nil, fmt.Errorf("load category seed embedding: %w", err)
		}

		var matches []model.PendingEmbedding
		if err := s.db.WithContext(ctx).Raw(statement, s.modelName, seedVector, threshold).Scan(&matches).Error; err != nil {
			return nil, fmt.Errorf("find similar transactions for category: %w", err)
		}
		for _, match := range matches {
			affectedByID[match.ID] = match
		}
		affectedByID[seed.ID] = model.PendingEmbedding{ID: seed.ID, Description: seed.Description, Category: seed.Category}
	}

	affected := make([]model.PendingEmbedding, 0, len(affectedByID))
	for _, match := range affectedByID {
		affected = append(affected, match)
	}
	sort.Slice(affected, func(left, right int) bool { return affected[left].ID < affected[right].ID })

	now := time.Now().UTC()
	embeddings := make([]model.TransactionEmbedding, 0, len(affected))
	for start := 0; start < len(affected); start += s.batchSize {
		end := min(start+s.batchSize, len(affected))
		descriptionInputs := make([]string, end-start)
		searchInputs := make([]string, end-start)
		for index := start; index < end; index++ {
			descriptionInputs[index-start] = affected[index].Description
			searchInputs[index-start] = embeddingInput(affected[index].Description, category)
		}
		descriptionVectors, embedErr := s.embedder.Embed(ctx, descriptionInputs)
		if embedErr != nil {
			return nil, embedErr
		}
		searchVectors, embedErr := s.embedder.Embed(ctx, searchInputs)
		if embedErr != nil {
			return nil, embedErr
		}
		for index := start; index < end; index++ {
			embeddings = append(embeddings, model.TransactionEmbedding{
				TransactionID: affected[index].ID, Embedding: pgvector.NewVector(searchVectors[index-start]),
				DescriptionEmbedding: pgvector.NewVector(descriptionVectors[index-start]), Model: s.modelName,
				DescriptionSnapshot:          affected[index].Description,
				DescriptionEmbeddingSnapshot: affected[index].Description, CategorySnapshot: category, EmbeddedAt: now,
			})
		}
	}

	ids := make([]uint64, len(affected))
	for index := range affected {
		ids[index] = affected[index].ID
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Table(s.transactionsTable).Where("id IN ?", ids).
			Updates(map[string]any{"category": category, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(ids)) {
			return fmt.Errorf("updated %d of %d matched transactions", result.RowsAffected, len(ids))
		}
		return tx.Table(s.embeddingsTable).Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "transaction_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"embedding", "description_embedding", "model", "description_snapshot",
				"description_embedding_snapshot", "category_snapshot", "embedded_at",
			}),
		}).CreateInBatches(&embeddings, s.batchSize).Error
	})
	if err != nil {
		return nil, fmt.Errorf("update similar transaction categories: %w", err)
	}
	return ids, nil
}

// CategorySuggestions returns uncategorized transactions and any category that
// has enough support from their nearest previously categorized neighbors. It is
// read-only so callers can present the proposals for review before applying them.
func (s *Service) CategorySuggestions(ctx context.Context, limit, neighbors, minimumAgreement int, threshold float64) ([]model.Transaction, []model.CategoryAssignment, error) {
	if limit < 1 || neighbors < 1 || minimumAgreement < 1 || minimumAgreement > neighbors {
		return nil, nil, errors.New("invalid category suggestion settings")
	}
	if threshold < -1 || threshold > 1 {
		return nil, nil, errors.New("similarity_threshold must be between -1 and 1")
	}

	var pending []model.Transaction
	pendingStatement := fmt.Sprintf(`
		SELECT t.*
		FROM %s AS t
		WHERE btrim(t.category) = ''
		ORDER BY t.id
		LIMIT ?`, quotedTable(s.transactionsTable))
	if err := s.db.WithContext(ctx).Raw(pendingStatement, limit).Scan(&pending).Error; err != nil {
		return nil, nil, fmt.Errorf("find transactions for category suggestions: %w", err)
	}
	if len(pending) == 0 {
		return []model.Transaction{}, []model.CategoryAssignment{}, nil
	}
	pendingIDs := make([]uint64, len(pending))
	for index := range pending {
		pendingIDs[index] = pending[index].ID
	}

	var candidates []model.CategoryCandidate
	candidateStatement := fmt.Sprintf(`
		SELECT
		  pending.id AS transaction_id,
		  neighbor.neighbor_id,
		  neighbor.category,
		  neighbor.similarity
		FROM (
		  SELECT t.id, e.description_embedding
		  FROM %s AS t
		  JOIN %s AS e ON e.transaction_id = t.id
		  WHERE t.id IN ?
		    AND e.model = ?
		    AND e.description_embedding_snapshot = t.description
		) AS pending
		CROSS JOIN LATERAL (
		  SELECT
		    categorized.id AS neighbor_id,
		    categorized.category,
		    1 - (candidate.description_embedding <=> pending.description_embedding) AS similarity
		  FROM %s AS candidate
		  JOIN %s AS categorized ON categorized.id = candidate.transaction_id
		  WHERE candidate.model = ?
		    AND candidate.description_embedding_snapshot = categorized.description
		    AND btrim(categorized.category) <> ''
		    AND categorized.id <> pending.id
		  ORDER BY candidate.description_embedding <=> pending.description_embedding
		  LIMIT ?
		) AS neighbor
		ORDER BY pending.id, neighbor.similarity DESC`,
		quotedTable(s.transactionsTable), quotedTable(s.embeddingsTable),
		quotedTable(s.embeddingsTable), quotedTable(s.transactionsTable))
	if err := s.db.WithContext(ctx).Raw(candidateStatement, pendingIDs, s.modelName, s.modelName, neighbors).Scan(&candidates).Error; err != nil {
		return nil, nil, fmt.Errorf("find categorized neighbors: %w", err)
	}

	type categoryScore struct {
		count int
		sum   float64
	}
	scores := make(map[uint64]map[string]categoryScore, len(pending))
	for _, candidate := range candidates {
		if candidate.Similarity < threshold {
			continue
		}
		if scores[candidate.TransactionID] == nil {
			scores[candidate.TransactionID] = make(map[string]categoryScore)
		}
		score := scores[candidate.TransactionID][candidate.Category]
		score.count++
		score.sum += candidate.Similarity
		scores[candidate.TransactionID][candidate.Category] = score
	}

	proposed := make([]model.CategoryAssignment, 0, len(pending))
	for _, transaction := range pending {
		bestCategory := ""
		best := categoryScore{}
		for category, score := range scores[transaction.ID] {
			if score.count > best.count ||
				(score.count == best.count && score.sum > best.sum) ||
				(score.count == best.count && score.sum == best.sum && (bestCategory == "" || category < bestCategory)) {
				bestCategory = category
				best = score
			}
		}
		if best.count >= minimumAgreement {
			proposed = append(proposed, model.CategoryAssignment{
				TransactionID: transaction.ID, Category: bestCategory,
				Confidence: best.sum / float64(best.count), Agreement: best.count,
			})
		}
	}

	return pending, proposed, nil
}

func (s *Service) AutoCategorize(ctx context.Context, limit, neighbors, minimumAgreement int, threshold float64) ([]model.CategoryAssignment, int, error) {
	pending, proposed, err := s.CategorySuggestions(ctx, limit, neighbors, minimumAgreement, threshold)
	if err != nil {
		return nil, 0, err
	}
	applied, err := s.ApplyCategoryAssignments(ctx, proposed)
	if err != nil {
		return nil, 0, err
	}
	return applied, len(pending) - len(applied), nil
}

// ApplyCategoryAssignments accepts reviewed suggestions without overwriting a
// category that may have been set since the review was opened.
func (s *Service) ApplyCategoryAssignments(ctx context.Context, assignments []model.CategoryAssignment) ([]model.CategoryAssignment, error) {
	if len(assignments) == 0 {
		return []model.CategoryAssignment{}, nil
	}
	ids := make([]uint64, len(assignments))
	for index := range assignments {
		ids[index] = assignments[index].TransactionID
	}
	var transactions []model.Transaction
	if err := s.db.WithContext(ctx).Table(s.transactionsTable).Where("id IN ?", ids).Find(&transactions).Error; err != nil {
		return nil, fmt.Errorf("load auto-categorization assignments: %w", err)
	}
	if len(transactions) != len(assignments) {
		return nil, fmt.Errorf("%w: found %d of %d proposed transactions", ErrTransactionNotFound, len(transactions), len(assignments))
	}
	byID := make(map[uint64]model.Transaction, len(transactions))
	for _, transaction := range transactions {
		byID[transaction.ID] = transaction
	}

	now := time.Now().UTC()
	embeddings := make([]model.TransactionEmbedding, 0, len(assignments))
	for start := 0; start < len(assignments); start += s.batchSize {
		end := min(start+s.batchSize, len(assignments))
		descriptionInputs := make([]string, end-start)
		searchInputs := make([]string, end-start)
		for index := start; index < end; index++ {
			assignment := assignments[index]
			description := byID[assignment.TransactionID].Description
			descriptionInputs[index-start] = description
			searchInputs[index-start] = embeddingInput(description, assignment.Category)
		}
		descriptionVectors, err := s.embedder.Embed(ctx, descriptionInputs)
		if err != nil {
			return nil, err
		}
		searchVectors, err := s.embedder.Embed(ctx, searchInputs)
		if err != nil {
			return nil, err
		}
		for index := start; index < end; index++ {
			assignment := assignments[index]
			description := byID[assignment.TransactionID].Description
			embeddings = append(embeddings, model.TransactionEmbedding{
				TransactionID: assignment.TransactionID, Embedding: pgvector.NewVector(searchVectors[index-start]),
				DescriptionEmbedding: pgvector.NewVector(descriptionVectors[index-start]), Model: s.modelName,
				DescriptionSnapshot: description, DescriptionEmbeddingSnapshot: description,
				CategorySnapshot: assignment.Category, EmbeddedAt: now,
			})
		}
	}

	applied := make([]model.CategoryAssignment, 0, len(assignments))
	appliedEmbeddings := make([]model.TransactionEmbedding, 0, len(assignments))
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for index, assignment := range assignments {
			result := tx.Table(s.transactionsTable).
				Where("id = ? AND btrim(category) = ''", assignment.TransactionID).
				Updates(map[string]any{"category": assignment.Category, "updated_at": now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 1 {
				applied = append(applied, assignment)
				appliedEmbeddings = append(appliedEmbeddings, embeddings[index])
			}
		}
		if len(appliedEmbeddings) == 0 {
			return nil
		}
		return tx.Table(s.embeddingsTable).Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "transaction_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"embedding", "description_embedding", "model", "description_snapshot",
				"description_embedding_snapshot", "category_snapshot", "embedded_at",
			}),
		}).CreateInBatches(&appliedEmbeddings, s.batchSize).Error
	})
	if err != nil {
		return nil, fmt.Errorf("apply automatic categories: %w", err)
	}
	return applied, nil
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

		descriptionInputs := make([]string, len(pending))
		searchInputs := make([]string, len(pending))
		for index := range pending {
			descriptionInputs[index] = pending[index].Description
			searchInputs[index] = embeddingInput(pending[index].Description, pending[index].Category)
		}

		descriptionVectors, err := s.embedder.Embed(ctx, descriptionInputs)
		if err != nil {
			return total, err
		}
		searchVectors, err := s.embedder.Embed(ctx, searchInputs)
		if err != nil {
			return total, err
		}

		now := time.Now().UTC()
		embeddings := make([]model.TransactionEmbedding, len(pending))
		for index := range pending {
			embeddings[index] = model.TransactionEmbedding{
				TransactionID:                pending[index].ID,
				Embedding:                    pgvector.NewVector(searchVectors[index]),
				DescriptionEmbedding:         pgvector.NewVector(descriptionVectors[index]),
				Model:                        s.modelName,
				DescriptionSnapshot:          pending[index].Description,
				DescriptionEmbeddingSnapshot: pending[index].Description,
				CategorySnapshot:             pending[index].Category,
				EmbeddedAt:                   now,
			}
		}

		err = s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "transaction_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"embedding", "description_embedding", "model", "description_snapshot",
				"description_embedding_snapshot", "category_snapshot", "embedded_at",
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
		SELECT t.id, t.description, t.category
		FROM bank_transactions AS t
		LEFT JOIN transaction_description_embeddings AS e
		  ON e.transaction_id = t.id
		WHERE btrim(t.description) <> ''
		  AND (
		    e.transaction_id IS NULL
		    OR e.model <> ?
		    OR e.description_snapshot IS DISTINCT FROM t.description
		    OR e.description_embedding_snapshot IS DISTINCT FROM t.description
		    OR e.category_snapshot IS DISTINCT FROM t.category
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
		  t.category,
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
		  t.category,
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

func embeddingInput(description, category string) string {
	description = strings.TrimSpace(description)
	category = strings.TrimSpace(category)
	if category == "" {
		return description
	}
	return description + "\nCategory: " + category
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
