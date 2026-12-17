# Bank transaction semantic search

Import bank transactions, search them by meaning, merchant, or date, and organize them into categories. The Go application includes a web interface and uses PostgreSQL, pgvector, and an embedding model that can run locally.

**Import → embed → search → categorize**

- Search for related purchases by meaning, or use fuzzy search for partial names and typos.
- Categorize selected transactions, apply a category to similar transactions, or review suggestions.
- Run the database and embedding model locally. The Go application serves the browser interface.

## Preview

The interface with the fictional example transactions:

![Ledger Lens transaction dashboard](docs/images/ledger-overview.png)

Search by text and review matching transactions:

![Fuzzy transaction search results](docs/images/ledger-search.png)

Review suggested categories before applying them (this illustration uses fictional transactions and demonstration embeddings):

![Review category suggestions](docs/images/ledger-classification.png)

## Quick start

You need Go 1.26 or later, Docker with Compose, `curl`, and `jq`. The steps below use [Ollama](https://ollama.com/download) to generate embeddings locally. You can also use another OpenAI-compatible embeddings server. Downloading a model requires internet access and disk space.

### 1. Start a local embedding model

Install and start Ollama following its instructions, then download the model:

```bash
ollama pull embeddinggemma
```

Set the embedding endpoint and model for this shell. Determine the vector size from the running model before the first application startup:

```bash
export EMBEDDING_URL='http://127.0.0.1:11434/v1/embeddings'
export EMBEDDING_MODEL='embeddinggemma'
export EMBEDDING_DIMENSIONS="$(curl -fsS "$EMBEDDING_URL" \
  -H 'Content-Type: application/json' \
  -d '{"model":"embeddinggemma","input":["dimension test"]}' | jq -er '.data[0].embedding | length | select(. > 0)')"
echo "$EMBEDDING_DIMENSIONS"
```

If the request fails, check that Ollama is running and the model has downloaded; do not start the application with an empty dimension. Ollama documents its [OpenAI-compatible API](https://docs.ollama.com/api/openai-compatibility) and [embedding models](https://docs.ollama.com/capabilities/embeddings).

### 2. Start the application

From the project directory, in the same shell:

```bash
make run
```

This starts PostgreSQL 17 with pgvector, waits for it to become healthy, and starts the Go API. Open **[localhost:8081](http://127.0.0.1:8081)**. Import the fictional [example transactions](examples/transactions.csv), generate embeddings using the interface, and search for `groceries` or `coffee`.

Press Ctrl+C to stop the API. Run `make db-down` to stop PostgreSQL; its Docker volume persists. `make help` lists the other development commands.

### 3. Configure as needed

Configuration comes from environment variables; `.env.example` documents the defaults but is **not loaded automatically**. Export values in the shell before running `make run` or `go run ./cmd/api`.

| Variable | Default | Purpose |
|---|---|---|
| `DATABASE_URL` | `postgres://bank:bank@localhost:5432/bank?sslmode=disable` | PostgreSQL connection string |
| `HTTP_ADDR` | `:8081` | API and web interface listen address |
| `EMBEDDING_URL` | `http://127.0.0.1:8080/v1/embeddings` | OpenAI-compatible embeddings endpoint |
| `EMBEDDING_MODEL` | `Qwen/Qwen3-Embedding-0.6B-GGUF` | Model name sent to the embedding server |
| `EMBEDDING_DIMENSIONS` | `1024` | Vector size returned by that model (1–16000) |
| `EMBEDDING_BATCH_SIZE` | `100` | Backfill batch size (1–2048) |

The default embedding endpoint assumes a separately running server; the Ollama example above overrides it. The endpoint must accept an array of strings in `input` and return indexed vectors in `data`. The client does not send an API key. Use the same model for backfill and search. Changing vector dimensions requires a separate database or rebuilding the embeddings table; backfill after changing models. Startup creates the `vector` and `pg_trgm` extensions, tables, and indexes. Above 2,000 dimensions, HNSW indexes are skipped and exact vector search remains available. An older `comments` column is migrated into `category` and removed at startup.

## Privacy and deployment

Transaction descriptions and categories are sent to the configured embedding endpoint. Keep that endpoint local if the data must stay on your machine. The application has no authentication or TLS and defaults to listening on all interfaces; for local use, set `HTTP_ADDR=127.0.0.1:8081` or otherwise restrict access. Compose uses development credentials and publishes PostgreSQL on port 5432. Secure both services before exposing them to a network. Avoid committing real statements, credentials, database volumes, or backups.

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

## API walkthrough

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

### Generate or refresh embeddings

```bash
curl -sS -X POST http://127.0.0.1:8081/embeddings/backfill
```

The endpoint processes transactions in configurable batches. It keeps a description-only vector for similarity matching and classification, and a description-plus-category vector for search. It generates embeddings for new rows and refreshes them when the model or content changes. You can safely repeat the call.

### Semantic search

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

After generating embeddings, choose **Review suggestions**. The popup lists uncategorized transactions and proposes categories based on the 5 nearest previously categorized description vectors. It also shows a confidence score for each suggestion.

Each dropdown initially selects the proposal and lists every category in use, so you can choose a different category. Select the rows you want to update and apply them together; unchecked rows stay uncategorized. The app recalculates confidence from the current transaction history whenever the popup opens, so a manual category change can inform later suggestions. For automated clients, the batch endpoint defaults to 85% similarity and 3 agreeing neighbors.

```bash
curl -sS -X POST http://127.0.0.1:8081/transactions/auto-categorize \
  -H 'Content-Type: application/json' \
  -d '{}'
```

Optional settings are `limit` (default 100, maximum 1000), `neighbors` (default 5, maximum 20), `minimum_agreement` (default 3), and `similarity_threshold` (default `0.85`). The response lists each applied category with its average confidence and neighbor agreement, plus the number of uncertain rows skipped.

### Suggestion evaluation

We evaluated category suggestions with 2,000 synthetic transactions across 10 categories, using 1,600 labeled transactions as references and 400 transactions from held-out merchants for testing. With Ollama's `embeddinggemma` model:

| Mode | Transactions with suggestions | Correct suggestions |
|---|---:|---:|
| Review | 400 of 400 | 400 of 400 |
| Automatic | 396 of 400 | 396 of 396 |

Automatic mode skipped four transactions that did not meet its thresholds. The descriptions share templates and contain clear category terms, so these results do not estimate accuracy on real bank statements. See the [evaluation guide](docs/evaluation/category-suggestions.md) for the method and instructions to reproduce the test.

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

See the [synthetic category suggestion evaluation](docs/evaluation/category-suggestions.md) for a reproducible accuracy and coverage test using a local embedding model and an isolated database.

```bash
go test ./...
go vet ./...
```

For the optional integration test, create a separate `bank_test` database first. The test creates and removes dedicated test tables and requires the `vector` and `pg_trgm` extensions:

```bash
TEST_DATABASE_URL='postgres://bank:bank@localhost:5432/bank_test?sslmode=disable' \
  go test ./internal/service -run TestSemanticAndFuzzySearchRespectDateRange -v
```

## License

This project is licensed under the [GNU Affero General Public License v3.0](LICENSE).
