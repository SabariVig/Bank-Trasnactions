package httpapi

import (
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"pg-bank-embeddings/internal/model"
	"pg-bank-embeddings/internal/service"
)

//go:embed web/*
var webFiles embed.FS

type Handler struct {
	service *service.Service
	logger  *slog.Logger
}

func New(service *service.Service, logger *slog.Logger) http.Handler {
	h := &Handler{service: service, logger: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", h.index)
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServer(http.FS(webFiles))))
	mux.HandleFunc("GET /healthz", h.health)
	mux.HandleFunc("POST /transactions", h.createTransaction)
	mux.HandleFunc("GET /transactions", h.listTransactions)
	mux.HandleFunc("GET /transactions/date-range", h.listTransactionsByDate)
	mux.HandleFunc("PATCH /transactions/comments", h.updateComments)
	mux.HandleFunc("POST /transactions/import", h.importTransactions)
	mux.HandleFunc("GET /transactions/import/template", h.importTemplate)
	mux.HandleFunc("POST /embeddings/backfill", h.backfill)
	mux.HandleFunc("GET /search", h.search)
	mux.HandleFunc("GET /search/fuzzy", h.fuzzySearch)
	return securityHeaders(requestLogger(logger, mux))
}

const (
	maxCSVBytes = 10 << 20
	maxCSVRows  = 50_000
)

var csvHeaders = []string{"date", "description", "amount", "transaction_type", "comments"}

func (h *Handler) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		h.internalError(w, fmt.Errorf("load index page: %w", err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

type createTransactionRequest struct {
	Date            string          `json:"date"`
	Description     string          `json:"description"`
	Amount          decimal.Decimal `json:"amount"`
	TransactionType string          `json:"transaction_type"`
	Comments        string          `json:"comments"`
}

type transactionResponse struct {
	ID              uint64          `json:"id"`
	Date            string          `json:"date"`
	Description     string          `json:"description"`
	Amount          decimal.Decimal `json:"amount"`
	TransactionType string          `json:"transaction_type"`
	Comments        string          `json:"comments"`
}

type searchResponse struct {
	transactionResponse
	Similarity float64 `json:"similarity"`
}

type updateCommentsRequest struct {
	TransactionIDs []uint64 `json:"transaction_ids"`
	Comments       string   `json:"comments"`
}

const maxCommentUpdates = 50_000

func (h *Handler) createTransaction(w http.ResponseWriter, r *http.Request) {
	var input createTransactionRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	date, err := time.Parse(time.DateOnly, input.Date)
	if err != nil {
		writeError(w, http.StatusBadRequest, "date must use YYYY-MM-DD")
		return
	}
	input.Description = strings.TrimSpace(input.Description)
	input.TransactionType = strings.TrimSpace(input.TransactionType)
	if input.Description == "" || input.TransactionType == "" {
		writeError(w, http.StatusBadRequest, "description and transaction_type are required")
		return
	}

	transaction := model.Transaction{
		Date:            date,
		Description:     input.Description,
		Amount:          input.Amount,
		TransactionType: input.TransactionType,
		Comments:        input.Comments,
	}
	if err := h.service.CreateTransaction(r.Context(), &transaction); err != nil {
		h.internalError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, transactionDTO(transaction))
}

func (h *Handler) listTransactions(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 100, 1, 1000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := queryInt(r, "offset", 0, 0, 1_000_000_000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	transactions, err := h.service.ListTransactions(r.Context(), limit, offset)
	if err != nil {
		h.internalError(w, err)
		return
	}
	result := make([]transactionResponse, len(transactions))
	for index := range transactions {
		result[index] = transactionDTO(transactions[index])
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) listTransactionsByDate(w http.ResponseWriter, r *http.Request) {
	from, to, err := requiredDateRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	transactions, err := h.service.ListTransactionsByDate(r.Context(), from, to)
	if err != nil {
		h.internalError(w, err)
		return
	}
	result := make([]transactionResponse, len(transactions))
	for index := range transactions {
		result[index] = transactionDTO(transactions[index])
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) updateComments(w http.ResponseWriter, r *http.Request) {
	var input updateCommentsRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(input.TransactionIDs) == 0 || len(input.TransactionIDs) > maxCommentUpdates {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("transaction_ids must contain between 1 and %d IDs", maxCommentUpdates))
		return
	}
	if utf8.RuneCountInString(input.Comments) > 1000 {
		writeError(w, http.StatusBadRequest, "comments exceed 1000 characters")
		return
	}

	seen := make(map[uint64]struct{}, len(input.TransactionIDs))
	for _, transactionID := range input.TransactionIDs {
		if transactionID == 0 {
			writeError(w, http.StatusBadRequest, "transaction_id must be greater than zero")
			return
		}
		if _, duplicate := seen[transactionID]; duplicate {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("transaction_id %d appears more than once", transactionID))
			return
		}
		seen[transactionID] = struct{}{}
	}

	if err := h.service.UpdateComments(r.Context(), input.TransactionIDs, strings.TrimSpace(input.Comments)); err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"updated_transactions": len(input.TransactionIDs)})
}

func (h *Handler) importTransactions(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCSVBytes)
	if err := r.ParseMultipartForm(maxCSVBytes); err != nil {
		writeError(w, http.StatusBadRequest, "CSV upload must be smaller than 10 MB")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "multipart field 'file' is required")
		return
	}
	defer file.Close()

	transactions, err := parseTransactionsCSV(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.service.ImportTransactions(r.Context(), transactions); err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int{"imported_transactions": len(transactions)})
}

