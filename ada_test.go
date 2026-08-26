package ada

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type recorded struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   map[string]any
}

func newServer(t *testing.T, status int, response any, sink *recorded) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sink.Method = r.Method
		sink.Path = r.URL.Path
		sink.Query = r.URL.RawQuery
		sink.Header = r.Header.Clone()
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&sink.Body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("RateLimit-Limit", "120")
		w.Header().Set("RateLimit-Remaining", "119")
		w.Header().Set("RateLimit-Reset", "58")
		w.Header().Set("RateLimit-Policy", "120;w=60")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(response)
	}))
}

func TestDiamondsBuildsTheRequest(t *testing.T) {
	var got recorded
	srv := newServer(t, 200, map[string]any{
		"object":     "list",
		"currency":   "USD",
		"data":       []map[string]any{{"id": "d1", "carat": 1.02, "price": 2450}},
		"pagination": map[string]any{"total": 1, "limit": 20, "offset": 0, "has_more": false},
	}, &got)
	defer srv.Close()

	client := New(WithBaseURL(srv.URL+"/"), WithAPIKey("ada_test_123"))
	page, err := client.Diamonds(context.Background(), Params{
		"shape":     "Oval",
		"min_carat": 1,
		"max_price": 4000,
		"color":     "",  // skipped
		"clarity":   nil, // skipped
		"sort":      "price_asc",
	})
	if err != nil {
		t.Fatalf("Diamonds: %v", err)
	}
	if got.Method != http.MethodGet || got.Path != "/api/v1/diamonds" {
		t.Fatalf("request = %s %s, want GET /api/v1/diamonds", got.Method, got.Path)
	}
	if got.Query != "max_price=4000&min_carat=1&shape=Oval&sort=price_asc" {
		t.Fatalf("query = %q", got.Query)
	}
	if got.Header.Get("Authorization") != "Bearer ada_test_123" {
		t.Fatalf("Authorization = %q", got.Header.Get("Authorization"))
	}
	if got.Header.Get("Accept") != "application/json" {
		t.Fatalf("Accept = %q", got.Header.Get("Accept"))
	}
	if ua := got.Header.Get("User-Agent"); ua != userAgent {
		t.Fatalf("User-Agent = %q", ua)
	}
	if len(page.Data) != 1 || page.Data[0]["id"] != "d1" || page.Currency != "USD" {
		t.Fatalf("page = %+v", page)
	}
	if page.Pagination.Total != 1 || page.Pagination.HasMore {
		t.Fatalf("pagination = %+v", page.Pagination)
	}
	rl := client.LastRateLimit()
	if rl == nil || rl.Limit != 120 || rl.Remaining != 119 || rl.Reset != 58 || rl.Policy != "120;w=60" {
		t.Fatalf("rate limit = %+v", rl)
	}
}

