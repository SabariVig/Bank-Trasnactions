package httpapi

import (
	"bytes"
	"encoding/json"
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
}

func TestParseTransactionsCSV(t *testing.T) {
	source := "\ufeffdescription,date,transaction type,amount,comments\n" +
		"UPI payment to supermarket,01-09-2026,debit,42.75,Weekly shopping\n" +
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

func TestCommentUpdateRejectsMoreThanMaximumIDs(t *testing.T) {
	input := updateCommentsRequest{TransactionIDs: make([]uint64, maxCommentUpdates+1), Comments: "test"}
	for index := range input.TransactionIDs {
		input.TransactionIDs[index] = uint64(index + 1)
	}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	handler := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, "/transactions/comments", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")

	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "50000") {
		t.Fatalf("unexpected response: status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}
