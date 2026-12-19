package mailtd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", "01950000-0000-7000-8000-000000000001")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func TestDefaultBaseURLAndTokens(t *testing.T) {
	def := New("td_default")
	if def.BaseURL() != "https://api.mail.td/api/v2" {
		t.Fatalf("unexpected default base URL: %s", def.BaseURL())
	}

	var mu sync.Mutex
	var auths []string
	var tenants []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		tenants = append(tenants, r.Header.Get("X-Tenant-Id"))
		mu.Unlock()
		writeJSON(w, http.StatusOK, DomainListResponse{
			Domains:           []Domain{},
			MaxCustomDomains:  0,
			CustomDomainsUsed: 0,
		})
	}))
	defer srv.Close()

	c1 := New("td_owner_123", WithBaseURL(srv.URL+"/api/v2"), WithTenantID(99))
	c2 := New("td_scoped_456", WithBaseURL(srv.URL+"/api/v2"))

	ctx := context.Background()
	if _, err := c1.CatchAll.ListDomains(ctx); err != nil {
		t.Fatalf("c1 ListDomains failed: %v", err)
	}
	if _, err := c2.CatchAll.ListDomains(ctx); err != nil {
		t.Fatalf("c2 ListDomains failed: %v", err)
	}

	if len(auths) != 2 || auths[0] != "Bearer td_owner_123" || auths[1] != "Bearer td_scoped_456" {
		t.Fatalf("unexpected auth headers: %#v", auths)
	}
	if tenants[0] != "99" || tenants[1] != "" {
		t.Fatalf("unexpected tenant headers: %#v", tenants)
	}
}

func TestRetryBackoffRetryAfterAndRateLimitReset(t *testing.T) {
	var attempts atomic.Int32
	httpDate := time.Now().UTC().Add(4 * time.Second).Format(http.TimeFormat)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		switch n {
		case 1:
			w.Header().Set("Retry-After", "2")
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error":      "rate_limited",
				"message":    "slow down",
				"request_id": "req-1",
			})
		case 2:
			w.Header().Set("Retry-After", httpDate)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error":      "service_unavailable",
				"message":    "draining",
				"request_id": "req-2",
			})
		case 3:
			w.Header().Set("RateLimit-Reset", "5")
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error":      "rate_limited",
				"message":    "window reset",
				"request_id": "req-3",
			})
		default:
			writeJSON(w, http.StatusOK, DomainListResponse{
				Domains:          []Domain{},
				MaxCustomDomains: 100,
			})
		}
	}))
	defer srv.Close()

	var sleeps []time.Duration
	c := New(
		"td_retry",
		WithBaseURL(srv.URL+"/api/v2"),
		WithMaxRetries(3),
		WithSleepFunc(func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		}),
	)

	res, err := c.CatchAll.ListDomains(context.Background())
	if err != nil {
		t.Fatalf("expected retry success, got %v", err)
	}
	if res.MaxCustomDomains != 100 {
		t.Fatalf("expected MaxCustomDomains=100, got %d", res.MaxCustomDomains)
	}
	if len(sleeps) != 3 {
		t.Fatalf("expected 3 retry sleeps, got %d (%v)", len(sleeps), sleeps)
	}
	if sleeps[0] != 2*time.Second {
		t.Fatalf("expected 2s Retry-After, got %v", sleeps[0])
	}
	if sleeps[1] <= 500*time.Millisecond || sleeps[1] > 5*time.Second {
		t.Fatalf("expected HTTP-date Retry-After ~3-4s, got %v", sleeps[1])
	}
	if sleeps[2] != 5*time.Second {
		t.Fatalf("expected 5s RateLimit-Reset, got %v", sleeps[2])
	}
}

func TestContextCanceledDuringRetryAndAPIErrorEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/domains" && r.Method == http.MethodPost {
			writeJSON(w, http.StatusPaymentRequired, map[string]any{
				"error":      "plus_required",
				"message":    "Plus required",
				"request_id": "req-402",
				"details":    map[string]any{"plan": "free_trial"},
			})
			return
		}
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":      "rate_limited",
			"message":    "busy",
			"request_id": "req-429",
		})
	}))
	defer srv.Close()

	c := New("td_err", WithBaseURL(srv.URL+"/api/v2"), WithMaxRetries(2))

	_, err := c.CatchAll.CreateDomain(context.Background(), "qa.example.com")
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("expected *APIError, got %T: %v", err, err)
	}
	if apiErr.Status != http.StatusPaymentRequired || apiErr.Code != "plus_required" || apiErr.RequestID != "req-402" {
		t.Fatalf("unexpected APIError: %#v", apiErr)
	}
	if !strings.Contains(string(apiErr.Details), "free_trial") {
		t.Fatalf("expected details JSON, got %s", string(apiErr.Details))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err = c.CatchAll.ListDomains(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded during retry sleep, got %v", err)
	}
}

func TestMessageIteratorMultiPageCursor(t *testing.T) {
	c2 := "cur_2"
	c3 := "cur_3"
	var seenCursors []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := r.URL.Query().Get("cursor")
		seenCursors = append(seenCursors, cur)
		switch cur {
		case "":
			writeJSON(w, http.StatusOK, InboxListResponse{
				Domain: "t-12345678.test.mail.td",
				To:     "*",
				Msgs: []MessageSummary{
					{ID: "m1", DomainID: 1, Domain: "t-12345678.test.mail.td", To: "a", From: "s@e", Subject: "One", RawSize: 10, Time: "2026-12-12T10:00:00Z"},
					{ID: "m2", DomainID: 1, Domain: "t-12345678.test.mail.td", To: "b", From: "s@e", Subject: "Two", RawSize: 10, Time: "2026-12-12T09:59:00Z"},
				},
				NextCursor: &c2,
			})
		case "cur_2":
			writeJSON(w, http.StatusOK, InboxListResponse{
				Domain: "t-12345678.test.mail.td",
				To:     "*",
				Msgs: []MessageSummary{
					{ID: "m3", DomainID: 1, Domain: "t-12345678.test.mail.td", To: "c", From: "s@e", Subject: "Three", RawSize: 10, Time: "2026-12-12T09:58:00Z"},
				},
				NextCursor: &c3,
			})
		case "cur_3":
			writeJSON(w, http.StatusOK, InboxListResponse{
				Domain: "t-12345678.test.mail.td",
				To:     "*",
				Msgs: []MessageSummary{
					{ID: "m4", DomainID: 1, Domain: "t-12345678.test.mail.td", To: "d", From: "s@e", Subject: "Four", RawSize: 10, Time: "2026-12-12T09:57:00Z"},
				},
				NextCursor: nil,
			})
		default:
			t.Fatalf("unexpected cursor %q", cur)
		}
	}))
	defer srv.Close()

	c := New("td_iter", WithBaseURL(srv.URL+"/api/v2"))
	it := c.CatchAll.NewMessageIterator("t-12345678.test.mail.td", "*", &InboxListOptions{Limit: 2, Sort: "descending"})
	var ids []string
	for it.Next(context.Background()) {
		ids = append(ids, it.Item().ID)
	}
	if err := it.Err(); err != nil {
		t.Fatalf("iterator error: %v", err)
	}
	if strings.Join(ids, ",") != "m1,m2,m3,m4" {
		t.Fatalf("unexpected message ids: %v", ids)
	}
	if strings.Join(seenCursors, "|") != "|cur_2|cur_3" {
		t.Fatalf("unexpected cursors: %v", seenCursors)
	}
}

