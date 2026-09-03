package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIndexPage(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)

	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if !strings.Contains(recorder.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("content type = %q, want text/html", recorder.Header().Get("Content-Type"))
	}
	if !strings.Contains(recorder.Body.String(), "Ledger Lens") {
		t.Fatal("index page does not contain application title")
	}
	if !strings.Contains(recorder.Body.String(), "category-review-modal") {
		t.Fatal("index page does not contain category review popup")
	}
}

func TestParseTransactionsCSV(t *testing.T) {
	source := "\ufeffdescription,date,transaction type,amount,category\n" +
		"UPI payment to supermarket,01-09-2026,debit,42.75,Groceries\n" +
		"Salary received,2026-09-02,credit,100000.00,\n"

	transactions, err := parseTransactionsCSV(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	if len(transactions) != 2 {
		t.Fatalf("transactions = %d, want 2", len(transactions))
	}
	if transactions[0].Description != "UPI payment to supermarket" {
		t.Fatalf("description = %q", transactions[0].Description)
	}
	if transactions[0].Date.Format(time.DateOnly) != "2026-09-01" {
		t.Fatalf("date = %s, want 2026-09-01", transactions[0].Date.Format(time.DateOnly))
	}
	if transactions[1].Amount.StringFixed(2) != "100000.00" {
		t.Fatalf("amount = %s", transactions[1].Amount)
	}
	if transactions[0].Category != "Groceries" {
		t.Fatalf("category = %q, want Groceries", transactions[0].Category)
	}
}

func TestParseTransactionsCSVReportsRowNumber(t *testing.T) {
	source := "date,description,amount,transaction_type\n2026/09/01,Test,10,debit\n"

	_, err := parseTransactionsCSV(strings.NewReader(source))
	if err == nil || !strings.Contains(err.Error(), "CSV row 2") {
		t.Fatalf("error = %v, want row-numbered validation error", err)
	}
}

func TestParseCSVDateFormats(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{input: "02-09-2026", want: "2026-09-02"},
		{input: "2026-09-02", want: "2026-09-02"},
	} {
		parsed, err := parseCSVDate(test.input)
		if err != nil {
			t.Fatalf("parseCSVDate(%q): %v", test.input, err)
		}
		if got := parsed.Format(time.DateOnly); got != test.want {
			t.Fatalf("parseCSVDate(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestImportTemplate(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/transactions/import/template", nil)

	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK || !strings.HasPrefix(recorder.Body.String(), "date,description,amount") {
		t.Fatalf("unexpected template response: status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}

func TestDateRangeRejectsReverseRange(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/transactions/date-range?from=2026-09-10&to=2026-09-01", nil)

	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "from must be on or before to") {
		t.Fatalf("unexpected response: status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}

func TestFuzzySearchRejectsEmptyQuery(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/search/fuzzy?q=", nil)

	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "cannot be empty") {
		t.Fatalf("unexpected response: status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}

func TestCategoryUpdateRejectsInvalidInput(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, test := range []struct {
		path string
		body string
		want string
	}{
		{path: "/transactions/0/category", body: `{"category":"Groceries"}`, want: "greater than zero"},
		{path: "/transactions/1/category", body: `{"category":"   "}`, want: "cannot be empty"},
		{path: "/transactions/1/category", body: `{"category":"Groceries","similarity_threshold":1.1}`, want: "between -1 and 1"},
		{path: "/transactions/1/category", body: `{"category":"Groceries","scope":"all"}`, want: "scope must be single or similar"},
		{path: "/transactions/1/category", body: `{"category":"Groceries","scope":"single","similarity_threshold":0.9}`, want: "only valid for similar scope"},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPatch, test.path, strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), test.want) {
			t.Fatalf("%s: status=%d body=%q", test.path, recorder.Code, recorder.Body.String())
		}
	}
}

func TestNormalizeCategoryScope(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{input: "", want: "similar"},
		{input: " SIMILAR ", want: "similar"},
		{input: "single", want: "single"},
	} {
		got, err := normalizeCategoryScope(test.input)
		if err != nil || got != test.want {
			t.Fatalf("normalizeCategoryScope(%q) = %q, %v; want %q", test.input, got, err, test.want)
		}
	}
}

func TestSelectedCategoryUpdateRejectsInvalidIDs(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, test := range []struct {
		body string
		want string
	}{
		{body: `{"transaction_ids":[],"category":"Special"}`, want: "between 1 and"},
		{body: `{"transaction_ids":[1,1],"category":"Special"}`, want: "appears more than once"},
		{body: `{"transaction_ids":[0],"category":"Special"}`, want: "greater than zero"},
		{body: `{"transaction_ids":[1,2],"category":"Special","scope":"all"}`, want: "scope must be single or similar"},
		{body: `{"transaction_ids":[1,2],"category":"Special","scope":"similar","similarity_threshold":1.1}`, want: "between -1 and 1"},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPatch, "/transactions/categories", strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), test.want) {
			t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
		}
	}
}

func TestAutoCategorizeRejectsInvalidSettings(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, test := range []struct {
		body string
		want string
	}{
		{body: `{"limit":1001}`, want: "limit must be between"},
		{body: `{"neighbors":21}`, want: "neighbors must be between"},
		{body: `{"neighbors":2,"minimum_agreement":3}`, want: "minimum_agreement"},
		{body: `{"similarity_threshold":1.1}`, want: "similarity_threshold"},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/transactions/auto-categorize", strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), test.want) {
			t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
		}
	}
}

func TestCategorySuggestionsRejectInvalidSettings(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, path := range []string{
		"/transactions/category-suggestions?limit=1001",
		"/transactions/category-suggestions?neighbors=2&minimum_agreement=3",
		"/transactions/category-suggestions?similarity_threshold=NaN",
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d body=%q", path, recorder.Code, recorder.Body.String())
		}
	}
}

func TestAcceptCategorySuggestionsRejectsInvalidAssignments(t *testing.T) {
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, test := range []struct {
		body string
		want string
	}{
		{body: `{"assignments":[]}`, want: "between 1 and 1000"},
		{body: `{"assignments":[{"transaction_id":0,"category":"Travel"}]}`, want: "greater than zero"},
		{body: `{"assignments":[{"transaction_id":1,"category":" "}]}`, want: "between 1 and 100"},
		{body: `{"assignments":[{"transaction_id":1,"category":"Travel"},{"transaction_id":1,"category":"Dining"}]}`, want: "appears more than once"},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPatch, "/transactions/category-suggestions", strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), test.want) {
			t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
		}
	}
}