func (h *Handler) importTemplate(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="bank-transactions-template.csv"`)
	_, _ = io.WriteString(w, "date,description,amount,transaction_type,comments\n01-09-2026,UPI payment to supermarket,42.75,debit,Weekly shopping\n")
}

func (h *Handler) backfill(w http.ResponseWriter, r *http.Request) {
	count, err := h.service.Backfill(r.Context())
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"embedded_transactions": count})
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	from, to, err := optionalDateRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := queryInt(r, "limit", 10, 1, 100)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	results, err := h.service.Search(r.Context(), query, from, to, limit)
	if err != nil {
		if errors.Is(err, contextCanceled(r)) {
			return
		}
		if strings.TrimSpace(query) == "" {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		h.internalError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, searchResultDTOs(results))
}

func (h *Handler) fuzzySearch(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "search query cannot be empty")
		return
	}
	from, to, err := optionalDateRange(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := queryInt(r, "limit", 20, 1, 100)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	results, err := h.service.FuzzySearch(r.Context(), query, from, to, limit)
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, searchResultDTOs(results))
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	if err := h.service.Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) internalError(w http.ResponseWriter, err error) {
	h.logger.Error("request failed", "error", err)
	writeError(w, http.StatusInternalServerError, err.Error())
}

func transactionDTO(value model.Transaction) transactionResponse {
	return transactionResponse{
		ID: value.ID, Date: value.Date.Format(time.DateOnly), Description: value.Description,
		Amount: value.Amount, TransactionType: value.TransactionType, Comments: value.Comments,
	}
}

func searchResultDTOs(results []model.SearchResult) []searchResponse {
	response := make([]searchResponse, len(results))
	for index, result := range results {
		response[index] = searchResponse{
			transactionResponse: transactionResponse{
				ID: result.ID, Date: result.Date.Format(time.DateOnly), Description: result.Description,
				Amount: result.Amount, TransactionType: result.TransactionType, Comments: result.Comments,
			},
			Similarity: result.Similarity,
		}
	}
	return response
}

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("invalid JSON body: " + err.Error())
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain exactly one JSON object")
	}
	return nil
}

func queryInt(r *http.Request, name string, fallback, minimum, maximum int) (int, error) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum || parsed > maximum {
		return 0, errors.New(name + " is outside the allowed range")
	}
	return parsed, nil
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func requestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		next.ServeHTTP(w, r)
		logger.Info("http request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(started))
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func contextCanceled(r *http.Request) error {
	return r.Context().Err()
}

func parseTransactionsCSV(source io.Reader) ([]model.Transaction, error) {
	reader := csv.NewReader(source)
	reader.TrimLeadingSpace = true
	reader.ReuseRecord = true

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("CSV file is empty")
		}
		return nil, fmt.Errorf("read CSV header: %w", err)
	}
	if len(header) > 0 {
		header[0] = strings.TrimPrefix(header[0], "\ufeff")
	}
	indices := make(map[string]int, len(header))
	for index, value := range header {
		name := normalizeCSVHeader(value)
		if slices.Contains(csvHeaders, name) {
			indices[name] = index
		}
	}
	for _, required := range csvHeaders[:4] {
		if _, ok := indices[required]; !ok {
			return nil, fmt.Errorf("CSV is missing required column %q", required)
		}
	}

	transactions := make([]model.Transaction, 0, 256)
	for rowNumber := 2; ; rowNumber++ {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: %w", rowNumber, err)
		}
		if len(transactions) >= maxCSVRows {
			return nil, fmt.Errorf("CSV exceeds the maximum of %d transaction rows", maxCSVRows)
		}

		value := func(column string) string {
			index, ok := indices[column]
			if !ok || index >= len(record) {
				return ""
			}
			return strings.TrimSpace(record[index])
		}

		date, err := parseCSVDate(value("date"))
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: date must use DD-MM-YYYY or YYYY-MM-DD", rowNumber)
		}
		description := value("description")
		transactionType := strings.ToLower(value("transaction_type"))
		if description == "" || transactionType == "" {
			return nil, fmt.Errorf("CSV row %d: description and transaction_type are required", rowNumber)
		}
		amount, err := decimal.NewFromString(value("amount"))
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: amount must be a valid number", rowNumber)
		}

		transactions = append(transactions, model.Transaction{
			Date: date, Description: description, Amount: amount,
			TransactionType: transactionType, Comments: value("comments"),
		})
	}
	if len(transactions) == 0 {
		return nil, errors.New("CSV contains a header but no transaction rows")
	}
	return transactions, nil
}

func normalizeCSVHeader(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.NewReplacer(" ", "_", "-", "_").Replace(value)
	return value
}

func parseCSVDate(value string) (time.Time, error) {
	for _, layout := range []string{"02-01-2006", time.DateOnly} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, errors.New("unsupported date format")
}

func requiredDateRange(r *http.Request) (time.Time, time.Time, error) {
	fromText := r.URL.Query().Get("from")
	toText := r.URL.Query().Get("to")
	if fromText == "" || toText == "" {
		return time.Time{}, time.Time{}, errors.New("from and to are required")
	}
	from, err := time.Parse(time.DateOnly, fromText)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("from must use YYYY-MM-DD")
	}
	to, err := time.Parse(time.DateOnly, toText)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("to must use YYYY-MM-DD")
	}
	if from.After(to) {
		return time.Time{}, time.Time{}, errors.New("from must be on or before to")
	}
	return from, to, nil
}

func optionalDateRange(r *http.Request) (*time.Time, *time.Time, error) {
	fromText := r.URL.Query().Get("from")
	toText := r.URL.Query().Get("to")
	if fromText == "" && toText == "" {
		return nil, nil, nil
	}
	from, to, err := requiredDateRange(r)
	if err != nil {
		return nil, nil, err
	}
	return &from, &to, nil
}