func TestInjectEmailJSONAndRFC822(t *testing.T) {
	type rec struct {
		ct   string
		body string
	}
	var got []rec

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, rec{ct: r.Header.Get("Content-Type"), body: string(b)})
		writeJSON(w, http.StatusOK, InjectMessageResponse{
			Status: "ok",
			ID:     "01950000-0000-7000-8000-0000000000aa",
			Domain: "qa.example.com",
			To:     "signup",
		})
	}))
	defer srv.Close()

	c := New("td_inject", WithBaseURL(srv.URL+"/api/v2"))
	ctx := context.Background()
	txt := "Hello"

	if _, err := c.CatchAll.InjectEmail(ctx, "qa.example.com", "signup", InjectMessageRequest{
		From: "bot@example.com", Subject: "Struct JSON", Text: &txt,
	}); err != nil {
		t.Fatalf("struct inject failed: %v", err)
	}
	if _, err := c.CatchAll.InjectEmail(ctx, "qa.example.com", "signup", map[string]any{
		"from": "bot@example.com", "subject": "Map JSON",
	}); err != nil {
		t.Fatalf("map inject failed: %v", err)
	}
	if _, err := c.CatchAll.InjectEmail(ctx, "qa.example.com", "signup", "From: a@b\r\nSubject: Raw Str\r\n\r\nBody"); err != nil {
		t.Fatalf("string rfc822 inject failed: %v", err)
	}
	if _, err := c.CatchAll.InjectRawEmail(ctx, "qa.example.com", "signup", []byte("From: a@b\r\nSubject: Raw Bytes\r\n\r\nBody")); err != nil {
		t.Fatalf("bytes rfc822 inject failed: %v", err)
	}

	if len(got) != 4 {
		t.Fatalf("expected 4 requests, got %d", len(got))
	}
	if got[0].ct != "application/json" || !strings.Contains(got[0].body, "Struct JSON") {
		t.Fatalf("unexpected req 0: %+v", got[0])
	}
	if got[1].ct != "application/json" || !strings.Contains(got[1].body, "Map JSON") {
		t.Fatalf("unexpected req 1: %+v", got[1])
	}
	if got[2].ct != "message/rfc822" || !strings.Contains(got[2].body, "Raw Str") {
		t.Fatalf("unexpected req 2: %+v", got[2])
	}
	if got[3].ct != "message/rfc822" || !strings.Contains(got[3].body, "Raw Bytes") {
		t.Fatalf("unexpected req 3: %+v", got[3])
	}
}

