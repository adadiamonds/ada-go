// Package ada is the official Go client for the Ada Diamonds API:
// live lab grown diamond inventory, engagement ring settings, fine jewelry,
// showrooms, and the diamond buying guides.
//
// Reading the catalog needs no account and no API key (120 requests per
// minute). An API key or OAuth access token raises the limit to 600 and
// unlocks the write endpoints. Every price is in US dollars.
//
//	client := ada.New()
//	page, err := client.Diamonds(ctx, ada.Params{"shape": "Oval", "min_carat": 1, "max_price": 4000})
//
// Documentation: https://www.adadiamonds.com/developers
// OpenAPI: https://www.adadiamonds.com/openapi.json
package ada

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Version is the client version, sent in the User-Agent header.
const Version = "0.1.1"

// DefaultBaseURL is the production host.
const DefaultBaseURL = "https://www.adadiamonds.com"

// APIVersion is the REST API version this client targets.
const APIVersion = "v1"

const userAgent = "ada-diamonds-go/" + Version + " (+https://www.adadiamonds.com/developers)"

// rootPaths are site-root endpoints that do not live under /api/v1.
var rootPaths = map[string]bool{
	"/ask":          true,
	"/mcp":          true,
	"/openapi.json": true,
	"/llms.txt":     true,
}

// Params are query parameters. Nil and empty-string values are skipped, so a
// caller can pass optional filters without pruning them first. Slices are
// repeated as multiple values of the same key.
type Params map[string]any

// Client calls the Ada Diamonds REST API. The zero value is not usable; use New.
type Client struct {
	// BaseURL is the site origin (no trailing slash).
	BaseURL string
	// APIKey is an ada_live_* / ada_test_* key or an OAuth access token.
	// Empty means anonymous.
	APIKey string
	// HTTPClient performs the requests. Defaults to a client with a 30s timeout.
	HTTPClient *http.Client
	// UserAgent identifies the caller. Defaults to ada-diamonds-go/<Version>.
	UserAgent string

	lastRateLimit *RateLimit
	lastHeaders   http.Header
}

// Option configures a Client.
type Option func(*Client)

// WithAPIKey authenticates every request with a key or OAuth token.
func WithAPIKey(key string) Option { return func(c *Client) { c.APIKey = key } }

// WithBaseURL points the client at another host (a staging deployment, a proxy).
func WithBaseURL(base string) Option {
	return func(c *Client) { c.BaseURL = strings.TrimRight(base, "/") }
}

// WithHTTPClient supplies the *http.Client used for every request.
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.HTTPClient = h } }

// WithUserAgent replaces the default User-Agent. Identify your agent.
func WithUserAgent(ua string) Option { return func(c *Client) { c.UserAgent = ua } }

// New returns a Client for the production API, anonymous unless WithAPIKey is given.
func New(opts ...Option) *Client {
	c := &Client{
		BaseURL:    DefaultBaseURL,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
		UserAgent:  userAgent,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// APIError is a non-2xx response, decoded from the API's JSON error body.
type APIError struct {
	Status           int
	Code             string
	Description      string
	DocumentationURL string
	// RetryAfter is the number of seconds to wait before retrying a 429, or 0.
	RetryAfter int
	// Body is the decoded error document, when there was one.
	Body map[string]any
}

func (e *APIError) Error() string {
	if e.Description != "" {
		return fmt.Sprintf("ada: %d %s: %s", e.Status, e.Code, e.Description)
	}
	return fmt.Sprintf("ada: %d %s", e.Status, e.Code)
}

// RateLimit is the RateLimit-* header set from the most recent response.
// Counters are per 60 second window; treat them as a pacing signal.
type RateLimit struct {
	Limit     int
	Remaining int
	Reset     int
	Policy    string
}

// LastRateLimit returns the rate-limit headers from the most recent response,
// or nil before the first request.
func (c *Client) LastRateLimit() *RateLimit { return c.lastRateLimit }

// LastHeaders returns the headers of the most recent response.
func (c *Client) LastHeaders() http.Header { return c.lastHeaders }

// Pagination describes one page of a list response.
type Pagination struct {
	Total   int  `json:"total"`
	Limit   int  `json:"limit"`
	Offset  int  `json:"offset"`
	HasMore bool `json:"has_more"`
}

// Page is a list response: catalog items plus pagination. Items are left as
// maps because the catalog schema evolves faster than a client release; the
// field names match the OpenAPI document exactly.
type Page struct {
	Object     string           `json:"object"`
	Currency   string           `json:"currency"`
	Data       []map[string]any `json:"data"`
	Pagination Pagination       `json:"pagination"`
}

// Do sends one request and decodes the JSON response into out (which may be
// nil to discard the body). path may be relative to /api/v1 ("/diamonds") or
// absolute on the site ("/ask", "/api/acp/..."). extra headers are optional.
func (c *Client) Do(ctx context.Context, method, path string, params Params, body any, out any, extra http.Header) error {
	u := c.resolve(path)
	if q := encodeParams(params); q != "" {
		if strings.Contains(u, "?") {
			u += "&" + q
		} else {
			u += "?" + q
		}
	}

	var payload io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("ada: encode body: %w", err)
		}
		payload = bytes.NewReader(buf)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, payload)
	if err != nil {
		return fmt.Errorf("ada: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.UserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	for k, vs := range extra {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("ada: %s %s: %w", method, u, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("ada: read response: %w", err)
	}
	c.remember(resp.Header)

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return decodeError(resp.StatusCode, raw, resp.Header)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("ada: decode response: %w", err)
	}
	return nil
}

