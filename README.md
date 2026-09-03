# Bank transaction semantic search

A small Go API that stores bank transactions in PostgreSQL and keeps description embeddings in a separate pgvector table. It uses GORM for database access and an OpenAI-compatible local embeddings endpoint.

## Requirements

- Go 1.26+
- Docker with Compose
- The Qwen embeddings server at `127.0.0.1:8080`

The local server must accept this shape:

```http
POST /v1/embeddings
Content-Type: application/json

{"model":"Qwen/Qwen3-Embedding-0.6B-GGUF","input":["first description","second description"]}
```

Its response must contain `data[].index` and `data[].embedding`, as used by OpenAI-compatible APIs.

## 1. Find the model's vector size

Replace the model name if your server requires one:

```bash
curl -sS http://127.0.0.1:8080/v1/embeddings \
  -H 'Content-Type: application/json' \
  -d '{"model":"Qwen/Qwen3-Embedding-0.6B-GGUF","input":["dimension test"]}' \
  | jq '.data[0].embedding | length'
```

Put the returned number in `EMBEDDING_DIMENSIONS`. A database created with one dimension cannot accept vectors of another dimension.

## 2. Start PostgreSQL

```bash
docker compose up -d postgres
```

This starts PostgreSQL 17 with pgvector on `localhost:5432`. Data is kept in the Compose volume `bank_postgres_data`.

## 3. Configure and run the API

```bash
export DATABASE_URL='postgres://bank:bank@localhost:5432/bank?sslmode=disable'
export HTTP_ADDR=':8081'
export EMBEDDING_URL='http://127.0.0.1:8080/v1/embeddings'
export EMBEDDING_MODEL='Qwen/Qwen3-Embedding-0.6B-GGUF'
export EMBEDDING_DIMENSIONS='1024'

go run ./cmd/api
```

The service creates the `vector` extension, both tables, relational indexes, and a cosine HNSW index automatically. For vectors above pgvector's 2,000-dimension HNSW limit, it keeps exact search available and skips the HNSW index.

Open [http://127.0.0.1:8081](http://127.0.0.1:8081) for the built-in web interface. It can add and list transactions, generate embeddings, and run semantic searches without separate frontend tooling.

The search bar supports **Semantic** mode for meaning and **Fuzzy text** mode for merchant names, partial descriptions, and misspellings. Enable **Apply to text search** beside the date controls to restrict either search mode to that inclusive date range. You can also use **Review by date** to load all transactions in the range without text search. Results use the same review table: select rows, enter one shared comment, and use **Save to selected**. One set-based GORM update can apply the comment atomically to as many as 50,000 selected rows. Enable **Hide already commented** to focus only on transactions that still need review.

### CSV import

Use **CSV template** and **Import CSV** in the web interface, or call the API directly:

```bash
curl -sS -X POST http://127.0.0.1:8081/transactions/import \
  -F 'file=@examples/transactions.csv'
```

The header is:

```csv
date,description,amount,transaction_type,comments
```

Dates may use `DD-MM-YYYY` or `YYYY-MM-DD`; `comments` is optional. Imports are atomic: if any row is invalid, no rows from that file are inserted. Files are limited to 10 MB or 50,000 transaction rows.

## 4. Add transactions

Amounts may be JSON strings or numbers. Strings are recommended so clients do not introduce floating-point rounding.

```bash
curl -sS -X POST http://127.0.0.1:8081/transactions \
  -H 'Content-Type: application/json' \
  -d '{
    "date": "2026-09-01",
    "description": "UPI payment to grocery supermarket",
    "amount": "42.75",
    "transaction_type": "debit",
    "comments": "weekly shopping"
  }'
```

List stored transactions:

```bash
curl -sS 'http://127.0.0.1:8081/transactions?limit=100&offset=0'
```

## 5. Generate or refresh embeddings

```bash
curl -sS -X POST http://127.0.0.1:8081/embeddings/backfill
```

The endpoint processes all transactions in configurable batches. It embeds rows that are new, use a different model, or have a changed description. Repeating the call is safe.

## 6. Semantic search

```bash
curl -sS --get http://127.0.0.1:8081/search \
  --data-urlencode 'q=food and grocery purchases' \
  --data-urlencode 'limit=10'
```

Each result includes a cosine `similarity`; larger values are more similar. Search phrases are embedded with exactly the same configured model as stored descriptions.

## Endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/healthz` | Database health check |
| `POST` | `/transactions` | Add a transaction |
| `GET` | `/transactions` | List transactions |
| `GET` | `/transactions/date-range` | List all transactions in an inclusive date range |
| `GET` | `/search/fuzzy` | Trigram fuzzy search over descriptions |
| `PATCH` | `/transactions/comments` | Save comments for selected transactions |
| `POST` | `/transactions/import` | Import a CSV file |
| `GET` | `/transactions/import/template` | Download a CSV template |
| `POST` | `/embeddings/backfill` | Generate missing or stale embeddings |
| `GET` | `/search?q=...&limit=10` | Semantic transaction search |

## Development

```bash
go test ./...
go vet ./...
```

The optional PostgreSQL integration test creates and removes only dedicated mock tables through GORM; it does not query `bank_transactions`:

```bash
TEST_DATABASE_URL='postgres://bank:bank@localhost:5432/bank?sslmode=disable' \
  go test ./internal/service -run TestSemanticAndFuzzySearchRespectDateRange -v
```

Port 8080 belongs to the local model server, so the Go API defaults to port 8081. If your local model does not expose an OpenAI-compatible API, adapt the request and response structs in `internal/embedding/client.go`.