func TestAllPrivateCatchAllAndTrack1Endpoints(t *testing.T) {
	const (
		dom    = "qa.example.com"
		msgID  = "01950000-0000-7000-8000-000000000010"
		ruleID = "01950000-0000-7000-8000-000000000020"
		epID   = "01950000-0000-7000-8000-000000000030"
		tokID  = "01950000-0000-7000-8000-000000000040"
		memID  = "01950000-0000-7000-8000-000000000050"
		whID   = "01950000-0000-7000-8000-000000000060"
	)

	mxPrio := 10
	domDTO := Domain{
		DomainID:          7,
		Domain:            dom,
		Status:            "active",
		IsHostedSubdomain: false,
		DNSRecords: []DomainDnsRecord{
			{Type: "TXT", Host: "_tempmail." + dom, Value: "tempmail-verify=abc"},
			{Type: "MX", Host: dom, Value: "mx.mail.td", Priority: &mxPrio},
		},
		CreatedAt: "2026-12-12T00:00:00Z",
	}
	ruleDTO := Rule{ID: ruleID, DomainID: 7, Name: "Tag OTP", Priority: 10, Enabled: true, MatchType: "ALL", CreatedAt: "2026-12-12T00:00:00Z", UpdatedAt: "2026-12-12T00:00:00Z"}
	epDTO := InboundEndpoint{ID: epID, DomainID: 7, Name: "Inbound Webhook", EndpointID: "0123456789abcdef0123456789abcdef", HMACProvider: "generic", Enabled: true, HasSecret: true, CreatedAt: "2026-12-12T00:00:00Z", UpdatedAt: "2026-12-12T00:00:00Z"}
	tokDTO := TokenInfo{ID: tokID, Name: "CI", AccessMode: "catchall_scoped", Scope: "admin", CreatedAt: "2026-12-12T00:00:00Z"}
	whDTO := UnifiedWebhook{ID: whID, Scope: "catchall", Kind: "http", Name: "CI Hook", URL: "https://hooks.example.com/events", Events: []string{"catchall.message.received"}, SubscribeAll: true, Enabled: true, Status: "active", CreatedAt: "2026-12-12T00:00:00Z", UpdatedAt: "2026-12-12T00:00:00Z"}
	memDTO := TeamMember{ID: memID, InvitedEmail: "qa@example.com", Role: "member", Status: "pending", CreatedAt: "2026-12-12T00:00:00Z"}
	sec1, sec2 := "whsec_1", "whsec_2"
	http200 := 200

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		switch key {
		// Track 1
		case "GET /api/v2/system-domains":
			writeJSON(w, http.StatusOK, map[string]any{"domains": []map[string]any{{"domain": "mail.td", "default": true}, {"domain": "second.test"}}})
		case "POST /api/v2/token":
			writeJSON(w, http.StatusOK, TokenExchangeResponse{ID: "acc-1", Address: "u@mail.td", Token: "jwt-1"})
		case "POST /api/v2/accounts":
			writeJSON(w, http.StatusCreated, map[string]any{"id": "acc-1", "address": "u@mail.td", "token": "jwt-created"})
		case "GET /api/v2/accounts/acc-1":
			writeJSON(w, http.StatusOK, map[string]any{"id": "acc-1", "address": "u@mail.td", "role": "user", "quota": 1048576, "used": 128, "created_at": "2026-12-12T10:00:00Z"})
		case "DELETE /api/v2/accounts/acc-1":
			w.WriteHeader(http.StatusNoContent)
		case "GET /api/v2/accounts/acc-1/messages":
			writeJSON(w, http.StatusOK, map[string]any{"messages": []any{map[string]any{"id": "m-1", "sender": "s@example.com", "subject": "Hi", "size": 42, "is_read": false, "created_at": "2026-12-12T10:00:00Z"}}, "page": 1})
		case "GET /api/v2/accounts/acc-1/messages/m-1":
			writeJSON(w, http.StatusOK, map[string]any{"id": "m-1", "sender": "s@example.com", "subject": "Hi", "address": "u@mail.td", "size": 42, "created_at": "2026-12-12T10:00:00Z", "text_body": "Hello", "html_body": "<p>Hello</p>", "attachments": []any{}})
		case "DELETE /api/v2/accounts/acc-1/messages/m-1":
			w.WriteHeader(http.StatusNoContent)
		case "GET /api/v2/user/me":
			writeJSON(w, http.StatusOK, map[string]any{"email": "owner@example.com"})
		case "GET /api/v2/history/mailboxes":
			writeJSON(w, http.StatusOK, map[string]any{"mailboxes": []any{}})
		case "POST /api/v2/history/mailboxes/acc-1/switch":
			writeJSON(w, http.StatusOK, TokenExchangeResponse{ID: "acc-1", Address: "u@mail.td", Token: "jwt-switched"})

		// Domains
		case "GET /api/v2/domains":
			writeJSON(w, http.StatusOK, DomainListResponse{Domains: []Domain{domDTO}, MaxCustomDomains: 100, CustomDomainsUsed: 1})
		case "POST /api/v2/domains":
			writeJSON(w, http.StatusCreated, domDTO)
		case "GET /api/v2/domains/" + dom:
			writeJSON(w, http.StatusOK, domDTO)
		case "POST /api/v2/domains/" + dom + "/verify":
			writeJSON(w, http.StatusOK, DomainVerifyResponse{Domain: domDTO, MXVerified: true, TXTVerified: true})
		case "POST /api/v2/domains/" + dom + "/switch-mode":
			var req SwitchDomainModeRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			t1ID := "01950000-0000-7000-8000-000000000099"
			delMsgs := uint64(4)
			writeJSON(w, http.StatusOK, SwitchDomainModeResponse{
				Domain:          dom,
				Mode:            req.TargetMode,
				Status:          "active",
				Track1DomainID:  &t1ID,
				DeletedMessages: &delMsgs,
			})
		case "DELETE /api/v2/domains/" + dom:
			writeJSON(w, http.StatusAccepted, DomainDeleteResponse{Domain: dom, Status: "deleting", DeletedMessages: 12, AsyncReapScheduled: true})

		// Inboxes & Messages
		case "GET /api/v2/domains/" + dom + "/inboxes", "GET /api/v2/domains/" + dom + "/inboxes/alice":
			writeJSON(w, http.StatusOK, InboxListResponse{Domain: dom, To: "alice", Msgs: []MessageSummary{}})
		case "DELETE /api/v2/domains/" + dom + "/inboxes/alice":
			writeJSON(w, http.StatusOK, DeleteMessagesResponse{Status: "ok", Count: 3})
		case "DELETE /api/v2/domains/" + dom + "/inboxes":
			writeJSON(w, http.StatusOK, DeleteMessagesResponse{Status: "ok", Count: 10})
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID, "GET /api/v2/domains/" + dom + "/inboxes/alice/messages/" + msgID:
			writeJSON(w, http.StatusOK, MessageDetail{ID: msgID, DomainID: 7, Domain: dom, To: "alice", From: "s@e", Subject: "Welcome", RawSize: 100, Time: "2026-12-12T10:00:00Z", Headers: map[string]any{"subject": "Welcome"}})
		case "DELETE /api/v2/domains/" + dom + "/messages/" + msgID:
			writeJSON(w, http.StatusOK, DeleteMessagesResponse{Status: "ok", Count: 1})
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/headers":
			writeJSON(w, http.StatusOK, MessageHeadersResponse{ID: msgID, Headers: map[string]any{"x-test": "1"}})
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/links":
			writeJSON(w, http.StatusOK, MessageLinksResponse{ID: msgID, Links: []json.RawMessage{json.RawMessage(`"https://mail.td"`)}})
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/linksfull":
			writeJSON(w, http.StatusOK, MessageLinksResponse{ID: msgID, Links: []json.RawMessage{json.RawMessage(`{"href":"https://mail.td","text":"Home"}`)}})
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/smtplog":
			writeJSON(w, http.StatusOK, MessageSmtpLogResponse{ID: msgID, SMTPLog: []string{"220 OK"}})
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/text":
			_, _ = w.Write([]byte("Hello text"))
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/textplain":
			_, _ = w.Write([]byte("Hello plain"))
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/texthtml":
			_, _ = w.Write([]byte("<p>Hello html</p>"))
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/raw":
			_, _ = w.Write([]byte("From: a@b\r\n\r\nRawEml"))
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/attachments":
			writeJSON(w, http.StatusOK, MessageAttachmentsResponse{ID: msgID, Attachments: []AttachmentManifestEntry{{AttID: "att-0", Filename: "doc.pdf", ContentType: "application/pdf", ContentDisposition: "attachment", DecodedSize: 4}}})
		case "GET /api/v2/domains/" + dom + "/messages/" + msgID + "/attachments/att-0":
			_, _ = w.Write([]byte("%PDF"))

		// Rules
		case "GET /api/v2/domains/" + dom + "/rules":
			writeJSON(w, http.StatusOK, RuleListResponse{Rules: []Rule{ruleDTO}})
		case "POST /api/v2/domains/" + dom + "/rules":
			writeJSON(w, http.StatusCreated, ruleDTO)
		case "GET /api/v2/domains/" + dom + "/rules/" + ruleID:
			writeJSON(w, http.StatusOK, ruleDTO)
		case "PUT /api/v2/domains/" + dom + "/rules/" + ruleID:
			updated := ruleDTO
			updated.Priority = 5
			writeJSON(w, http.StatusOK, updated)
		case "DELETE /api/v2/domains/" + dom + "/rules/" + ruleID:
			w.WriteHeader(http.StatusNoContent)
		case "POST /api/v2/domains/" + dom + "/rules/" + ruleID + "/enable":
			writeJSON(w, http.StatusOK, ruleDTO)
		case "POST /api/v2/domains/" + dom + "/rules/" + ruleID + "/disable":
			dis := ruleDTO
			dis.Enabled = false
			writeJSON(w, http.StatusOK, dis)
		case "GET /api/v2/domains/" + dom + "/rules/" + ruleID + "/deliveries":
			writeJSON(w, http.StatusOK, RuleDeliveriesResponse{Deliveries: []RuleDeliveryLogEntry{{MsgID: msgID, Action: "WEBHOOK", Status: "ok", HTTPStatus: &http200, Attempt: 1, Timestamp: "2026-12-12T10:00:00Z"}}})

		// Inbound Endpoints
		case "GET /api/v2/inbound-endpoints":
			writeJSON(w, http.StatusOK, InboundEndpointListResponse{Endpoints: []InboundEndpoint{epDTO}})
		case "GET /api/v2/inbound-endpoints/" + epID:
			writeJSON(w, http.StatusOK, epDTO)
		case "POST /api/v2/inbound-endpoints":
			var req CreateInboundEndpointRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			sec := sec1
			if req.SigningSecret != "" {
				sec = req.SigningSecret
			}
			writeJSON(w, http.StatusCreated, InboundEndpointSecretResponse{Endpoint: epDTO, SigningSecret: &sec})
		case "POST /api/v2/inbound-endpoints/" + epID + "/rotate":
			var req RotateInboundSecretRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			sec := sec2
			if req.SigningSecret != "" {
				sec = req.SigningSecret
			}
			writeJSON(w, http.StatusOK, InboundEndpointSecretResponse{Endpoint: epDTO, SigningSecret: &sec})
		case "DELETE /api/v2/inbound-endpoints/" + epID:
			w.WriteHeader(http.StatusNoContent)

		// Unified Tokens
		case "GET /api/v2/tokens":
			writeJSON(w, http.StatusOK, TokenListResponse{Tokens: []TokenInfo{tokDTO}})
		case "GET /api/v2/tokens/" + tokID:
			writeJSON(w, http.StatusOK, tokDTO)
		case "POST /api/v2/tokens":
			writeJSON(w, http.StatusCreated, CreateTokenResponse{TokenInfo: tokDTO, Token: "td_created"})
		case "DELETE /api/v2/tokens/" + tokID:
			w.WriteHeader(http.StatusNoContent)

		// Unified Outbound Webhooks
		case "GET /api/v2/webhooks":
			writeJSON(w, http.StatusOK, UnifiedWebhookListResponse{Webhooks: []UnifiedWebhook{whDTO}, MailboxesLimit: 1, CatchAllLimit: 50, CatchAllUsed: 1, MailboxesAllowed: true})
		case "GET /api/v2/webhooks/" + whID:
			writeJSON(w, http.StatusOK, whDTO)
		case "POST /api/v2/webhooks":
			writeJSON(w, http.StatusCreated, WebhookSecretResponse{Webhook: whDTO, SigningSecret: &sec1})
		case "PUT /api/v2/webhooks/" + whID:
			upd := whDTO
			upd.Name = "CI Hook Updated"
			writeJSON(w, http.StatusOK, upd)
		case "DELETE /api/v2/webhooks/" + whID:
			w.WriteHeader(http.StatusNoContent)
		case "POST /api/v2/webhooks/" + whID + "/rotate":
			writeJSON(w, http.StatusOK, WebhookSecretResponse{Webhook: whDTO, SigningSecret: &sec2})
		case "POST /api/v2/webhooks/" + whID + "/enable":
			writeJSON(w, http.StatusOK, whDTO)
		case "POST /api/v2/webhooks/" + whID + "/disable":
			dis := whDTO
			dis.Enabled = false
			dis.Status = "disabled"
			writeJSON(w, http.StatusOK, dis)
		case "GET /api/v2/webhooks/" + whID + "/deliveries":
			writeJSON(w, http.StatusOK, WebhookDeliveriesResponse{Deliveries: []WebhookDelivery{{ID: "d1", EventType: "catchall.message.received", EventID: "evt_1", Status: "ok", StatusCode: &http200, Attempt: 1, CreatedAt: "2026-12-12T10:00:00Z"}}})
		case "POST /api/v2/webhooks/" + whID + "/test":
			writeJSON(w, http.StatusOK, TestWebhookResponse{OK: true, StatusCode: &http200, DurationMs: 25})

		// Team, Billing, Stats, Load Test
		case "GET /api/v2/teams":
			writeJSON(w, http.StatusOK, TeamsResponse{ActiveTeams: []TeamWorkspaceSummary{{TenantID: 1, PlanID: "plus", Role: "owner", IsPersonal: true}}})
		case "GET /api/v2/team/members":
			writeJSON(w, http.StatusOK, TeamMembersListResponse{Members: []TeamMember{memDTO}})
		case "POST /api/v2/team/members":
			writeJSON(w, http.StatusCreated, memDTO)
		case "PATCH /api/v2/team/members/" + memID:
			upd := memDTO
			upd.Role = "admin"
			writeJSON(w, http.StatusOK, upd)
		case "DELETE /api/v2/team/members/" + memID:
			w.WriteHeader(http.StatusNoContent)
		case "GET /api/v2/billing/plan":
			tier := "plus"
			writeJSON(w, http.StatusOK, BillingPlanResponse{AccountTier: &tier, WorkspacePlan: "plus", CatchAllProvisioned: true, Limits: BillingPlanLimits{MaxCustomDomains: 100, MaxSeats: 10}})
		case "GET /api/v2/team/stats":
			writeJSON(w, http.StatusOK, TeamStatsResponse{Days: 14, Stats: []DailyStatPoint{{Date: "2026-12-12", ReceivedCount: 42, WebhookDeliveriesOK: 5, WebhookDeliveriesErr: 2}}})
		case "POST /api/v2/domains/" + dom + "/load-test/start":
			writeJSON(w, http.StatusOK, StartLoadTestResponse{SessionID: "s1", TargetPrefix: "lt-1-", TokenHeader: "X-Load-Test-Token", Active: true, Domain: dom, RecipientPrefix: "lt-1-", HeaderToken: "tok", MaxDurationSecs: nil})
		case "GET /api/v2/domains/" + dom + "/load-test/status":
			writeJSON(w, http.StatusOK, LoadTestStatusResponse{Active: true, Domain: dom, TotalMessages: 500, RPS: 9.5})
		case "POST /api/v2/domains/" + dom + "/load-test/stop":
			if r.URL.Query().Get("session_id") != "s1" {
				t.Error("missing session_id on load test stop")
			}
			writeJSON(w, http.StatusOK, StopLoadTestResponse{Stopped: true, FinalStatus: &LoadTestStatusResponse{Active: false, Domain: dom, TotalMessages: 500}})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "unhandled " + key, "request_id": "req-404"})
		}
	}))
	defer srv.Close()

	c := New("td_all_routes", WithBaseURL(srv.URL+"/api/v2"))
	ctx := context.Background()

	// Track 1
	doms, err := c.ListSystemDomains(ctx)
	if err != nil || !reflect.DeepEqual(doms, []string{"mail.td", "second.test"}) {
		t.Fatalf("ListSystemDomains: %v %v", doms, err)
	}
	if tok, err := c.ExchangeToken(ctx, TokenExchangeRequest{Address: "u@mail.td", Password: "pw"}); err != nil || tok.Token != "jwt-1" {
		t.Fatalf("ExchangeToken: %v %v", tok, err)
	}
	if acc, err := c.CreateAccount(ctx, CreateAccountRequest{Address: "u@mail.td", Password: "pw"}); err != nil || acc.ID != "acc-1" || acc.Address != "u@mail.td" || acc.Token != "jwt-created" {
		t.Fatalf("CreateAccount: %+v %v", acc, err)
	}
	if acc, err := c.GetAccount(ctx, "acc-1"); err != nil || acc.ID != "acc-1" || acc.Quota != 1048576 || acc.Used != 128 {
		t.Fatalf("GetAccount: %+v %v", acc, err)
	}
	if page, err := c.ListAccountMessages(ctx, "acc-1", 1); err != nil || page.Page != 1 || len(page.Messages) != 1 || page.Messages[0].ID != "m-1" {
		t.Fatalf("ListAccountMessages: %+v %v", page, err)
	}
	if msg, err := c.GetAccountMessage(ctx, "acc-1", "m-1"); err != nil || msg.ID != "m-1" || msg.Subject != "Hi" || msg.TextBody != "Hello" {
		t.Fatalf("GetAccountMessage: %+v %v", msg, err)
	}
	if err := c.DeleteAccountMessage(ctx, "acc-1", "m-1"); err != nil {
		t.Fatalf("DeleteAccountMessage: %v", err)
	}
	if err := c.DeleteAccount(ctx, "acc-1"); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if _, err := c.GetUserMe(ctx); err != nil {
		t.Fatalf("GetUserMe: %v", err)
	}
	if _, err := c.ListHistoryMailboxes(ctx, 10, "", ""); err != nil {
		t.Fatalf("ListHistoryMailboxes: %v", err)
	}
	if sw, err := c.SwitchHistoryMailbox(ctx, "acc-1"); err != nil || sw.Token != "jwt-switched" {
		t.Fatalf("SwitchHistoryMailbox: %v %v", sw, err)
	}

	// Domains
	if dl, err := c.CatchAll.ListDomains(ctx); err != nil || len(dl.Domains) != 1 || len(dl.Domains[0].DNSRecords) != 2 || dl.Domains[0].DNSRecords[1].Priority == nil || *dl.Domains[0].DNSRecords[1].Priority != 10 {
		t.Fatalf("ListDomains: %v %v", dl, err)
	}
	if d, err := c.CatchAll.CreateDomain(ctx, dom); err != nil || d.Domain != dom {
		t.Fatalf("CreateDomain: %v %v", d, err)
	}
	if d, err := c.CatchAll.GetDomain(ctx, dom); err != nil || d.DomainID != 7 {
		t.Fatalf("GetDomain: %v %v", d, err)
	}
	if v, err := c.CatchAll.VerifyDomain(ctx, dom); err != nil || !v.MXVerified || !v.TXTVerified {
		t.Fatalf("VerifyDomain: %v %v", v, err)
	}
	if sm, err := c.CatchAll.SwitchDomainMode(ctx, dom, "mailbox"); err != nil || sm.Mode != "mailbox" || sm.DeletedMessages == nil || *sm.DeletedMessages != 4 {
		t.Fatalf("SwitchDomainMode: %v %v", sm, err)
	}
	if del, err := c.CatchAll.DeleteDomain(ctx, dom); err != nil || del.DeletedMessages != 12 {
		t.Fatalf("DeleteDomain: %v %v", del, err)
	}

	// Inboxes & Messages
	if _, err := c.CatchAll.ListMessages(ctx, dom, "", nil); err != nil {
		t.Fatalf("ListMessages super: %v", err)
	}
	if _, err := c.CatchAll.WaitForEmail(ctx, dom, "alice", "5s", nil); err != nil {
		t.Fatalf("WaitForEmail: %v", err)
	}
	if m, err := c.CatchAll.GetMessage(ctx, dom, "", msgID, ""); err != nil || m.Subject != "Welcome" {
		t.Fatalf("GetMessage shorthand: %v %v", m, err)
	}
	if m, err := c.CatchAll.GetMessage(ctx, dom, "alice", msgID, "10s"); err != nil || m.ID != msgID {
		t.Fatalf("GetMessage inbox: %v %v", m, err)
	}
	if h, err := c.CatchAll.GetHeaders(ctx, dom, "", msgID); err != nil || h.Headers["x-test"] != "1" {
		t.Fatalf("GetHeaders: %v %v", h, err)
	}
	if l, err := c.CatchAll.GetLinks(ctx, dom, "", msgID); err != nil || len(l.Links) != 1 {
		t.Fatalf("GetLinks: %v %v", l, err)
	}
	if lf, err := c.CatchAll.GetLinksFull(ctx, dom, "", msgID); err != nil || len(lf.Links) != 1 {
		t.Fatalf("GetLinksFull: %v %v", lf, err)
	}
	if sl, err := c.CatchAll.GetSMTPLog(ctx, dom, "", msgID); err != nil || len(sl.SMTPLog) != 1 {
		t.Fatalf("GetSMTPLog: %v %v", sl, err)
	}
	if txt, err := c.CatchAll.GetText(ctx, dom, "", msgID); err != nil || txt != "Hello text" {
		t.Fatalf("GetText: %q %v", txt, err)
	}
	if txt, err := c.CatchAll.GetTextPlain(ctx, dom, "", msgID); err != nil || txt != "Hello plain" {
		t.Fatalf("GetTextPlain: %q %v", txt, err)
	}
	if html, err := c.CatchAll.GetTextHTML(ctx, dom, "", msgID); err != nil || html != "<p>Hello html</p>" {
		t.Fatalf("GetTextHTML: %q %v", html, err)
	}
	if raw, err := c.CatchAll.GetRaw(ctx, dom, "", msgID); err != nil || string(raw) != "From: a@b\r\n\r\nRawEml" {
		t.Fatalf("GetRaw: %q %v", string(raw), err)
	}
	if atts, err := c.CatchAll.ListAttachments(ctx, dom, "", msgID); err != nil || len(atts.Attachments) != 1 {
		t.Fatalf("ListAttachments: %v %v", atts, err)
	}
	if attBytes, err := c.CatchAll.DownloadAttachment(ctx, dom, "", msgID, "att-0"); err != nil || string(attBytes) != "%PDF" {
		t.Fatalf("DownloadAttachment: %q %v", string(attBytes), err)
	}
	if d, err := c.CatchAll.DeleteMessage(ctx, dom, "", msgID); err != nil || d.Count != 1 {
		t.Fatalf("DeleteMessage: %v %v", d, err)
	}
	if d, err := c.CatchAll.DeleteInbox(ctx, dom, "alice"); err != nil || d.Count != 3 {
		t.Fatalf("DeleteInbox: %v %v", d, err)
	}
	if d, err := c.CatchAll.DeleteAllInboxes(ctx, dom); err != nil || d.Count != 10 {
		t.Fatalf("DeleteAllInboxes: %v %v", d, err)
	}

	// Rules
	if rules, err := c.CatchAll.ListRules(ctx, dom); err != nil || len(rules) != 1 {
		t.Fatalf("ListRules: %v %v", rules, err)
	}
	if r, err := c.CatchAll.GetRule(ctx, dom, ruleID); err != nil || r.ID != ruleID {
		t.Fatalf("GetRule: %v %v", r, err)
	}
	if r, err := c.CatchAll.CreateRule(ctx, dom, CreateRuleRequest{Name: "Tag OTP", MatchType: "ALL", Actions: []RuleAction{{Action: "TAG"}}}); err != nil || r.ID != ruleID {
		t.Fatalf("CreateRule: %v %v", r, err)
	}
	prio := 5
	if r, err := c.CatchAll.UpdateRule(ctx, dom, ruleID, UpdateRuleRequest{Priority: &prio}); err != nil || r.Priority != 5 {
		t.Fatalf("UpdateRule: %v %v", r, err)
	}
	if r, err := c.CatchAll.EnableRule(ctx, dom, ruleID); err != nil || !r.Enabled {
		t.Fatalf("EnableRule: %v %v", r, err)
	}
	if r, err := c.CatchAll.DisableRule(ctx, dom, ruleID); err != nil || r.Enabled {
		t.Fatalf("DisableRule: %v %v", r, err)
	}
	if delivs, err := c.CatchAll.ListRuleDeliveries(ctx, dom, ruleID); err != nil || len(delivs) != 1 {
		t.Fatalf("ListRuleDeliveries: %v %v", delivs, err)
	}
	if err := c.CatchAll.DeleteRule(ctx, dom, ruleID); err != nil {
		t.Fatalf("DeleteRule: %v", err)
	}

	// Inbound Endpoints
	if eps, err := c.CatchAll.ListInboundEndpoints(ctx); err != nil || len(eps) != 1 {
		t.Fatalf("ListInboundEndpoints: %v %v", eps, err)
	}
	if ep, err := c.CatchAll.GetInboundEndpoint(ctx, epID); err != nil || ep.HMACProvider != "generic" {
		t.Fatalf("GetInboundEndpoint: %v %v", ep, err)
	}
	if epSec, err := c.CatchAll.CreateInboundEndpoint(ctx, CreateInboundEndpointRequest{DomainID: 7, HMACProvider: "generic", SigningSecret: "whsec_byo_go_12345"}); err != nil || epSec.SigningSecret == nil || *epSec.SigningSecret != "whsec_byo_go_12345" {
		t.Fatalf("CreateInboundEndpoint: %v %v", epSec, err)
	}
	if epSec, err := c.CatchAll.RotateInboundEndpoint(ctx, epID); err != nil || epSec.SigningSecret == nil || *epSec.SigningSecret != "whsec_2" {
		t.Fatalf("RotateInboundEndpoint: %v %v", epSec, err)
	}
	if epSec, err := c.CatchAll.RotateInboundEndpoint(ctx, epID, RotateInboundSecretRequest{SigningSecret: "whsec_rot_go_67890"}); err != nil || epSec.SigningSecret == nil || *epSec.SigningSecret != "whsec_rot_go_67890" {
		t.Fatalf("RotateInboundEndpoint(custom): %v %v", epSec, err)
	}
	if err := c.CatchAll.DeleteInboundEndpoint(ctx, epID); err != nil {
		t.Fatalf("DeleteInboundEndpoint: %v", err)
	}

	// Unified Tokens (`c.Tokens` + compat `c.CatchAll.*Tokens`)
	if toks, err := c.Tokens.List(ctx); err != nil || len(toks) != 1 || toks[0].AccessMode != "catchall_scoped" {
		t.Fatalf("Tokens.List: %v %v", toks, err)
	}
	if tok, err := c.Tokens.Get(ctx, tokID); err != nil || tok.Scope != "admin" {
		t.Fatalf("Tokens.Get: %v %v", tok, err)
	}
	if created, err := c.Tokens.Create(ctx, CreateTokenRequest{Name: "CI", AccessMode: "catchall_scoped"}); err != nil || created.Token != "td_created" {
		t.Fatalf("Tokens.Create: %v %v", created, err)
	}
	if err := c.Tokens.Delete(ctx, tokID); err != nil {
		t.Fatalf("Tokens.Delete: %v", err)
	}
	if toks, err := c.CatchAll.ListTokens(ctx); err != nil || len(toks) != 1 {
		t.Fatalf("CatchAll.ListTokens: %v %v", toks, err)
	}

	// Unified Outbound Webhooks (`c.Webhooks`)
	if whList, err := c.Webhooks.List(ctx); err != nil || len(whList.Webhooks) != 1 || whList.CatchAllLimit != 50 {
		t.Fatalf("Webhooks.List: %v %v", whList, err)
	}
	if wh, err := c.Webhooks.Get(ctx, whID); err != nil || wh.ID != whID {
		t.Fatalf("Webhooks.Get: %v %v", wh, err)
	}
	if whSec, err := c.Webhooks.Create(ctx, CreateWebhookRequest{Scope: "catchall", URL: "https://hooks.example.com/events"}); err != nil || whSec.SigningSecret == nil || *whSec.SigningSecret != "whsec_1" {
		t.Fatalf("Webhooks.Create: %v %v", whSec, err)
	}
	newName := "CI Hook Updated"
	if wh, err := c.Webhooks.Update(ctx, whID, UpdateWebhookRequest{Name: &newName}); err != nil || wh.Name != "CI Hook Updated" {
		t.Fatalf("Webhooks.Update: %v %v", wh, err)
	}
	if whSec, err := c.Webhooks.Rotate(ctx, whID); err != nil || whSec.SigningSecret == nil || *whSec.SigningSecret != "whsec_2" {
		t.Fatalf("Webhooks.Rotate: %v %v", whSec, err)
	}
	if wh, err := c.Webhooks.Disable(ctx, whID); err != nil || wh.Enabled {
		t.Fatalf("Webhooks.Disable: %v %v", wh, err)
	}
	if wh, err := c.Webhooks.Enable(ctx, whID); err != nil || !wh.Enabled {
		t.Fatalf("Webhooks.Enable: %v %v", wh, err)
	}
	if delivs, err := c.Webhooks.ListDeliveries(ctx, whID); err != nil || len(delivs) != 1 {
		t.Fatalf("Webhooks.ListDeliveries: %v %v", delivs, err)
	}
	if tr, err := c.Webhooks.Test(ctx, whID); err != nil || !tr.OK {
		t.Fatalf("Webhooks.Test: %v %v", tr, err)
	}
	if err := c.Webhooks.Delete(ctx, whID); err != nil {
		t.Fatalf("Webhooks.Delete: %v", err)
	}

	// Teams, Billing, Stats, Load Test
	if teams, err := c.CatchAll.ListTeams(ctx); err != nil || len(teams.ActiveTeams) != 1 {
		t.Fatalf("ListTeams: %v %v", teams, err)
	}
	if members, err := c.CatchAll.ListMembers(ctx); err != nil || len(members) != 1 {
		t.Fatalf("ListMembers: %v %v", members, err)
	}
	if mem, err := c.CatchAll.InviteMember(ctx, "qa@example.com", "member"); err != nil || mem.Status != "pending" {
		t.Fatalf("InviteMember: %v %v", mem, err)
	}
	if mem, err := c.CatchAll.UpdateMemberRole(ctx, memID, "admin"); err != nil || mem.Role != "admin" {
		t.Fatalf("UpdateMemberRole: %v %v", mem, err)
	}
	if err := c.CatchAll.RemoveMember(ctx, memID); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	if plan, err := c.CatchAll.GetBillingPlan(ctx); err != nil || plan.WorkspacePlan != "plus" {
		t.Fatalf("GetBillingPlan: %v %v", plan, err)
	}
	if stats, err := c.CatchAll.GetTeamStats(ctx, 14); err != nil || stats.Days != 14 || len(stats.Stats) != 1 || stats.Stats[0].WebhookDeliveriesErr != 2 {
		t.Fatalf("GetTeamStats: %v %v", stats, err)
	}
	if lt, err := c.CatchAll.StartLoadTest(ctx, dom, 15); err != nil || lt.TargetPrefix != "lt-1-" {
		t.Fatalf("StartLoadTest: %v %v", lt, err)
	}
	if st, err := c.CatchAll.GetLoadTestStatus(ctx, dom); err != nil || st.TotalMessages != 500 {
		t.Fatalf("GetLoadTestStatus: %v %v", st, err)
	}
	if stop, err := c.CatchAll.StopLoadTestSession(ctx, dom, "s1"); err != nil || !stop.Stopped {
		t.Fatalf("StopLoadTest: %v %v", stop, err)
	}
}

