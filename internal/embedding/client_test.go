package embedding

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func testHTTPClient(handler func(*http.Request) string) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(handler(request))),
			Request:    request,
		}, nil
	})}
}

func TestClientEmbedOrdersVectorsByResponseIndex(t *testing.T) {
	t.Parallel()
	httpClient := testHTTPClient(func(r *http.Request) string {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		var body request
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Model != "test-model" || len(body.Input) != 2 {
			t.Fatalf("unexpected request: %#v", body)
		}
		return `{"data":[{"index":1,"embedding":[0,1,0]},{"index":0,"embedding":[1,0,0]}]}`
	})

	client := NewClient("http://embedding.test/v1/embeddings", "test-model", 3)
	client.httpClient = httpClient
	vectors, err := client.Embed(context.Background(), []string{"first", "second"})
	if err != nil {
		t.Fatal(err)
	}
	if vectors[0][0] != 1 || vectors[1][1] != 1 {
		t.Fatalf("vectors were not restored to input order: %#v", vectors)
	}
}

func TestClientEmbedRejectsWrongDimensions(t *testing.T) {
	t.Parallel()
	client := NewClient("http://embedding.test/v1/embeddings", "test-model", 3)
	client.httpClient = testHTTPClient(func(*http.Request) string {
		return `{"data":[{"index":0,"embedding":[1,0]}]}`
	})
	_, err := client.Embed(context.Background(), []string{"test"})
	if err == nil || !strings.Contains(err.Error(), "expected 3") {
		t.Fatalf("error = %v, want dimension validation error", err)
	}
}
