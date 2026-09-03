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
	Comments        string          `gorm:"type:text;not null;default:''"`
	CreatedAt       time.Time       `gorm:"not null"`
	UpdatedAt       time.Time       `gorm:"not null"`
}

type TransactionEmbedding struct {
	TransactionID       uint64          `gorm:"primaryKey"`
	Embedding           pgvector.Vector `gorm:"type:vector"`
	Model               string          `gorm:"type:text;not null"`
	DescriptionSnapshot string          `gorm:"type:text;not null"`
	EmbeddedAt          time.Time       `gorm:"not null"`
}

func (Transaction) TableName() string { return "bank_transactions" }

func (TransactionEmbedding) TableName() string {
	return "transaction_description_embeddings"
}

type PendingEmbedding struct {
	ID          uint64
	Description string
}

type SearchResult struct {
	ID              uint64          `json:"id"`
	Date            time.Time       `json:"-"`
	Description     string          `json:"description"`
	Amount          decimal.Decimal `json:"amount"`
	TransactionType string          `json:"transaction_type"`
	Comments        string          `json:"comments"`
	Similarity      float64         `json:"similarity"`
}
