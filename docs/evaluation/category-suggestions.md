# Synthetic category suggestion evaluation

The opt-in Go integration test `TestSyntheticCategoryAccuracy` generates a deterministic dataset of 2,000 fictional transactions in code. It uses ten categories and 20 fictional merchants per category, with ten transactions per merchant. The first 16 merchants in each category (1,600 transactions) form the labeled reference set; the remaining four (400 transactions) are held out with their labels hidden from the suggestion service. No held-out merchant appears in the reference set. The test generates embeddings using the configured model and calls the same PostgreSQL-backed `CategorySuggestions` method as the application.

The output reports coverage (fraction of held-out transactions receiving a suggestion), precision (fraction of suggestions that are correct), and overall accuracy (correct suggestions divided by all held-out transactions). It also prints counts for each category. The test runs both application defaults: review suggestions (five neighbors, one agreeing neighbor, no similarity cutoff) and automatic categorization (five neighbors, three agreeing neighbors, 0.85 cutoff). It evaluates suggestions without applying them.

Descriptions are deliberately synthetic, repetitive and contain category-revealing terms. The generated descriptions share templates across the reference and held-out sets, so results do not estimate accuracy on real bank statements or on unseen wording. The model's similarity score is not a calibrated probability. Use a separately labeled, representative dataset to assess real-world performance.

## Example result

On 2026-12-17, using Ollama `embeddinggemma` (768 dimensions) and PostgreSQL 17 with pgvector 0.8.6, review mode suggested all 400 held-out transactions and all 400 matched their labels. Automatic mode suggested 396, all correct, and skipped four: 99% coverage and 100% precision among suggestions (99% overall). These figures describe this easy synthetic dataset only.

## Run

Start a PostgreSQL database with the `vector` extension installed, and an OpenAI-compatible embeddings endpoint. For example, the project's Compose database and Ollama's `embeddinggemma` model can be used. The test creates transaction-scoped temporary tables and rolls them back; it does not import into application tables. Supply a dedicated test database and ensure the extension has already been enabled.

```sh
export TEST_DATABASE_URL='postgres://bank:bank@localhost:5432/bank_test?sslmode=disable'
export EVAL_EMBEDDING_URL='http://127.0.0.1:11434/v1/embeddings'
export EVAL_EMBEDDING_MODEL='embeddinggemma'
export EVAL_EMBEDDING_DIMENSIONS=768
go test ./internal/service -run '^TestSyntheticCategoryAccuracy$' -count=1 -v -timeout=45m
```

Dimensions must match the selected model. The test makes real embedding requests, so runtime depends on model and hardware; results can change with model version or numerical differences. It is skipped unless the test database, endpoint and model are configured. It reports measured performance rather than imposing an arbitrary accuracy threshold.
