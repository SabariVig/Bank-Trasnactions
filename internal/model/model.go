package model

import (
	"time"

	"github.com/pgvector/pgvector-go"
	"github.com/shopspring/decimal"
)

type Transaction struct {
	ID              uint64          `gorm:"primaryKey"`
	Date            time.Time       `gorm:"type:date;not null;index"`
	Description     string          `gorm:"type:text;not null"`
	Amount          decimal.Decimal `gorm:"type:numeric(18,2);not null"`
	TransactionType string          `gorm:"type:text;not null;index"`
	Category        string          `gorm:"type:text;not null;default:'';index"`
	CreatedAt       time.Time       `gorm:"not null"`
	UpdatedAt       time.Time       `gorm:"not null"`
}

type TransactionEmbedding struct {
	TransactionID                uint64          `gorm:"primaryKey"`
	Embedding                    pgvector.Vector `gorm:"type:vector"`
	DescriptionEmbedding         pgvector.Vector `gorm:"type:vector"`
	Model                        string          `gorm:"type:text;not null"`
	DescriptionSnapshot          string          `gorm:"type:text;not null"`
	DescriptionEmbeddingSnapshot string          `gorm:"type:text;not null"`
	CategorySnapshot             string          `gorm:"type:text;not null;default:''"`
	EmbeddedAt                   time.Time       `gorm:"not null"`
}

func (Transaction) TableName() string { return "bank_transactions" }

func (TransactionEmbedding) TableName() string {
	return "transaction_description_embeddings"
}

type PendingEmbedding struct {
	ID          uint64
	Description string
	Category    string
}

type SearchResult struct {
	ID              uint64          `json:"id"`
	Date            time.Time       `json:"-"`
	Description     string          `json:"description"`
	Amount          decimal.Decimal `json:"amount"`
	TransactionType string          `json:"transaction_type"`
	Category        string          `json:"category"`
	Similarity      float64         `json:"similarity"`
}

type CategoryCandidate struct {
	TransactionID uint64
	NeighborID    uint64
	Category      string
	Similarity    float64
}

type CategoryAssignment struct {
	TransactionID uint64  `json:"transaction_id"`
	Category      string  `json:"category"`
	Confidence    float64 `json:"confidence"`
	Agreement     int     `json:"agreement"`
}

// CategoryTotal is the total debit amount for one category.
type CategoryTotal struct {
	Category string          `json:"category"`
	Total    decimal.Decimal `json:"total"`
	Count    int64           `json:"count"`
}
