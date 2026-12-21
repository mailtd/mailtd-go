package mailtd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the default Mail.td API v2 base URL.
	DefaultBaseURL = "https://api.mail.td/api/v2"
	// DefaultUserAgent is the default User-Agent header sent by the Go SDK.
	DefaultUserAgent = "mailtd-go/3.1.1"
	// DefaultTimeout is the default per-request timeout applied to API requests.
	DefaultTimeout = 30 * time.Second
)

func normalizeAPIV2BaseURL(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return DefaultBaseURL
	}
	for strings.HasSuffix(trimmed, "/api/v2/api/v2") {
		trimmed = strings.TrimSuffix(trimmed, "/api/v2")
	}
	if strings.HasSuffix(trimmed, "/api/v2") {
		return trimmed
	}
	if strings.HasSuffix(trimmed, "/api") {
		return trimmed + "/v2"
	}
	return trimmed + "/api/v2"
}

// SleepFunc sleeps for duration d or returns early if ctx is canceled.
type SleepFunc func(ctx context.Context, d time.Duration) error

// Option configures a Client created via New.
type Option func(*Client)

// Client is the Mail.td API v2 client supporting unified td_ (and legacy tm_pro_) Bearer tokens.
type Client struct {
	token          string
	baseURL        string
	httpClient     *http.Client
	defaultTimeout time.Duration
	maxRetries     int
	backoffBase    time.Duration
	maxBackoff     time.Duration
	tenantID       *int64
	userAgent      string
	sleepFn        SleepFunc
	nowFn          func() time.Time

	// CatchAll exposes Email Testing and Private Inboxes API v2 endpoints.
	CatchAll *CatchAllService
	// Tokens exposes unified API token management (/api/v2/tokens*).
	Tokens *TokensService
	// Webhooks exposes unified outbound webhook management (/api/v2/webhooks*).
	Webhooks *WebhooksService
}

// New constructs a new Mail.td API v2 Client.
func New(token string, opts ...Option) *Client {
	c := &Client{
		token:          token,
		baseURL:        DefaultBaseURL,
		httpClient:     &http.Client{},
		defaultTimeout: DefaultTimeout,
		maxRetries:     3,
		backoffBase:    500 * time.Millisecond,
		maxBackoff:     30 * time.Second,
		userAgent:      DefaultUserAgent,
		sleepFn:        defaultSleep,
		nowFn:          time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	c.CatchAll = &CatchAllService{client: c}
	c.Tokens = &TokensService{client: c}
	c.Webhooks = &WebhooksService{client: c}
	return c
}

// BaseURL returns the configured API base URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// WithBaseURL overrides the API base URL.
func WithBaseURL(baseURL string) Option {
	return func(c *Client) {
		c.baseURL = normalizeAPIV2BaseURL(baseURL)
	}
}

// WithExactBaseURL selects a gateway that already routes to API v2.
// Unlike WithBaseURL it does not append /api/v2.
func WithExactBaseURL(baseURL string) Option {
	return func(c *Client) {
		c.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

// WithHTTPClient provides a custom *http.Client.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithTimeout sets the default per-request timeout applied when a request does not require a longer long-poll wait.
// Passing d <= 0 disables the automatic per-request timeout (relying solely on caller contexts).
func WithTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d <= 0 {
			c.defaultTimeout = 0
			return
		}
		c.defaultTimeout = d
	}
}

// WithMaxRetries bounds retries for read-only requests on HTTP 429 / 503.
func WithMaxRetries(n int) Option {
	return func(c *Client) {
		if n < 0 {
			n = 0
		}
		c.maxRetries = n
	}
}

// WithBackoff configures exponential fallback backoff when Retry-After / RateLimit-Reset are absent.
func WithBackoff(base, max time.Duration) Option {
	return func(c *Client) {
		if base > 0 {
			c.backoffBase = base
		}
		if max > 0 {
			c.maxBackoff = max
		}
	}
}

// WithTenantID attaches an X-Tenant-Id header to every request.
func WithTenantID(tenantID int64) Option {
	return func(c *Client) {
		id := tenantID
		c.tenantID = &id
	}
}

// WithUserAgent sets a custom User-Agent header.
func WithUserAgent(ua string) Option {
	return func(c *Client) {
		if ua != "" {
			c.userAgent = ua
		}
	}
}

// WithSleepFunc overrides the sleep function used between retries (useful for tests).
func WithSleepFunc(fn SleepFunc) Option {
	return func(c *Client) {
		if fn != nil {
			c.sleepFn = fn
		}
	}
}

func defaultSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ParseRetryAfter parses an HTTP Retry-After header (seconds or HTTP-date).
func ParseRetryAfter(val string, now time.Time) (time.Duration, bool) {
	raw := strings.TrimSpace(val)
	if raw == "" {
		return 0, false
	}
	if secs, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) {
		if secs <= 0 {
			return 0, true
		}
		return time.Duration(secs * float64(time.Second)), true
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := t.Sub(now)
		if d < 0 {
			return 0, true
		}
		return d, true
	}
	return 0, false
}