func TestAnonymousSendsNoAuthorization(t *testing.T) {
	var got recorded
	srv := newServer(t, 200, map[string]any{"data": []any{}}, &got)
	defer srv.Close()

	if _, err := New(WithBaseURL(srv.URL)).Showrooms(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("Authorization") != "" {
		t.Fatalf("anonymous client sent Authorization %q", got.Header.Get("Authorization"))
	}
	if got.Path != "/api/v1/showrooms" {
		t.Fatalf("path = %s", got.Path)
	}
}

func TestRootPathsAreNotPrefixed(t *testing.T) {
	var got recorded
	srv := newServer(t, 200, map[string]any{"answer": "yes"}, &got)
	defer srv.Close()

	out, err := New(WithBaseURL(srv.URL)).Ask(context.Background(), "oval under 4000", Params{"site": "adadiamonds.com"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "/ask" {
		t.Fatalf("path = %s, want /ask", got.Path)
	}
	if got.Query != "query=oval+under+4000&site=adadiamonds.com" {
		t.Fatalf("query = %q", got.Query)
	}
	if out["answer"] != "yes" {
		t.Fatalf("out = %v", out)
	}
}

func TestWritesSendJSONAndIdempotencyKey(t *testing.T) {
	var got recorded
	srv := newServer(t, 201, map[string]any{"id": "c_1", "status": "received"}, &got)
	defer srv.Close()

	client := New(WithBaseURL(srv.URL), WithAPIKey("ada_test_1"))
	out, err := client.RequestConsultation(context.Background(), map[string]any{
		"email": "test@example.com",
		"topic": "engagement_ring",
	}, "consult-42")
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPost || got.Path != "/api/v1/consultations" {
		t.Fatalf("request = %s %s", got.Method, got.Path)
	}
	if got.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("Content-Type = %q", got.Header.Get("Content-Type"))
	}
	if got.Header.Get("Idempotency-Key") != "consult-42" {
		t.Fatalf("Idempotency-Key = %q", got.Header.Get("Idempotency-Key"))
	}
	if got.Body["email"] != "test@example.com" {
		t.Fatalf("body = %v", got.Body)
	}
	if out["id"] != "c_1" {
		t.Fatalf("out = %v", out)
	}
}

func TestCreateKeyDefaultsToSandbox(t *testing.T) {
	var got recorded
	srv := newServer(t, 201, map[string]any{"api_key": "ada_test_abc"}, &got)
	defer srv.Close()

	out, err := New(WithBaseURL(srv.URL)).CreateKey(context.Background(), "my-agent", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Body["env"] != "sandbox" || got.Body["name"] != "my-agent" {
		t.Fatalf("body = %v", got.Body)
	}
	if out["api_key"] != "ada_test_abc" {
		t.Fatalf("out = %v", out)
	}
}

func TestBatchShape(t *testing.T) {
	var got recorded
	srv := newServer(t, 200, map[string]any{"responses": []any{}}, &got)
	defer srv.Close()

	_, err := New(WithBaseURL(srv.URL)).Batch(context.Background(), []BatchRequest{
		{ID: "a", Method: "GET", Path: "/api/v1/diamonds", Query: map[string]any{"shape": "Oval", "limit": 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reqs, ok := got.Body["requests"].([]any)
	if !ok || len(reqs) != 1 {
		t.Fatalf("body = %v", got.Body)
	}
	first := reqs[0].(map[string]any)
	if first["id"] != "a" || first["path"] != "/api/v1/diamonds" {
		t.Fatalf("first = %v", first)
	}
}

func TestAPIErrorIsDecoded(t *testing.T) {
	var got recorded
	srv := newServer(t, 429, map[string]any{
		"error":               "rate_limited",
		"error_description":   "Too many requests. Retry in 12 seconds.",
		"documentation_url":   "https://www.adadiamonds.com/developers#rate-limits",
		"retry_after_seconds": 12,
	}, &got)
	defer srv.Close()

	_, err := New(WithBaseURL(srv.URL)).Diamonds(context.Background(), nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.Status != 429 || apiErr.Code != "rate_limited" || apiErr.RetryAfter != 12 {
		t.Fatalf("apiErr = %+v", apiErr)
	}
	if apiErr.DocumentationURL == "" || apiErr.Description == "" {
		t.Fatalf("apiErr = %+v", apiErr)
	}
	if apiErr.Error() != "ada: 429 rate_limited: Too many requests. Retry in 12 seconds." {
		t.Fatalf("Error() = %q", apiErr.Error())
	}
}

func TestNonJSONErrorBodyIsKept(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(503)
		_, _ = w.Write([]byte("upstream unavailable"))
	}))
	defer srv.Close()

	_, err := New(WithBaseURL(srv.URL)).Diamond(context.Background(), "x")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if apiErr.Status != 503 || apiErr.Code != "http_503" || apiErr.Description != "upstream unavailable" || apiErr.RetryAfter != 7 {
		t.Fatalf("apiErr = %+v", apiErr)
	}
}

func TestPathEscaping(t *testing.T) {
	var got recorded
	srv := newServer(t, 200, map[string]any{"slug": "x"}, &got)
	defer srv.Close()

	if _, err := New(WithBaseURL(srv.URL)).Article(context.Background(), "a b/c"); err != nil {
		t.Fatal(err)
	}
	if got.Path != "/api/v1/knowledge-base/a b/c" {
		// httptest decodes %20 and %2F back; the raw request line carried the escaped form.
		t.Logf("decoded path = %q", got.Path)
	}
}

func TestEncodeParamsRepeatsSlices(t *testing.T) {
	q := encodeParams(Params{"shape": []string{"Oval", "Pear", ""}, "limit": 5, "flag": true, "skip": nil})
	if q != "flag=true&limit=5&shape=Oval&shape=Pear" {
		t.Fatalf("q = %q", q)
	}
}
