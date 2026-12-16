package httpapi

import (
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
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
	mux.HandleFunc("GET /transactions/categories", h.listCategories)
	mux.HandleFunc("GET /transactions/category-totals", h.categoryTotals)
	mux.HandleFunc("GET /transactions/date-range", h.listTransactionsByDate)
	mux.HandleFunc("PATCH /transactions/categories", h.updateSelectedCategories)
	mux.HandleFunc("PATCH /transactions/{id}/category", h.updateCategory)
	mux.HandleFunc("POST /transactions/import", h.importTransactions)
	mux.HandleFunc("GET /transactions/import/template", h.importTemplate)
	mux.HandleFunc("POST /embeddings/backfill", h.backfill)
	mux.HandleFunc("POST /transactions/auto-categorize", h.autoCategorize)
	mux.HandleFunc("GET /transactions/category-suggestions", h.categorySuggestions)
	mux.HandleFunc("PATCH /transactions/category-suggestions", h.acceptCategorySuggestions)
	mux.HandleFunc("GET /search", h.search)
	mux.HandleFunc("GET /search/fuzzy", h.fuzzySearch)
	return securityHeaders(requestLogger(logger, mux))
}

const (
	maxCSVBytes        = 10 << 20
	maxCSVRows         = 50_000
	maxCategoryUpdates = 50_000
)

var csvHeaders = []string{"date", "description", "amount", "transaction_type", "category"}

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
	Category        string          `json:"category"`
}

type transactionResponse struct {
	ID              uint64          `json:"id"`
	Date            string          `json:"date"`
	Description     string          `json:"description"`
	Amount          decimal.Decimal `json:"amount"`
	TransactionType string          `json:"transaction_type"`
	Category        string          `json:"category"`
}

type searchResponse struct {
	transactionResponse
	Similarity float64 `json:"similarity"`
}

type updateCategoryRequest struct {
	Category            string   `json:"category"`
	Scope               string   `json:"scope,omitempty"`
	SimilarityThreshold *float64 `json:"similarity_threshold,omitempty"`
}

type updateSelectedCategoriesRequest struct {
	TransactionIDs      []uint64 `json:"transaction_ids"`
	Category            string   `json:"category"`
	Scope               string   `json:"scope,omitempty"`
	SimilarityThreshold *float64 `json:"similarity_threshold,omitempty"`
}

type autoCategorizeRequest struct {
	Limit               int      `json:"limit,omitempty"`
	Neighbors           int      `json:"neighbors,omitempty"`
	MinimumAgreement    int      `json:"minimum_agreement,omitempty"`
	SimilarityThreshold *float64 `json:"similarity_threshold,omitempty"`
}

type acceptCategorySuggestionsRequest struct {
	Assignments []model.CategoryAssignment `json:"assignments"`
}

type categorySuggestionResponse struct {
	transactionResponse
	SuggestedCategory string  `json:"suggested_category"`
	Confidence        float64 `json:"confidence"`
	Agreement         int     `json:"agreement"`
}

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
		Category:        strings.TrimSpace(input.Category),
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

func (h *Handler) categoryTotals(w http.ResponseWriter, r *http.Request) {
	totals, err := h.service.CategoryTotals(r.Context())
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, totals)
}

func (h *Handler) listCategories(w http.ResponseWriter, r *http.Request) {
	categories, err := h.service.ListCategories(r.Context())
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, categories)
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