func TestConcurrentClientCallsRaceSafe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, DomainListResponse{Domains: []Domain{}, MaxCustomDomains: 100})
	}))
	defer srv.Close()

	c := New("td_race", WithBaseURL(srv.URL+"/api/v2"))
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.CatchAll.ListDomains(context.Background())
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent request failed: %v", err)
	}
}

func TestExplicitExclusionsNoTOTPOrPublicOrActivate(t *testing.T) {
	forbidden := []string{"totp", "2fa", "public", "activate"}
	types := []reflect.Type{
		reflect.TypeOf((*Client)(nil)),
		reflect.TypeOf((*CatchAllService)(nil)),
		reflect.TypeOf((*TokensService)(nil)),
		reflect.TypeOf((*WebhooksService)(nil)),
		reflect.TypeOf((*MessageIterator)(nil)),
	}
	for _, typ := range types {
		for i := 0; i < typ.NumMethod(); i++ {
			name := typ.Method(i).Name
			lower := strings.ToLower(name)
			for _, bad := range forbidden {
				if strings.Contains(lower, bad) {
					t.Fatalf("forbidden method %q found on %s", name, typ)
				}
			}
		}
	}
	if _, ok := reflect.TypeOf((*Client)(nil)).MethodByName("GetHistory"); ok {
		t.Fatalf("phantom GetHistory method must not exist on *Client")
	}
}

