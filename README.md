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

When upgrading a database from the earlier comments-based schema, startup copies every non-empty `comments` value into `category` and then removes the obsolete `comments` column. Restarting after that migration is safe and does not repeat it.

Open [http://127.0.0.1:8081](http://127.0.0.1:8081) for the built-in web interface. It can add and list transactions, generate embeddings, and run semantic searches without separate frontend tooling.

The search bar supports **Semantic** mode for meaning and **Fuzzy text** mode for merchant names, partial descriptions, and misspellings. Enable **Apply to text search** beside the date controls to restrict either search mode to that inclusive date range. You can also use **Review by date** to load all transactions in the range without text search. Results use the same review table for assigning a category to a seed transaction and its semantic matches.

### CSV import

Use **CSV template** and **Import CSV** in the web interface, or call the API directly:

```bash
curl -sS -X POST http://127.0.0.1:8081/transactions/import \
  -F 'file=@examples/transactions.csv'
```

The header is:

```csv
date,description,amount,transaction_type,category
```

Dates may use `DD-MM-YYYY` or `YYYY-MM-DD`; `category` is optional. Imports are atomic: if any row is invalid, no rows from that file are inserted. Files are limited to 10 MB or 50,000 transaction rows.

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
    "category": "Groceries"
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

The endpoint processes all transactions in configurable batches. It maintains a stable description-only vector for similarity/classification and a description-plus-category vector for user search. It embeds rows that are new, use a different model, or have changed content. Repeating the call is safe.

## 6. Semantic search

```bash
curl -sS --get http://127.0.0.1:8081/search \
  --data-urlencode 'q=food and grocery purchases' \
  --data-urlencode 'limit=10'
```

Each result includes a cosine `similarity`; larger values are more similar. Search phrases are embedded with exactly the same configured model as stored descriptions.

### Categorize transactions

In search results, select one or more transactions and enter a category. Choose **Only selected transactions** for one-off purchases; exactly those transactions are updated and re-embedded, so every non-selected stored vector and score remains unchanged. Choose **Categorize similar** to apply the category to every selected seed and the union of their currently embedded matches with cosine similarity of at least 85%. Enable **Show only uncategorized** to hide categorized rows in the currently loaded results.

The same operations are available through the API. To categorize multiple selected transactions without propagation:

```bash
curl -sS -X PATCH http://127.0.0.1:8081/transactions/categories \
  -H 'Content-Type: application/json' \
  -d '{"transaction_ids":[123,456],"category":"Special purchase"}'
```

The bulk endpoint also accepts `scope: "similar"` to propagate from multiple seeds. The threshold is optional and defaults to `0.85`:

```json
{"transaction_ids":[123,456],"category":"Groceries","scope":"similar","similarity_threshold":0.85}
```

The single-ID endpoint remains available; omitting its `scope` defaults to `similar` for backward compatibility.

Run the embedding backfill before propagation so all transactions are eligible for similarity matching. The response includes `transaction_ids`, which makes every propagated change explicit.

### Automatically categorize new transactions

After generating embeddings, choose **Review suggestions**. A popup lists uncategorized transactions, proposes a category from the 5 nearest previously categorized description vectors, and shows the resulting confidence. Each category dropdown initially selects that proposal and also lists every category currently in use, so you can choose a different category before applying it. Confidence is recalculated from the current transaction history whenever the popup opens, so a manual category update can immediately inform similar uncategorized transactions. Review the score, check the rows you want to apply, and apply them together; unchecked rows remain uncategorized. The direct batch auto-categorization endpoint keeps the safer defaults of 85% similarity and 3 agreeing neighbors for automated clients.

```bash
curl -sS -X POST http://127.0.0.1:8081/transactions/auto-categorize \
  -H 'Content-Type: application/json' \
  -d '{}'
```

Optional settings are `limit` (default 100, maximum 1000), `neighbors` (default 5, maximum 20), `minimum_agreement` (default 3), and `similarity_threshold` (default `0.85`). The response lists each applied category with its average confidence and neighbor agreement, plus the number of uncertain rows skipped.

## Endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/healthz` | Database health check |
| `POST` | `/transactions` | Add a transaction |
| `GET` | `/transactions` | List transactions |
| `GET` | `/transactions/date-range` | List all transactions in an inclusive date range |
| `GET` | `/search/fuzzy` | Trigram fuzzy search over descriptions |
| `PATCH` | `/transactions/categories` | Categorize selected IDs only or propagate from multiple seeds |
| `PATCH` | `/transactions/{id}/category` | Categorize one transaction and its semantic matches |
| `POST` | `/transactions/auto-categorize` | Categorize high-confidence blank transactions |
| `GET` | `/transactions/category-suggestions` | Preview uncategorized transactions and likely categories without changing them |
| `PATCH` | `/transactions/category-suggestions` | Apply only the reviewed category suggestions sent by the client |
| `GET` | `/transactions/categories` | List all non-empty categories currently in use |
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