func (h *Handler) updateCategory(w http.ResponseWriter, r *http.Request) {
	transactionID, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || transactionID == 0 {
		writeError(w, http.StatusBadRequest, "transaction id must be greater than zero")
		return
	}
	var input updateCategoryRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	input.Category = strings.TrimSpace(input.Category)
	if input.Category == "" {
		writeError(w, http.StatusBadRequest, "category cannot be empty")
		return
	}
	if utf8.RuneCountInString(input.Category) > 100 {
		writeError(w, http.StatusBadRequest, "category exceeds 100 characters")
		return
	}
	input.Scope, err = normalizeCategoryScope(input.Scope)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if input.Scope == "single" && input.SimilarityThreshold != nil {
		writeError(w, http.StatusBadRequest, "similarity_threshold is only valid for similar scope")
		return
	}
	threshold := 0.85
	if input.SimilarityThreshold != nil {
		threshold = *input.SimilarityThreshold
	}
	if threshold < -1 || threshold > 1 {
		writeError(w, http.StatusBadRequest, "similarity_threshold must be between -1 and 1")
		return
	}

	var ids []uint64
	if input.Scope == "single" {
		ids, err = h.service.UpdateSingleCategory(r.Context(), transactionID, input.Category)
	} else {
		ids, err = h.service.UpdateCategory(r.Context(), transactionID, input.Category, threshold)
	}
	if errors.Is(err, service.ErrTransactionNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"category": input.Category, "scope": input.Scope,
		"updated_transactions": len(ids), "transaction_ids": ids,
	})
}

func (h *Handler) updateSelectedCategories(w http.ResponseWriter, r *http.Request) {
	var input updateSelectedCategoriesRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(input.TransactionIDs) == 0 || len(input.TransactionIDs) > maxCategoryUpdates {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("transaction_ids must contain between 1 and %d IDs", maxCategoryUpdates))
		return
	}
	input.Category = strings.TrimSpace(input.Category)
	if input.Category == "" {
		writeError(w, http.StatusBadRequest, "category cannot be empty")
		return
	}
	if utf8.RuneCountInString(input.Category) > 100 {
		writeError(w, http.StatusBadRequest, "category exceeds 100 characters")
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
	if strings.TrimSpace(input.Scope) == "" {
		input.Scope = "single"
	}
	var err error
	input.Scope, err = normalizeCategoryScope(input.Scope)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if input.Scope == "single" && input.SimilarityThreshold != nil {
		writeError(w, http.StatusBadRequest, "similarity_threshold is only valid for similar scope")
		return
	}
	threshold := 0.85
	if input.SimilarityThreshold != nil {
		threshold = *input.SimilarityThreshold
	}
	if threshold < -1 || threshold > 1 {
		writeError(w, http.StatusBadRequest, "similarity_threshold must be between -1 and 1")
		return
	}

	var ids []uint64
	if input.Scope == "similar" {
		ids, err = h.service.UpdateSimilarCategories(r.Context(), input.TransactionIDs, input.Category, threshold)
	} else {
		ids, err = h.service.UpdateCategories(r.Context(), input.TransactionIDs, input.Category)
	}
	if errors.Is(err, service.ErrTransactionNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"category": input.Category, "scope": input.Scope,
		"updated_transactions": len(ids), "transaction_ids": ids,
	})
}

func normalizeCategoryScope(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "similar", nil
	}
	if value != "single" && value != "similar" {
		return "", errors.New("scope must be single or similar")
	}
	return value, nil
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
	_, _ = io.WriteString(w, "date,description,amount,transaction_type,category\n01-09-2026,UPI payment to supermarket,42.75,debit,Groceries\n")
}

func (h *Handler) backfill(w http.ResponseWriter, r *http.Request) {
	count, err := h.service.Backfill(r.Context())
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"embedded_transactions": count})
}