func TestNormalizeAPIV2BaseURL(t *testing.T) {
	cases := []struct {
		raw      string
		expected string
	}{
		{"", "https://api.mail.td/api/v2"},
		{"https://api.mail.td", "https://api.mail.td/api/v2"},
		{"https://api.mail.td/", "https://api.mail.td/api/v2"},
		{"https://api.mail.td/api", "https://api.mail.td/api/v2"},
		{"https://api.mail.td/api/", "https://api.mail.td/api/v2"},
		{"https://api.mail.td/api/v2", "https://api.mail.td/api/v2"},
		{"https://api.mail.td/api/v2/", "https://api.mail.td/api/v2"},
		{"https://api.mail.td/api/v2/api/v2", "https://api.mail.td/api/v2"},
		{"https://api.mail.td/api/v2/api/v2/", "https://api.mail.td/api/v2"},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080/api/v2"},
		{"http://127.0.0.1:8080/proxy", "http://127.0.0.1:8080/proxy/api/v2"},
		{"http://127.0.0.1:8080/proxy/api", "http://127.0.0.1:8080/proxy/api/v2"},
	}
	for _, tc := range cases {
		if got := normalizeAPIV2BaseURL(tc.raw); got != tc.expected {
			t.Fatalf("normalizeAPIV2BaseURL(%q) = %q, want %q", tc.raw, got, tc.expected)
		}
		c := New("td_norm", WithBaseURL(tc.raw))
		if c.BaseURL() != tc.expected {
			t.Fatalf("New(..., WithBaseURL(%q)).BaseURL() = %q, want %q", tc.raw, c.BaseURL(), tc.expected)
		}
	}
}