// Get is Do for a GET with no body.
func (c *Client) Get(ctx context.Context, path string, params Params, out any) error {
	return c.Do(ctx, http.MethodGet, path, params, nil, out, nil)
}

// Post is Do for a POST with a JSON body.
func (c *Client) Post(ctx context.Context, path string, body any, out any) error {
	return c.Do(ctx, http.MethodPost, path, nil, body, out, nil)
}

// ---------------------------------------------------------------- catalog

// Diamonds searches available loose lab grown diamonds. Filters: shape,
// min_carat, max_carat, min_price, max_price, color, clarity, cut, sort
// (price_asc | price_desc | carat_asc | carat_desc), limit, offset.
func (c *Client) Diamonds(ctx context.Context, params Params) (*Page, error) {
	var page Page
	if err := c.Get(ctx, "/diamonds", params, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// Diamond fetches one stone by id (the catalog id or grading report number).
func (c *Client) Diamond(ctx context.Context, id string) (map[string]any, error) {
	return c.getObject(ctx, "/diamonds/"+url.PathEscape(id))
}

// EngagementRings searches ring settings. Filters: shape, style, type,
// min_price, max_price, q, limit, offset. Setting prices exclude the center stone.
func (c *Client) EngagementRings(ctx context.Context, params Params) (*Page, error) {
	var page Page
	if err := c.Get(ctx, "/engagement-rings", params, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// EngagementRing fetches one setting by slug.
func (c *Client) EngagementRing(ctx context.Context, slug string) (map[string]any, error) {
	return c.getObject(ctx, "/engagement-rings/"+url.PathEscape(slug))
}

// Jewelry searches wedding bands, earrings, necklaces, bracelets, and fashion
// rings. Filters: category, type, shape, min_price, max_price, q, limit, offset.
func (c *Client) Jewelry(ctx context.Context, params Params) (*Page, error) {
	var page Page
	if err := c.Get(ctx, "/jewelry", params, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// JewelryItem fetches one jewelry product by slug.
func (c *Client) JewelryItem(ctx context.Context, slug string) (map[string]any, error) {
	return c.getObject(ctx, "/jewelry/"+url.PathEscape(slug))
}

// KnowledgeBase lists the buying guides and articles. query may be empty.
func (c *Client) KnowledgeBase(ctx context.Context, query string, params Params) (*Page, error) {
	merged := Params{}
	for k, v := range params {
		merged[k] = v
	}
	if query != "" {
		merged["q"] = query
	}
	var page Page
	if err := c.Get(ctx, "/knowledge-base", merged, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// Article fetches one article by slug, with its body as markdown.
func (c *Client) Article(ctx context.Context, slug string) (map[string]any, error) {
	return c.getObject(ctx, "/knowledge-base/"+url.PathEscape(slug))
}

// Showrooms lists showroom locations, hours, and remote consultation options.
func (c *Client) Showrooms(ctx context.Context) (map[string]any, error) {
	return c.getObject(ctx, "/showrooms")
}

// ----------------------------------------------------------------- writes

// RequestConsultation asks a jeweler to contact the customer. Requires the
// appointments:write scope (any API key). Sandbox keys return a well-formed
// response and contact nobody. Pass an idempotency key so a retried call
// cannot create two requests.
func (c *Client) RequestConsultation(ctx context.Context, payload map[string]any, idempotencyKey string) (map[string]any, error) {
	var extra http.Header
	if idempotencyKey != "" {
		extra = http.Header{"Idempotency-Key": []string{idempotencyKey}}
	}
	var out map[string]any
	if err := c.Do(ctx, http.MethodPost, "/consultations", nil, payload, &out, extra); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateKey issues a self-serve API key. env is "sandbox" or "production".
// The key is returned once, in the api_key field; only a hash is stored.
func (c *Client) CreateKey(ctx context.Context, name, env string) (map[string]any, error) {
	if env == "" {
		env = "sandbox"
	}
	var out map[string]any
	if err := c.Post(ctx, "/keys", map[string]any{"name": name, "env": env}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// BatchRequest is one entry of a Batch call.
type BatchRequest struct {
	ID     string         `json:"id"`
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Query  map[string]any `json:"query,omitempty"`
}

// Batch runs up to 20 GET requests in one round trip via POST /api/v1/batch.
// The response carries one responses entry per request, in order, each with
// its own id, status, and body.
func (c *Client) Batch(ctx context.Context, requests []BatchRequest) (map[string]any, error) {
	var out map[string]any
	if err := c.Post(ctx, "/batch", map[string]any{"requests": requests}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ------------------------------------------------------------------ nlweb

// Ask sends a natural-language question to the NLWeb /ask endpoint and
// returns the JSON answer (products and guides with citations).
func (c *Client) Ask(ctx context.Context, query string, params Params) (map[string]any, error) {
	merged := Params{}
	for k, v := range params {
		merged[k] = v
	}
	merged["query"] = query
	var out map[string]any
	if err := c.Get(ctx, "/ask", merged, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ---------------------------------------------------------------- helpers

func (c *Client) getObject(ctx context.Context, path string) (map[string]any, error) {
	var out map[string]any
	if err := c.Get(ctx, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) resolve(path string) string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	bare := path
	if i := strings.IndexByte(bare, '?'); i >= 0 {
		bare = bare[:i]
	}
	if strings.HasPrefix(path, "/api/") || rootPaths[bare] {
		return c.BaseURL + path
	}
	return c.BaseURL + "/api/" + APIVersion + path
}

func (c *Client) remember(h http.Header) {
	c.lastHeaders = h.Clone()
	atoi := func(name string) int {
		n, _ := strconv.Atoi(strings.TrimSpace(h.Get(name)))
		return n
	}
	c.lastRateLimit = &RateLimit{
		Limit:     atoi("RateLimit-Limit"),
		Remaining: atoi("RateLimit-Remaining"),
		Reset:     atoi("RateLimit-Reset"),
		Policy:    h.Get("RateLimit-Policy"),
	}
}

func decodeError(status int, raw []byte, h http.Header) *APIError {
	e := &APIError{Status: status, Code: fmt.Sprintf("http_%d", status)}
	var body map[string]any
	if len(raw) > 0 && json.Unmarshal(raw, &body) == nil && body != nil {
		e.Body = body
		if s, ok := body["error"].(string); ok && s != "" {
			e.Code = s
		}
		if s, ok := body["error_description"].(string); ok {
			e.Description = s
		}
		if s, ok := body["documentation_url"].(string); ok {
			e.DocumentationURL = s
		}
		if n, ok := body["retry_after_seconds"].(float64); ok {
			e.RetryAfter = int(n)
		}
	} else if len(raw) > 0 {
		text := string(raw)
		if len(text) > 500 {
			text = text[:500]
		}
		e.Description = text
	}
	if e.RetryAfter == 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil {
			e.RetryAfter = n
		}
	}
	return e
}

// encodeParams builds a query string with deterministic key order.
func encodeParams(params Params) string {
	if len(params) == 0 {
		return ""
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	values := url.Values{}
	for _, k := range keys {
		switch v := params[k].(type) {
		case nil:
			continue
		case string:
			if v == "" {
				continue
			}
			values.Add(k, v)
		case []string:
			for _, item := range v {
				if item != "" {
					values.Add(k, item)
				}
			}
		case []any:
			for _, item := range v {
				if s := stringify(item); s != "" {
					values.Add(k, s)
				}
			}
		default:
			if s := stringify(v); s != "" {
				values.Add(k, s)
			}
		}
	}
	return values.Encode()
}

func stringify(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32)
	case fmt.Stringer:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}