func (h *Handler) autoCategorize(w http.ResponseWriter, r *http.Request) {
	var input autoCategorizeRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if input.Limit == 0 {
		input.Limit = 100
	}
	if input.Neighbors == 0 {
		input.Neighbors = 5
	}
	if input.MinimumAgreement == 0 {
		input.MinimumAgreement = 3
	}
	threshold := 0.85
	if input.SimilarityThreshold != nil {
		threshold = *input.SimilarityThreshold
	}
	if input.Limit < 1 || input.Limit > 1000 {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 1000")
		return
	}
	if input.Neighbors < 1 || input.Neighbors > 20 {
		writeError(w, http.StatusBadRequest, "neighbors must be between 1 and 20")
		return
	}
	if input.MinimumAgreement < 1 || input.MinimumAgreement > input.Neighbors {
		writeError(w, http.StatusBadRequest, "minimum_agreement must be between 1 and neighbors")
		return
	}
	if threshold < -1 || threshold > 1 {
		writeError(w, http.StatusBadRequest, "similarity_threshold must be between -1 and 1")
		return
	}

	assignments, skipped, err := h.service.AutoCategorize(
		r.Context(), input.Limit, input.Neighbors, input.MinimumAgreement, threshold,
	)
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"categorized_transactions": len(assignments),
		"skipped_transactions":     skipped,
		"assignments":              assignments,
	})
}

func (h *Handler) categorySuggestions(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 100, 1, 1000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	neighbors, err := queryInt(r, "neighbors", 5, 1, 20)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	minimumAgreement, err := queryInt(r, "minimum_agreement", 1, 1, neighbors)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	threshold, err := queryFloat(r, "similarity_threshold", -1, -1, 1)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	transactions, assignments, err := h.service.CategorySuggestions(r.Context(), limit, neighbors, minimumAgreement, threshold)
	if err != nil {
		h.internalError(w, err)
		return
	}
	byID := make(map[uint64]model.CategoryAssignment, len(assignments))
	for _, assignment := range assignments {
		byID[assignment.TransactionID] = assignment
	}
	result := make([]categorySuggestionResponse, len(transactions))
	for index, transaction := range transactions {
		assignment := byID[transaction.ID]
		result[index] = categorySuggestionResponse{
			transactionResponse: transactionDTO(transaction), SuggestedCategory: assignment.Category,
			Confidence: assignment.Confidence, Agreement: assignment.Agreement,
		}
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) acceptCategorySuggestions(w http.ResponseWriter, r *http.Request) {
	var input acceptCategorySuggestionsRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(input.Assignments) == 0 || len(input.Assignments) > 1000 {
		writeError(w, http.StatusBadRequest, "assignments must contain between 1 and 1000 suggestions")
		return
	}
	seen := make(map[uint64]struct{}, len(input.Assignments))
	for index := range input.Assignments {
		assignment := &input.Assignments[index]
		assignment.Category = strings.TrimSpace(assignment.Category)
		if assignment.TransactionID == 0 {
			writeError(w, http.StatusBadRequest, "transaction_id must be greater than zero")
			return
		}
		if _, duplicate := seen[assignment.TransactionID]; duplicate {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("transaction_id %d appears more than once", assignment.TransactionID))
			return
		}
		seen[assignment.TransactionID] = struct{}{}
		if assignment.Category == "" || utf8.RuneCountInString(assignment.Category) > 100 {
			writeError(w, http.StatusBadRequest, "each category must contain between 1 and 100 characters")
			return
		}
	}

	applied, err := h.service.ApplyCategoryAssignments(r.Context(), input.Assignments)
	if err != nil {
		h.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"categorized_transactions": len(applied), "assignments": applied,
	})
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
		Amount: value.Amount, TransactionType: value.TransactionType, Category: value.Category,
	}
}

func searchResultDTOs(results []model.SearchResult) []searchResponse {
	response := make([]searchResponse, len(results))
	for index, result := range results {
		response[index] = searchResponse{
			transactionResponse: transactionResponse{
				ID: result.ID, Date: result.Date.Format(time.DateOnly), Description: result.Description,
				Amount: result.Amount, TransactionType: result.TransactionType, Category: result.Category,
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

func queryFloat(r *http.Request, name string, fallback, minimum, maximum float64) (float64, error) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(parsed) || parsed < minimum || parsed > maximum {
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
			TransactionType: transactionType, Category: value("category"),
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