func TestLongPollWaitTimeoutDoesNotRaceHTTPClientTimeout(t *testing.T) {
	if got := parseWaitDuration("60s"); got != 60*time.Second {
		t.Fatalf("parseWaitDuration(60s) = %v, want 60s", got)
	}
	if got := parseWaitDuration("60"); got != 60*time.Second {
		t.Fatalf("parseWaitDuration(60) = %v, want 60s", got)
	}
	if got := parseWaitDuration("1m"); got != time.Minute {
		t.Fatalf("parseWaitDuration(1m) = %v, want 1m", got)
	}
	if got := parseWaitDuration("500ms"); got != 500*time.Millisecond {
		t.Fatalf("parseWaitDuration(500ms) = %v, want 500ms", got)
	}
	if got := parseWaitDuration("invalid"); got != 0 {
		t.Fatalf("parseWaitDuration(invalid) = %v, want 0", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		writeJSON(w, http.StatusOK, InboxListResponse{
			Domain: "qa.example.com",
			To:     "alice",
			Msgs:   []MessageSummary{},
		})
	}))
	defer srv.Close()

	// Set a short defaultTimeout (60ms) while server responds after 150ms.
	c := New("td_wait", WithBaseURL(srv.URL), WithTimeout(60*time.Millisecond))
	if c.httpClient.Timeout != 0 {
		t.Fatalf("expected internal httpClient.Timeout to be 0, got %v", c.httpClient.Timeout)
	}

	// Normal request without Wait must time out at defaultTimeout (60ms).
	if _, err := c.CatchAll.ListMessages(context.Background(), "qa.example.com", "alice", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected normal request to hit defaultTimeout, got %v", err)
	}

	// WaitForEmail extends effective timeout to max(defaultTimeout, wait + 10s) and succeeds.
	if res, err := c.CatchAll.WaitForEmail(context.Background(), "qa.example.com", "alice", "1s", nil); err != nil || res.To != "alice" {
		t.Fatalf("WaitForEmail should succeed beyond defaultTimeout, got res=%v err=%v", res, err)
	}

	// Direct ListMessages with Wait also extends effective timeout and succeeds.
	if res, err := c.CatchAll.ListMessages(context.Background(), "qa.example.com", "alice", &InboxListOptions{Wait: "1s"}); err != nil || res.To != "alice" {
		t.Fatalf("ListMessages with Wait should succeed beyond defaultTimeout, got res=%v err=%v", res, err)
	}
}

func TestUpdateWebhookRequestNullableDomainID(t *testing.T) {
	var bodies []map[string]any
	var rawBodies []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rawBodies = append(rawBodies, string(raw))
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		bodies = append(bodies, m)
		writeJSON(w, http.StatusOK, UnifiedWebhook{
			ID:        "wh-1",
			Scope:     "catchall",
			Kind:      "http",
			Name:      "Hook",
			URL:       "https://hooks.example.com/events",
			Events:    []string{"catchall.message.received"},
			Enabled:   true,
			Status:    "active",
			CreatedAt: "2026-12-12T00:00:00Z",
			UpdatedAt: "2026-12-12T00:00:00Z",
		})
	}))
	defer srv.Close()

	c := New("td_wh", WithBaseURL(srv.URL))
	ctx := context.Background()

	// 1. Omitted DomainID -> absent from JSON body
	renamed := "Renamed"
	if _, err := c.Webhooks.Update(ctx, "wh-1", UpdateWebhookRequest{Name: &renamed}); err != nil {
		t.Fatalf("Update omitted domain_id failed: %v", err)
	}
	// 2. NullableInt64Null() -> explicit `"domain_id":null`
	if _, err := c.Webhooks.Update(ctx, "wh-1", UpdateWebhookRequest{DomainID: NullableInt64Null()}); err != nil {
		t.Fatalf("Update clear domain_id failed: %v", err)
	}
	// 3. NullableInt64Value(7) -> explicit `"domain_id":7`
	if _, err := c.Webhooks.Update(ctx, "wh-1", UpdateWebhookRequest{DomainID: NullableInt64Value(7)}); err != nil {
		t.Fatalf("Update set domain_id failed: %v", err)
	}

	if _, hasDomainID := bodies[0]["domain_id"]; hasDomainID {
		t.Fatalf("expected domain_id omitted in req 0, got %s", rawBodies[0])
	}
	val1, hasDomainID1 := bodies[1]["domain_id"]
	if !hasDomainID1 || val1 != nil {
		t.Fatalf("expected explicit domain_id:null in req 1, got %s", rawBodies[1])
	}
	if val2, ok := bodies[2]["domain_id"].(float64); !ok || val2 != 7 {
		t.Fatalf("expected domain_id:7 in req 2, got %s", rawBodies[2])
	}
}

func TestTrack1ListAccountMessagesSendsOnlyPage(t *testing.T) {
	var seenQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.RawQuery
		writeJSON(w, http.StatusOK, map[string]any{"messages": []any{}, "page": 2})
	}))
	defer srv.Close()

	c := New("td_t1", WithBaseURL(srv.URL))
	if _, err := c.ListAccountMessages(context.Background(), "acc-1", 2); err != nil {
		t.Fatalf("ListAccountMessages failed: %v", err)
	}
	if seenQuery != "page=2" {
		t.Fatalf("expected query 'page=2' (no limit), got %q", seenQuery)
	}
}

