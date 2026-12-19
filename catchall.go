package mailtd

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CatchAllService provides access to Email Testing and Private Inboxes API v2 endpoints.
type CatchAllService struct {
	client *Client
}

func escapeInboxSegment(inbox string) string {
	if inbox == "*" {
		return "*"
	}
	return url.PathEscape(inbox)
}

func messageBasePath(domain, inbox, id string) string {
	dom := url.PathEscape(domain)
	mid := url.PathEscape(id)
	if inbox != "" {
		return "/domains/" + dom + "/inboxes/" + escapeInboxSegment(inbox) + "/messages/" + mid
	}
	return "/domains/" + dom + "/messages/" + mid
}

// ── Domains (NO Activate endpoint) ───────────────────────────────────────────

func (s *CatchAllService) ListDomains(ctx context.Context) (*DomainListResponse, error) {
	var out DomainListResponse
	if err := s.client.doJSON(ctx, http.MethodGet, "/domains", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) CreateDomain(ctx context.Context, domain string) (*Domain, error) {
	var out Domain
	if err := s.client.doJSON(ctx, http.MethodPost, "/domains", nil, CreateDomainRequest{Domain: domain}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) GetDomain(ctx context.Context, domain string) (*Domain, error) {
	var out Domain
	path := "/domains/" + url.PathEscape(domain)
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) VerifyDomain(ctx context.Context, domain string) (*DomainVerifyResponse, error) {
	var out DomainVerifyResponse
	path := "/domains/" + url.PathEscape(domain) + "/verify"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) SwitchDomainMode(ctx context.Context, domain, targetMode string) (*SwitchDomainModeResponse, error) {
	var out SwitchDomainModeResponse
	path := "/domains/" + url.PathEscape(domain) + "/switch-mode"
	req := SwitchDomainModeRequest{TargetMode: targetMode}
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) DeleteDomain(ctx context.Context, domain string) (*DomainDeleteResponse, error) {
	var out DomainDeleteResponse
	path := "/domains/" + url.PathEscape(domain)
	if err := s.client.doJSON(ctx, http.MethodDelete, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Inboxes & Messages ───────────────────────────────────────────────────────

func buildInboxQuery(opts *InboxListOptions) url.Values {
	q := url.Values{}
	if opts == nil {
		return q
	}
	if opts.Skip != nil {
		q.Set("skip", strconv.Itoa(*opts.Skip))
	}
	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Sort != "" {
		q.Set("sort", opts.Sort)
	}
	if opts.DecodeSubject != nil {
		q.Set("decode_subject", strconv.FormatBool(*opts.DecodeSubject))
	}
	if opts.Full != nil {
		q.Set("full", strconv.FormatBool(*opts.Full))
	}
	if opts.Wait != "" {
		q.Set("wait", opts.Wait)
	}
	if opts.Delete != "" {
		q.Set("delete", opts.Delete)
	}
	if opts.Tag != "" {
		q.Set("tag", opts.Tag)
	}
	return q
}

func parseWaitDuration(wait string) time.Duration {
	raw := strings.ToLower(strings.TrimSpace(wait))
	if raw == "" {
		return 0
	}
	unit := time.Second
	numStr := raw
	switch {
	case strings.HasSuffix(raw, "ms"):
		unit = time.Millisecond
		numStr = strings.TrimSuffix(raw, "ms")
	case strings.HasSuffix(raw, "s"):
		unit = time.Second
		numStr = strings.TrimSuffix(raw, "s")
	case strings.HasSuffix(raw, "m"):
		unit = time.Minute
		numStr = strings.TrimSuffix(raw, "m")
	case strings.HasSuffix(raw, "h"):
		unit = time.Hour
		numStr = strings.TrimSuffix(raw, "h")
	}
	if numStr == "" {
		return 0
	}
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0
	}
	nanos := val * float64(unit)
	if nanos >= float64(math.MaxInt64) {
		return 0
	}
	return time.Duration(nanos)
}

func (s *CatchAllService) effectiveInboxTimeout(opts *InboxListOptions) time.Duration {
	if s.client.defaultTimeout <= 0 || opts == nil || opts.Wait == "" {
		return 0
	}
	waitDur := parseWaitDuration(opts.Wait)
	if waitDur <= 0 {
		return 0
	}
	candidate := waitDur + 10*time.Second
	if candidate > s.client.defaultTimeout {
		return candidate
	}
	return s.client.defaultTimeout
}

func (s *CatchAllService) ListMessages(ctx context.Context, domain, inbox string, opts *InboxListOptions) (*InboxListResponse, error) {
	path := "/domains/" + url.PathEscape(domain) + "/inboxes"
	if inbox != "" {
		path += "/" + escapeInboxSegment(inbox)
	}
	var out InboxListResponse
	reqTimeout := s.effectiveInboxTimeout(opts)
	if err := s.client.doJSONWithTimeout(ctx, reqTimeout, http.MethodGet, path, buildInboxQuery(opts), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MessageIterator iterates across messages using next_cursor keyset pagination.
type MessageIterator struct {
	service     *CatchAllService
	domain      string
	inbox       string
	opts        InboxListOptions
	cursor      string
	seenCursors map[string]struct{}
	buf         []MessageSummary
	idx         int
	current     MessageSummary
	started     bool
	done        bool
	err         error
}

// NewMessageIterator creates a cursor-based iterator over a domain or inbox.
func (s *CatchAllService) NewMessageIterator(domain, inbox string, opts *InboxListOptions) *MessageIterator {
	var copied InboxListOptions
	if opts != nil {
		copied = *opts
	}
	if copied.Limit <= 0 {
		copied.Limit = 50
	}
	return &MessageIterator{
		service:     s,
		domain:      domain,
		inbox:       inbox,
		opts:        copied,
		cursor:      copied.Cursor,
		seenCursors: make(map[string]struct{}),
	}
}

// Next advances to the next message, fetching subsequent cursor pages as needed.
func (it *MessageIterator) Next(ctx context.Context) bool {
	if it.err != nil {
		return false
	}
	for {
		if it.idx < len(it.buf) {
			it.current = it.buf[it.idx]
			it.idx++
			return true
		}
		if it.done {
			return false
		}
		if it.started && it.cursor == "" {
			it.done = true
			return false
		}

		reqOpts := it.opts
		reqOpts.Skip = nil
		reqOpts.Cursor = it.cursor

		page, err := it.service.ListMessages(ctx, it.domain, it.inbox, &reqOpts)
		if err != nil {
			it.err = err
			it.done = true
			return false
		}
		it.started = true
		it.buf = page.Msgs
		it.idx = 0

		if page.NextCursor == nil || *page.NextCursor == "" {
			it.cursor = ""
			it.done = true
		} else if _, seen := it.seenCursors[*page.NextCursor]; seen {
			it.cursor = ""
			it.done = true
		} else {
			it.seenCursors[*page.NextCursor] = struct{}{}
			it.cursor = *page.NextCursor
		}

		if len(it.buf) == 0 && it.done {
			return false
		}
	}
}

// Item returns the current MessageSummary after Next returns true.
func (it *MessageIterator) Item() MessageSummary {
	return it.current
}

// Err returns any error encountered while paging.
func (it *MessageIterator) Err() error {
	return it.err
}

// WaitForEmail long-polls an inbox (or all inboxes across a domain) with ?wait=.
func (s *CatchAllService) WaitForEmail(ctx context.Context, domain, inbox, wait string, opts *InboxListOptions) (*InboxListResponse, error) {
	var merged InboxListOptions
	if opts != nil {
		merged = *opts
	}
	if wait == "" {
		wait = "30s"
	}
	merged.Wait = wait
	return s.ListMessages(ctx, domain, inbox, &merged)
}

// InjectEmail injects a message via POST /domains/{domain}/inboxes/{inbox}.
// payload may be InjectMessageRequest, *InjectMessageRequest, map[string]any (sent as application/json),
// or []byte / string (sent as message/rfc822).
func (s *CatchAllService) InjectEmail(ctx context.Context, domain, inbox string, payload any) (*InjectMessageResponse, error) {
	path := "/domains/" + url.PathEscape(domain) + "/inboxes/" + escapeInboxSegment(inbox)
	var (
		body        []byte
		contentType string
		err         error
	)
	switch v := payload.(type) {
	case InjectMessageRequest:
		body, err = json.Marshal(v)
		contentType = "application/json"
	case *InjectMessageRequest:
		if v == nil {
			return nil, fmt.Errorf("inject payload cannot be nil")
		}
		body, err = json.Marshal(v)
		contentType = "application/json"
	case map[string]any:
		body, err = json.Marshal(v)
		contentType = "application/json"
	case []byte:
		body = v
		contentType = "message/rfc822"
	case string:
		body = []byte(v)
		contentType = "message/rfc822"
	default:
		return nil, fmt.Errorf("unsupported inject payload type %T (expected InjectMessageRequest, map[string]any, []byte, or string)", payload)
	}
	if err != nil {
		return nil, fmt.Errorf("marshal inject payload: %w", err)
	}

	raw, _, err := s.client.doRaw(ctx, http.MethodPost, path, nil, body, contentType, "application/json")
	if err != nil {
		return nil, err
	}
	var out InjectMessageResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode inject response: %w", err)
	}
	return &out, nil
}

// InjectRawEmail injects a raw RFC 5322 message with Content-Type: message/rfc822.
func (s *CatchAllService) InjectRawEmail(ctx context.Context, domain, inbox string, rawRFC822 []byte) (*InjectMessageResponse, error) {
	return s.InjectEmail(ctx, domain, inbox, rawRFC822)
}

func (s *CatchAllService) GetMessage(ctx context.Context, domain, inbox, id, deleteParam string) (*MessageDetail, error) {
	q := url.Values{}
	if deleteParam != "" {
		q.Set("delete", deleteParam)
	}
	var out MessageDetail
	if err := s.client.doJSON(ctx, http.MethodGet, messageBasePath(domain, inbox, id), q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) GetHeaders(ctx context.Context, domain, inbox, id string) (*MessageHeadersResponse, error) {
	var out MessageHeadersResponse
	if err := s.client.doJSON(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/headers", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) GetLinks(ctx context.Context, domain, inbox, id string) (*MessageLinksResponse, error) {
	var out MessageLinksResponse
	if err := s.client.doJSON(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/links", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) GetLinksFull(ctx context.Context, domain, inbox, id string) (*MessageLinksResponse, error) {
	var out MessageLinksResponse
	if err := s.client.doJSON(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/linksfull", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) GetSMTPLog(ctx context.Context, domain, inbox, id string) (*MessageSmtpLogResponse, error) {
	var out MessageSmtpLogResponse
	if err := s.client.doJSON(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/smtplog", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) GetText(ctx context.Context, domain, inbox, id string) (string, error) {
	raw, _, err := s.client.doRaw(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/text", nil, nil, "", "text/plain")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (s *CatchAllService) GetTextPlain(ctx context.Context, domain, inbox, id string) (string, error) {
	raw, _, err := s.client.doRaw(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/textplain", nil, nil, "", "text/plain")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (s *CatchAllService) GetTextHTML(ctx context.Context, domain, inbox, id string) (string, error) {
	raw, _, err := s.client.doRaw(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/texthtml", nil, nil, "", "text/html")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (s *CatchAllService) GetRaw(ctx context.Context, domain, inbox, id string) ([]byte, error) {
	raw, _, err := s.client.doRaw(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/raw", nil, nil, "", "message/rfc822")
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *CatchAllService) ListAttachments(ctx context.Context, domain, inbox, id string) (*MessageAttachmentsResponse, error) {
	var out MessageAttachmentsResponse
	if err := s.client.doJSON(ctx, http.MethodGet, messageBasePath(domain, inbox, id)+"/attachments", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) DownloadAttachment(ctx context.Context, domain, inbox, id, attID string) ([]byte, error) {
	raw, _, _, err := s.DownloadAttachmentWithMetadata(ctx, domain, inbox, id, attID)
	return raw, err
}

// DownloadAttachmentWithMetadata returns the bytes, suggested filename and media type in one request.
func (s *CatchAllService) DownloadAttachmentWithMetadata(ctx context.Context, domain, inbox, id, attID string) ([]byte, string, string, error) {
	path := messageBasePath(domain, inbox, id) + "/attachments/" + url.PathEscape(attID)
	raw, headers, err := s.client.doRaw(ctx, http.MethodGet, path, nil, nil, "", "application/octet-stream, */*")
	if err != nil {
		return nil, "", "", err
	}
	_, params, _ := mime.ParseMediaType(headers.Get("Content-Disposition"))
	contentType := headers.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	return raw, params["filename"], contentType, nil
}

func (s *CatchAllService) DeleteMessage(ctx context.Context, domain, inbox, id string) (*DeleteMessagesResponse, error) {
	var out DeleteMessagesResponse
	if err := s.client.doJSON(ctx, http.MethodDelete, messageBasePath(domain, inbox, id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) DeleteInbox(ctx context.Context, domain, inbox string) (*DeleteMessagesResponse, error) {
	path := "/domains/" + url.PathEscape(domain) + "/inboxes/" + escapeInboxSegment(inbox)
	var out DeleteMessagesResponse
	if err := s.client.doJSON(ctx, http.MethodDelete, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) DeleteAllInboxes(ctx context.Context, domain string) (*DeleteMessagesResponse, error) {
	path := "/domains/" + url.PathEscape(domain) + "/inboxes"
	var out DeleteMessagesResponse
	if err := s.client.doJSON(ctx, http.MethodDelete, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Routing Rules ────────────────────────────────────────────────────────────

func (s *CatchAllService) ListRules(ctx context.Context, domain string) ([]Rule, error) {
	var out RuleListResponse
	path := "/domains/" + url.PathEscape(domain) + "/rules"
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Rules, nil
}

func (s *CatchAllService) GetRule(ctx context.Context, domain, ruleID string) (*Rule, error) {
	var out Rule
	path := "/domains/" + url.PathEscape(domain) + "/rules/" + url.PathEscape(ruleID)
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) CreateRule(ctx context.Context, domain string, req CreateRuleRequest) (*Rule, error) {
	var out Rule
	path := "/domains/" + url.PathEscape(domain) + "/rules"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) UpdateRule(ctx context.Context, domain, ruleID string, req UpdateRuleRequest) (*Rule, error) {
	var out Rule
	path := "/domains/" + url.PathEscape(domain) + "/rules/" + url.PathEscape(ruleID)
	if err := s.client.doJSON(ctx, http.MethodPut, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) DeleteRule(ctx context.Context, domain, ruleID string) error {
	path := "/domains/" + url.PathEscape(domain) + "/rules/" + url.PathEscape(ruleID)
	_, _, err := s.client.doRaw(ctx, http.MethodDelete, path, nil, nil, "", "*/*")
	return err
}

func (s *CatchAllService) EnableRule(ctx context.Context, domain, ruleID string) (*Rule, error) {
	var out Rule
	path := "/domains/" + url.PathEscape(domain) + "/rules/" + url.PathEscape(ruleID) + "/enable"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) DisableRule(ctx context.Context, domain, ruleID string) (*Rule, error) {
	var out Rule
	path := "/domains/" + url.PathEscape(domain) + "/rules/" + url.PathEscape(ruleID) + "/disable"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) ListRuleDeliveries(ctx context.Context, domain, ruleID string) ([]RuleDeliveryLogEntry, error) {
	var out RuleDeliveriesResponse
	path := "/domains/" + url.PathEscape(domain) + "/rules/" + url.PathEscape(ruleID) + "/deliveries"
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Deliveries, nil
}

// ── Inbound Webhooks ─────────────────────────────────────────────────────────

func (s *CatchAllService) ListInboundEndpoints(ctx context.Context) ([]InboundEndpoint, error) {
	var out InboundEndpointListResponse
	if err := s.client.doJSON(ctx, http.MethodGet, "/inbound-endpoints", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Endpoints, nil
}

func (s *CatchAllService) GetInboundEndpoint(ctx context.Context, id string) (*InboundEndpoint, error) {
	var out InboundEndpoint
	path := "/inbound-endpoints/" + url.PathEscape(id)
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) CreateInboundEndpoint(ctx context.Context, req CreateInboundEndpointRequest) (*InboundEndpointSecretResponse, error) {
	var out InboundEndpointSecretResponse
	if err := s.client.doJSON(ctx, http.MethodPost, "/inbound-endpoints", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) RotateInboundEndpoint(ctx context.Context, id string, req ...RotateInboundSecretRequest) (*InboundEndpointSecretResponse, error) {
	var out InboundEndpointSecretResponse
	var body any
	if len(req) > 0 && req[0].SigningSecret != "" {
		body = req[0]
	}
	path := "/inbound-endpoints/" + url.PathEscape(id) + "/rotate"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) DeleteInboundEndpoint(ctx context.Context, id string) error {
	path := "/inbound-endpoints/" + url.PathEscape(id)
	_, _, err := s.client.doRaw(ctx, http.MethodDelete, path, nil, nil, "", "*/*")
	return err
}

// ── Unified API Tokens Service (`/api/v2/tokens*`) ───────────────────────────

type TokensService struct {
	client *Client
}

func (s *TokensService) List(ctx context.Context) ([]TokenInfo, error) {
	var out TokenListResponse
	if err := s.client.doJSON(ctx, http.MethodGet, "/tokens", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Tokens, nil
}

func (s *TokensService) Get(ctx context.Context, id string) (*TokenInfo, error) {
	var out TokenInfo
	path := "/tokens/" + url.PathEscape(id)
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *TokensService) Create(ctx context.Context, req CreateTokenRequest) (*CreateTokenResponse, error) {
	if req.Scope != "" && (req.AccessMode == "personal_full" || (req.Scope != "read" && req.Scope != "write" && req.Scope != "admin")) {
		return nil, fmt.Errorf("scope requires catchall_scoped and read, write or admin")
	}
	var out CreateTokenResponse
	if err := s.client.doJSON(ctx, http.MethodPost, "/tokens", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *TokensService) Delete(ctx context.Context, id string) error {
	path := "/tokens/" + url.PathEscape(id)
	_, _, err := s.client.doRaw(ctx, http.MethodDelete, path, nil, nil, "", "*/*")
	return err
}

// ── Unified Outbound Webhooks Service (`/api/v2/webhooks*`) ──────────────────

type WebhooksService struct {
	client *Client
}

func (s *WebhooksService) List(ctx context.Context) (*UnifiedWebhookListResponse, error) {
	var out UnifiedWebhookListResponse
	if err := s.client.doJSON(ctx, http.MethodGet, "/webhooks", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *WebhooksService) Get(ctx context.Context, id string) (*UnifiedWebhook, error) {
	var out UnifiedWebhook
	path := "/webhooks/" + url.PathEscape(id)
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *WebhooksService) Create(ctx context.Context, req CreateWebhookRequest) (*WebhookSecretResponse, error) {
	var out WebhookSecretResponse
	if err := s.client.doJSON(ctx, http.MethodPost, "/webhooks", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *WebhooksService) Update(ctx context.Context, id string, req UpdateWebhookRequest) (*UnifiedWebhook, error) {
	var out UnifiedWebhook
	path := "/webhooks/" + url.PathEscape(id)
	if err := s.client.doJSON(ctx, http.MethodPut, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *WebhooksService) Delete(ctx context.Context, id string) error {
	path := "/webhooks/" + url.PathEscape(id)
	_, _, err := s.client.doRaw(ctx, http.MethodDelete, path, nil, nil, "", "*/*")
	return err
}

func (s *WebhooksService) Rotate(ctx context.Context, id string) (*WebhookSecretResponse, error) {
	var out WebhookSecretResponse
	path := "/webhooks/" + url.PathEscape(id) + "/rotate"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *WebhooksService) Enable(ctx context.Context, id string) (*UnifiedWebhook, error) {
	var out UnifiedWebhook
	path := "/webhooks/" + url.PathEscape(id) + "/enable"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *WebhooksService) Disable(ctx context.Context, id string) (*UnifiedWebhook, error) {
	var out UnifiedWebhook
	path := "/webhooks/" + url.PathEscape(id) + "/disable"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *WebhooksService) ListDeliveries(ctx context.Context, id string) ([]WebhookDelivery, error) {
	var out WebhookDeliveriesResponse
	path := "/webhooks/" + url.PathEscape(id) + "/deliveries"
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Deliveries, nil
}

func (s *WebhooksService) Test(ctx context.Context, id string) (*TestWebhookResponse, error) {
	var out TestWebhookResponse
	path := "/webhooks/" + url.PathEscape(id) + "/test"
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Unified Tokens (delegated compat aliases on CatchAllService) ─────────────

func (s *CatchAllService) ListTokens(ctx context.Context) ([]TokenInfo, error) {
	return s.client.Tokens.List(ctx)
}

func (s *CatchAllService) GetToken(ctx context.Context, id string) (*TokenInfo, error) {
	return s.client.Tokens.Get(ctx, id)
}

func (s *CatchAllService) CreateToken(ctx context.Context, req CreateTokenRequest) (*CreateTokenResponse, error) {
	return s.client.Tokens.Create(ctx, req)
}

func (s *CatchAllService) DeleteToken(ctx context.Context, id string) error {
	return s.client.Tokens.Delete(ctx, id)
}

// ── Teams, Members, Billing, Stats & Load Testing ────────────────────────────

func (s *CatchAllService) ListTeams(ctx context.Context) (*TeamsResponse, error) {
	var out TeamsResponse
	if err := s.client.doJSON(ctx, http.MethodGet, "/teams", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) ListMembers(ctx context.Context) ([]TeamMember, error) {
	var out TeamMembersListResponse
	if err := s.client.doJSON(ctx, http.MethodGet, "/team/members", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Members, nil
}

func (s *CatchAllService) InviteMember(ctx context.Context, email, role string) (*TeamMember, error) {
	var out TeamMember
	req := InviteMemberRequest{Email: email, Role: role}
	if err := s.client.doJSON(ctx, http.MethodPost, "/team/members", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) UpdateMemberRole(ctx context.Context, memberID, role string) (*TeamMember, error) {
	var out TeamMember
	path := "/team/members/" + url.PathEscape(memberID)
	req := UpdateMemberRoleRequest{Role: role}
	if err := s.client.doJSON(ctx, http.MethodPatch, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) RemoveMember(ctx context.Context, memberID string) error {
	path := "/team/members/" + url.PathEscape(memberID)
	_, _, err := s.client.doRaw(ctx, http.MethodDelete, path, nil, nil, "", "*/*")
	return err
}

func (s *CatchAllService) GetBillingPlan(ctx context.Context) (*BillingPlanResponse, error) {
	var out BillingPlanResponse
	if err := s.client.doJSON(ctx, http.MethodGet, "/billing/plan", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) GetTeamStats(ctx context.Context, days int) (*TeamStatsResponse, error) {
	q := url.Values{}
	if days > 0 {
		q.Set("days", strconv.Itoa(days))
	}
	var out TeamStatsResponse
	if err := s.client.doJSON(ctx, http.MethodGet, "/team/stats", q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) StartLoadTest(ctx context.Context, domain string, durationMinutes int) (*StartLoadTestResponse, error) {
	var out StartLoadTestResponse
	path := "/domains/" + url.PathEscape(domain) + "/load-test/start"
	req := StartLoadTestRequest{DurationMinutes: durationMinutes}
	if err := s.client.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) GetLoadTestStatus(ctx context.Context, domain string) (*LoadTestStatusResponse, error) {
	var out LoadTestStatusResponse
	path := "/domains/" + url.PathEscape(domain) + "/load-test/status"
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *CatchAllService) StopLoadTest(ctx context.Context, domain string) (*StopLoadTestResponse, error) {
	return s.StopLoadTestSession(ctx, domain, "")
}

func (s *CatchAllService) StopLoadTestSession(ctx context.Context, domain, sessionID string) (*StopLoadTestResponse, error) {
	q := url.Values{}
	if sessionID != "" {
		q.Set("session_id", sessionID)
	}
	var out StopLoadTestResponse
	path := "/domains/" + url.PathEscape(domain) + "/load-test/stop"
	if err := s.client.doJSON(ctx, http.MethodPost, path, q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
