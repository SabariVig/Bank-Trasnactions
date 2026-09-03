package database

import (
	"fmt"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func Open(databaseURL string) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	})
	if err != nil {
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	return db, nil
}

func Migrate(db *gorm.DB, dimensions int) error {
	statements := []string{
		`CREATE EXTENSION IF NOT EXISTS vector`,
		`CREATE EXTENSION IF NOT EXISTS pg_trgm`,
		`CREATE TABLE IF NOT EXISTS bank_transactions (
			id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			date DATE NOT NULL,
			description TEXT NOT NULL,
			amount NUMERIC(18,2) NOT NULL,
			transaction_type TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`ALTER TABLE bank_transactions ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT ''`,
		`DO $$
		BEGIN
			IF EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = 'bank_transactions'
				  AND column_name = 'comments'
			) THEN
				EXECUTE $migration$UPDATE bank_transactions SET category = comments WHERE btrim(comments) <> ''$migration$;
				EXECUTE 'ALTER TABLE bank_transactions DROP COLUMN comments';
			END IF;
		END $$`,
		`CREATE INDEX IF NOT EXISTS bank_transactions_date_idx ON bank_transactions (date)`,
		`CREATE INDEX IF NOT EXISTS bank_transactions_type_idx ON bank_transactions (transaction_type)`,
		`CREATE INDEX IF NOT EXISTS bank_transactions_category_idx ON bank_transactions (category)`,
		`CREATE INDEX IF NOT EXISTS bank_transactions_description_trgm_idx
		 ON bank_transactions USING gist (description gist_trgm_ops(siglen=32))`,
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS transaction_description_embeddings (
			transaction_id BIGINT PRIMARY KEY REFERENCES bank_transactions(id) ON DELETE CASCADE,
			embedding VECTOR(%d) NOT NULL,
			description_embedding VECTOR(%d) NOT NULL,
			model TEXT NOT NULL,
			description_snapshot TEXT NOT NULL,
			description_embedding_snapshot TEXT NOT NULL,
			category_snapshot TEXT NOT NULL DEFAULT '',
			embedded_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`, dimensions, dimensions),
		`ALTER TABLE transaction_description_embeddings ADD COLUMN IF NOT EXISTS category_snapshot TEXT NOT NULL DEFAULT ''`,
		fmt.Sprintf(`ALTER TABLE transaction_description_embeddings
			ADD COLUMN IF NOT EXISTS description_embedding VECTOR(%d)`, dimensions),
		`UPDATE transaction_description_embeddings
		 SET description_embedding = embedding
		 WHERE description_embedding IS NULL`,
		`ALTER TABLE transaction_description_embeddings
			ALTER COLUMN description_embedding SET NOT NULL`,
		`ALTER TABLE transaction_description_embeddings
			ADD COLUMN IF NOT EXISTS description_embedding_snapshot TEXT NOT NULL DEFAULT ''`,
	}

	return db.Transaction(func(tx *gorm.DB) error {
		for _, statement := range statements {
			if err := tx.Exec(statement).Error; err != nil {
				return fmt.Errorf("run database migration: %w", err)
			}
		}

		var vectorType string
		err := tx.Raw(`
			SELECT format_type(attribute.atttypid, attribute.atttypmod)
			FROM pg_attribute AS attribute
			JOIN pg_class AS relation ON relation.oid = attribute.attrelid
			JOIN pg_namespace AS namespace ON namespace.oid = relation.relnamespace
			WHERE namespace.nspname = current_schema()
			  AND relation.relname = 'transaction_description_embeddings'
			  AND attribute.attname = 'embedding'
			  AND NOT attribute.attisdropped`).Scan(&vectorType).Error
		if err != nil {
			return fmt.Errorf("inspect embedding column: %w", err)
		}
		expectedType := fmt.Sprintf("vector(%d)", dimensions)
		if vectorType != expectedType {
			return fmt.Errorf("embedding column is %s, but EMBEDDING_DIMENSIONS requires %s; use the original dimension or recreate the embeddings table", vectorType, expectedType)
		}
		if dimensions <= 2000 {
			if err := tx.Exec(`CREATE INDEX IF NOT EXISTS transaction_embeddings_hnsw_idx
				ON transaction_description_embeddings USING hnsw (embedding vector_cosine_ops)`).Error; err != nil {
				return fmt.Errorf("create embedding search index: %w", err)
			}
			if err := tx.Exec(`CREATE INDEX IF NOT EXISTS transaction_description_embeddings_hnsw_idx
				ON transaction_description_embeddings USING hnsw (description_embedding vector_cosine_ops)`).Error; err != nil {
				return fmt.Errorf("create description embedding search index: %w", err)
			}
		}
		return nil
	})
}