func TestMailboxesQuickStartTypedStructs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v2/accounts":
			writeJSON(w, http.StatusCreated, map[string]any{
				"id":      "0195a8f2-0000-7000-8000-000000000001",
				"address": "inbox-1@qabq.com",
				"token":   "eyJhbGciOiJIUzI1NiJ9.test",
			})
		case "GET /api/v2/accounts/0195a8f2-0000-7000-8000-000000000001/messages":
			writeJSON(w, http.StatusOK, map[string]any{
				"page": 1,
				"messages": []map[string]any{
					{
						"id":           "0195a8f2-0000-7000-8000-000000000099",
						"sender":       "billing@example.com",
						"from":         "Billing <billing@example.com>",
						"subject":      "Verify your email",
						"preview_text": "Click to verify",
						"size":         2048,
						"is_read":      false,
						"created_at":   "2026-12-16T05:00:00Z",
					},
					{
						"id":           "0195a8f2-0000-7000-8000-000000000100",
						"sender":       "anon@example.com",
						"from":         nil,
						"subject":      nil,
						"preview_text": nil,
						"size":         128,
						"is_read":      true,
						"created_at":   "2026-12-16T04:00:00Z",
					},
				},
			})
		case "GET /api/v2/accounts/0195a8f2-0000-7000-8000-000000000001/messages/0195a8f2-0000-7000-8000-000000000099":
			writeJSON(w, http.StatusOK, map[string]any{
				"id":         "0195a8f2-0000-7000-8000-000000000099",
				"sender":     "billing@example.com",
				"from":       "Billing <billing@example.com>",
				"subject":    "Verify your email",
				"address":    "inbox-1@qabq.com",
				"size":       2048,
				"created_at": "2026-12-16T05:00:00Z",
				"text_body":  "Your verification code is 123456.",
				"html_body":  "<p>Your verification code is <b>123456</b>.</p>",
				"attachments": []map[string]any{
					{
						"index":        0,
						"filename":     "invoice.pdf",
						"size":         512,
						"content_type": "application/pdf",
					},
				},
			})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "not found"})
		}
	}))
	defer srv.Close()

	client := New("td_quickstart", WithBaseURL(srv.URL))
	ctx := context.Background()

	// Matches the Go Mailboxes Quick Start in api-page.component.ts verbatim.
	account, err := client.CreateAccount(ctx, CreateAccountRequest{
		Address:  "inbox-1@qabq.com",
		Password: "use-a-long-password",
	})
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	accountID := account.ID
	if accountID != "0195a8f2-0000-7000-8000-000000000001" || account.Address != "inbox-1@qabq.com" || account.Token == "" {
		t.Fatalf("unexpected account: %+v", account)
	}

	page, err := client.ListAccountMessages(ctx, accountID, 1)
	if err != nil {
		t.Fatalf("ListAccountMessages failed: %v", err)
	}
	if page.Page != 1 || len(page.Messages) != 2 {
		t.Fatalf("unexpected page: %+v", page)
	}
	// Nullable JSON fields decode cleanly to empty strings without error.
	if page.Messages[1].Subject != "" || !page.Messages[1].IsRead {
		t.Fatalf("unexpected nullable message summary: %+v", page.Messages[1])
	}
	messageID := page.Messages[0].ID

	msg, err := client.GetAccountMessage(ctx, accountID, messageID)
	if err != nil {
		t.Fatalf("GetAccountMessage failed: %v", err)
	}
	if msg.ID != messageID || msg.Subject != "Verify your email" || msg.TextBody != "Your verification code is 123456." || msg.HTMLBody != "<p>Your verification code is <b>123456</b>.</p>" {
		t.Fatalf("unexpected message detail: %+v", msg)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].Filename != "invoice.pdf" || msg.Attachments[0].Size != 512 {
		t.Fatalf("unexpected attachments: %+v", msg.Attachments)
	}
}

func TestPrivateSSE(t *testing.T) {
	var connections atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer td_test" || r.Header.Get("X-Tenant-Id") != "9" || r.URL.Query().Has("token") {
			t.Error("bad credentials")
		}
		if r.URL.Path == "/api/v2/domains/private/inboxes/qa" {
			if r.URL.Query().Get("limit") != "50" {
				t.Error("expected bounded backfill")
			}
			writeJSON(w, 200, InboxListResponse{Msgs: []MessageSummary{{ID: "2", From: "bob"}, {ID: "1"}}})
			return
		}
		if r.URL.Path != "/api/v2/domains/private/stream/qa" || r.Header.Get("Accept") != "text/event-stream" {
			t.Error("bad stream request")
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		if connections.Add(1) == 1 {
			io.WriteString(w, ": keepalive\r\n\r\nevent: message\r\ndata: {\"id\":\"1\",\r\ndata: \"sender\":\"a\"}\r\n\r\nevent: reconnect\ndata: {\"retry_ms\":9}\n\n")
		} else {
			io.WriteString(w, "data: {\"id\":\"2\"}\n\nevent: error\ndata: {\"error\":\"slow_consumer\"}\n\n")
		}
	}))
	defer srv.Close()
	var delays []time.Duration
	c := New("td_test", WithTenantID(9), WithBaseURL(srv.URL), WithSleepFunc(func(_ context.Context, d time.Duration) error { delays = append(delays, d); return nil }))
	var ids []string
	err := c.CatchAll.StreamMessages(context.Background(), "private", "qa", StreamOptions{Backfill: true}, func(m StreamMessage) error { ids = append(ids, m.ID+m.Sender); return nil })
	if e, ok := AsAPIError(err); !ok || e.Code != "slow_consumer" || !reflect.DeepEqual(ids, []string{"1a", "2bob"}) || !reflect.DeepEqual(delays, []time.Duration{9 * time.Millisecond}) {
		t.Fatalf("got %v %v %v", ids, delays, err)
	}
}

func TestStreamEOFAndCancel(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.HasSuffix(r.URL.Path, "/idle") {
			io.WriteString(w, "data: {\"id\":\"1\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	c := New("td", WithBaseURL(srv.URL), WithMaxRetries(1), WithSleepFunc(func(context.Context, time.Duration) error { return nil }))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	emit := func(StreamMessage) error { cancel(); return nil }
	if err := c.CatchAll.StreamMessages(ctx, "private", "", StreamOptions{}, emit); !errors.Is(err, io.ErrUnexpectedEOF) || calls.Load() != 2 {
		t.Fatal(err, calls.Load())
	}
	if err := c.CatchAll.StreamMessages(ctx, "private", "idle", StreamOptions{}, emit); !errors.Is(err, context.Canceled) || calls.Load() != 3 {
		t.Fatal(err, calls.Load())
	}
}

func TestMailboxMethodsAndScopedToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + strings.TrimPrefix(r.URL.EscapedPath(), "/api/v2") {
		case "GET /user/accounts":
			if r.URL.Query().Get("cursor") != "a+b" {
				t.Error("cursor")
			}
			io.WriteString(w, `{"accounts":[{"id":"a"}],"next_cursor":"c"}`)
		case "GET /accounts/a/messages":
			io.WriteString(w, `{"messages":[{"id":"m","sender":"Alice","subject":"Test One"}]}`)
		case "GET /accounts/a/messages/m%2Fx/source", "GET /accounts/a/messages/m/attachments/0":
			w.Write([]byte{255, 0})
		case "PUT /accounts/a/messages/m/read", "DELETE /accounts/a/messages":
			w.WriteHeader(204)
		case "POST /tokens":
			var req CreateTokenRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Scope != "write" || req.AccessMode != "catchall_scoped" {
				t.Error("bad scope")
			}
			io.WriteString(w, `{"token":"td_new"}`)
		case "POST /domains/d/inboxes/x":
			io.WriteString(w, `{"status":"dropped","dropped":true,"domain":"d","to":"x"}`)
		default:
			t.Error(r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := New("td", WithBaseURL(srv.URL))
	ctx := context.Background()
	if page, err := c.ListUserAccounts(ctx, "a+b", ""); err != nil || page.NextCursor != "c" || page.Accounts[0].ID != "a" {
		t.Fatal(page, err)
	}
	if b, err := c.GetAccountMessageSource(ctx, "a", "m/x"); err != nil || string(b) != "\xff\x00" {
		t.Fatal(b, err)
	}
	if b, err := c.DownloadAccountAttachment(ctx, "a", "m", 0); err != nil || string(b) != "\xff\x00" {
		t.Fatal(b, err)
	}
	if err := c.MarkAccountMessageRead(ctx, "a", "m"); err != nil {
		t.Fatal(err)
	}
	if err := c.ClearAccountMessages(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if msg, err := c.WaitForAccountEmail(ctx, "a", AccountWaitOptions{Subject: "one", Sender: "ALI"}); err != nil || msg.ID != "m" {
		t.Fatal(msg, err)
	}
	if msg, err := c.WaitForAccountEmail(ctx, "a", AccountWaitOptions{Subject: "none", Timeout: 20 * time.Millisecond}); err != nil || msg != nil {
		t.Fatal(msg, err)
	}
	if _, err := c.Tokens.Create(ctx, CreateTokenRequest{Name: "ci", AccessMode: "personal_full", Scope: "read"}); err == nil {
		t.Error("accepted personal scope")
	}
	if _, err := c.CatchAll.CreateToken(ctx, CreateTokenRequest{Name: "ci", AccessMode: "catchall_scoped", Scope: "write"}); err != nil {
		t.Fatal(err)
	}
	drop, err := c.CatchAll.InjectEmail(ctx, "d", "x", "raw")
	if err != nil || !drop.Dropped || drop.Status != "dropped" || drop.Domain != "d" || drop.To != "x" || drop.ID != "" {
		t.Fatal(drop, err)
	}
	raw, _ := json.Marshal(drop)
	if strings.Contains(string(raw), "\"id\"") {
		t.Error(string(raw))
	}
}

func TestStreamHTTPError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			writeJSON(w, 429, map[string]string{"error": "busy"})
			return
		}
		writeJSON(w, 403, map[string]string{"error": "insufficient_scope"})
	}))
	defer srv.Close()
	var delays []time.Duration
	c := New("td", WithBaseURL(srv.URL), WithSleepFunc(func(_ context.Context, d time.Duration) error { delays = append(delays, d); return nil }))
	err := c.CatchAll.StreamMessages(context.Background(), "private", "", StreamOptions{}, func(StreamMessage) error { return nil })
	if e, ok := AsAPIError(err); !ok || e.Code != "insufficient_scope" || calls.Load() != 2 || !reflect.DeepEqual(delays, []time.Duration{time.Second}) {
		t.Fatal(err, delays)
	}
}