// ParseRateLimitReset parses an IETF RateLimit-Reset header (seconds until reset or Unix epoch).
func ParseRateLimitReset(val string, now time.Time) (time.Duration, bool) {
	raw := strings.TrimSpace(val)
	if raw == "" {
		return 0, false
	}
	num, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
		return 0, false
	}
	if num > 1_000_000_000 {
		d := time.Duration((num - float64(now.Unix())) * float64(time.Second))
		if d < 0 {
			return 0, true
		}
		return d, true
	}
	if num <= 0 {
		return 0, true
	}
	return time.Duration(num * float64(time.Second)), true
}

func (c *Client) computeRetryDelay(headers http.Header, attempt int) (time.Duration, time.Duration) {
	now := c.nowFn()
	if d, ok := ParseRetryAfter(headers.Get("Retry-After"), now); ok {
		return d, d
	}
	if d, ok := ParseRateLimitReset(headers.Get("RateLimit-Reset"), now); ok {
		return d, d
	}
	mult := math.Pow(2, float64(attempt))
	d := time.Duration(float64(c.backoffBase) * mult)
	if d > c.maxBackoff {
		d = c.maxBackoff
	}
	return d, 0
}

func (c *Client) buildURL(path string, query url.Values) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	full := c.baseURL + path
	if len(query) > 0 {
		full += "?" + query.Encode()
	}
	return full
}

func (c *Client) doRaw(
	ctx context.Context,
	method string,
	path string,
	query url.Values,
	body []byte,
	contentType string,
	accept string,
) ([]byte, http.Header, error) {
	return c.doRawWithTimeout(ctx, 0, method, path, query, body, contentType, accept)
}

func (c *Client) doRawWithTimeout(
	ctx context.Context,
	reqTimeout time.Duration,
	method string,
	path string,
	query url.Values,
	body []byte,
	contentType string,
	accept string,
) ([]byte, http.Header, error) {
	fullURL := c.buildURL(path, query)
	// A GET with ?delete also changes mailbox state. Never replay it or a write.
	retryable := (method == http.MethodGet || method == http.MethodHead) && !query.Has("delete")
	effectiveTimeout := reqTimeout
	if effectiveTimeout <= 0 {
		effectiveTimeout = c.defaultTimeout
	}

	for attempt := 0; ; attempt++ {
		statusCode, respBody, respHeader, err := c.doSingleAttempt(
			ctx, effectiveTimeout, method, fullURL, body, contentType, accept,
		)
		if err != nil {
			return nil, nil, err
		}

		if statusCode >= 200 && statusCode < 300 {
			return respBody, respHeader, nil
		}

		delay, hint := c.computeRetryDelay(respHeader, attempt)
		if retryable && (statusCode == http.StatusTooManyRequests || statusCode == http.StatusServiceUnavailable) &&
			attempt < c.maxRetries {
			if err := c.sleepFn(ctx, delay); err != nil {
				return nil, nil, err
			}
			continue
		}

		return nil, nil, parseErrorResponse(statusCode, respBody, respHeader, hint)
	}
}

func (c *Client) setHeaders(req *http.Request, accept string) {
	req.Header.Set("User-Agent", c.userAgent)
	if accept != "" {
		req.Header.Set("Accept", accept)
	} else {
		req.Header.Set("Accept", "*/*")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.tenantID != nil {
		req.Header.Set("X-Tenant-Id", strconv.FormatInt(*c.tenantID, 10))
	}
}

func (c *Client) doSingleAttempt(
	ctx context.Context,
	timeout time.Duration,
	method string,
	fullURL string,
	body []byte,
	contentType string,
	accept string,
) (int, []byte, http.Header, error) {
	attemptCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(attemptCtx, method, fullURL, bodyReader)
	if err != nil {
		return 0, nil, nil, err
	}
	c.setHeaders(req, accept)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	respBody, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return 0, nil, nil, readErr
	}
	return resp.StatusCode, respBody, resp.Header, nil
}

func (c *Client) doJSON(
	ctx context.Context,
	method string,
	path string,
	query url.Values,
	reqPayload any,
	out any,
) error {
	return c.doJSONWithTimeout(ctx, 0, method, path, query, reqPayload, out)
}

func (c *Client) doJSONWithTimeout(
	ctx context.Context,
	reqTimeout time.Duration,
	method string,
	path string,
	query url.Values,
	reqPayload any,
	out any,
) error {
	var body []byte
	contentType := ""
	if reqPayload != nil {
		var err error
		body, err = json.Marshal(reqPayload)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		contentType = "application/json"
	}

	raw, _, err := c.doRawWithTimeout(ctx, reqTimeout, method, path, query, body, contentType, "application/json")
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