func TestListAvailableDomains(t *testing.T) {
	var meCalls, userDomainCalls int
	var sysAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/v2/system-domains":
			sysAuth = auth
			if auth == "Bearer td_pro_active" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"domains": []map[string]any{
						{"id": "sys-1", "domain": "dbker.com", "pro_only": true},
					},
				})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"domains": []map[string]any{
						{"id": "sys-2", "domain": "qabq.com", "default": true},
					},
				})
			}
		case "/api/v2/user/me":
			meCalls++
			switch auth {
			case "Bearer td_pro_active":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "active", "downgraded": false})
			case "Bearer td_pro_downgraded":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "active", "downgraded": true})
			case "Bearer td_free_pending":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "pending", "downgraded": false})
			default:
				http.Error(w, `{"error":"registration_required"}`, http.StatusForbidden)
			}
		case "/api/v2/user/domains":
			userDomainCalls++
			if auth == "Bearer td_pro_active" || auth == "Bearer td_pro_downgraded" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"domains": []map[string]any{
						{"id": "c-1", "domain": "myco.com", "verify_status": "verified"},
						{"id": "c-2", "domain": "pending.com", "verify_status": "pending"},
						{"id": "c-3", "domain": "dbker.com", "verify_status": "verified"}, // duplicate
					},
				})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"domains": []any{}})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Unauthenticated: only system domain, 0 /api/v2/user/* calls
	doms, err := New("", WithBaseURL(srv.URL)).ListAvailableDomains(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(doms) != 1 || doms[0].Domain != "qabq.com" || meCalls != 0 || userDomainCalls != 0 {
		t.Fatalf("unexpected unauth domains=%+v meCalls=%d userDomainCalls=%d", doms, meCalls, userDomainCalls)
	}

	// 2. Mailbox JWT (non-td_): 0 /api/v2/user/* calls
	doms, err = New("eyJhbGciOiJIUzI1NiJ9.payload.sig", WithBaseURL(srv.URL)).ListAvailableDomains(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(doms) != 1 || meCalls != 0 || userDomainCalls != 0 {
		t.Fatalf("mailbox JWT should not call /api/v2/user/*; meCalls=%d userDomainCalls=%d", meCalls, userDomainCalls)
	}

	// 3. Active Pro token: sends auth to /api/v2/system-domains AND merges verified custom domains (deduped)
	doms, err = New("td_pro_active", WithBaseURL(srv.URL)).ListAvailableDomains(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sysAuth != "Bearer td_pro_active" {
		t.Fatalf("expected Bearer td_pro_active, got %q", sysAuth)
	}
	if len(doms) != 2 || doms[0].Domain != "dbker.com" || !doms[0].ProOnly || doms[1].Domain != "myco.com" || !doms[1].Custom {
		t.Fatalf("unexpected pro domains=%+v", doms)
	}
	if userDomainCalls != 1 {
		t.Fatalf("expected 1 /api/v2/user/domains call for active Pro, got %d", userDomainCalls)
	}

	// 4. Downgraded former-Pro token: must NOT advertise unusable legacy custom domains
	doms, err = New("td_pro_downgraded", WithBaseURL(srv.URL)).ListAvailableDomains(context.Background())
	if err != nil {
		t.Fatalf("unexpected error for downgraded user: %v", err)
	}
	if len(doms) != 1 || doms[0].Domain != "qabq.com" {
		t.Fatalf("downgraded user should only see system domain, got %+v", doms)
	}
	if userDomainCalls != 1 {
		t.Fatalf("downgraded user should not call /api/v2/user/domains, got %d", userDomainCalls)
	}

	// 5. Free user token (status=pending): only system domain, no /api/v2/user/domains call
	doms, err = New("td_free_pending", WithBaseURL(srv.URL)).ListAvailableDomains(context.Background())
	if err != nil {
		t.Fatalf("unexpected error for free user: %v", err)
	}
	if len(doms) != 1 || doms[0].Domain != "qabq.com" || userDomainCalls != 1 {
		t.Fatalf("unexpected free domains=%+v userDomainCalls=%d", doms, userDomainCalls)
	}
}

func TestSystemDomainsRejectsMalformedResponses(t *testing.T) {
	for _, bad := range []string{`{"domains":["incorrect.test"]}`, `[{"domain":"incorrect.test"}]`, `{"domains":[{"id":"d"}]}`, `{}`} {
		t.Run(bad, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, bad) }))
			defer srv.Close()
			if _, err := New("", WithBaseURL(srv.URL)).ListSystemDomains(context.Background()); err == nil {
				t.Fatal("accepted invalid domain response")
			}
		})
	}
}

func TestAvailableDomainsFailsOnInvalidPersonalResponse(t *testing.T) {
	for _, body := range []string{`{}`, `{"domains":[{"verify_status":"verified"}]}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/system-domains":
				_, _ = io.WriteString(w, `{"domains":[{"domain":"system.test"}]}`)
			case "/api/v2/user/me":
				_, _ = io.WriteString(w, `{"status":"active","downgraded":false}`)
			case "/api/v2/user/domains":
				_, _ = io.WriteString(w, body)
			default:
				http.NotFound(w, r)
			}
		}))
		domains, err := New("td_owner", WithBaseURL(srv.URL)).ListAvailableDomains(context.Background())
		srv.Close()
		if err == nil || domains != nil {
			t.Errorf("expected invalid personal domain response to fail: %s", body)
		}
	}
}

func TestNoReplayOnMutation(t *testing.T) {
	for _, status := range []int{429, 503} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			writeJSON(w, status, map[string]string{"error": "busy"})
		}))
		c := New("td_demo", WithBaseURL(srv.URL), WithSleepFunc(func(context.Context, time.Duration) error { return nil }))
		check := func(err error) {
			t.Helper()
			if n := calls.Swap(0); err == nil || n != 1 {
				t.Errorf("status %d: expected exactly one failed request, got %d: %v", status, n, err)
			}
		}
		ctx := context.Background()
		_, err := c.CatchAll.InjectEmail(ctx, "qa.test", "inbox", "Subject: hello\r\n\r\n")
		check(err)
		_, err = c.CatchAll.DeleteMessage(ctx, "qa.test", "inbox", "id")
		check(err)
		_, err = c.CatchAll.GetMessage(ctx, "qa.test", "inbox", "id", "0s")
		check(err)
		_, err = c.CatchAll.ListMessages(ctx, "qa.test", "inbox", &InboxListOptions{Delete: "5m"})
		check(err)
		srv.Close()
	}
}

func TestDownloadWithMetadataThroughGateway(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/gateway/domains/qa.test/messages/m/attachments/a" {
			t.Error(r.URL.Path)
		}
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''caf%C3%A9.bin")
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte{255, 0})
	}))
	defer srv.Close()
	c := New("td_demo", WithExactBaseURL(srv.URL+"/gateway/"))
	data, name, kind, err := c.CatchAll.DownloadAttachmentWithMetadata(context.Background(), "qa.test", "", "m", "a")
	if err != nil || calls.Load() != 1 || name != "café.bin" || kind != "application/octet-stream" || string(data) != "\xff\x00" {
		t.Fatalf("unexpected attachment: %q %q %x %v", name, kind, data, err)
	}
}
