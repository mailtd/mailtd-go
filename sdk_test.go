package mailtd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSDKV21(t *testing.T) {
	type recordedCall struct {
		method string
		path   string
		auth   string
		body   map[string]any
	}
	var calls []recordedCall

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		calls = append(calls, recordedCall{
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
			body:   body,
		})
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == "GET" && r.URL.Path == "/api/domains":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"domains": []map[string]any{
					{"id": "d-1", "domain": "dbker.com", "default": false, "sort_order": 0, "pro_only": true},
				},
			})
		case r.Method == "POST" && r.URL.Path == "/api/accounts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      "acc-1",
				"address": body["address"],
				"token":   "jwt-tok",
			})
		case r.Method == "GET" && r.URL.Path == "/api/accounts/acc-1/messages/msg-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          "msg-1",
				"sender":      "noreply@github.com",
				"from":        "GitHub <noreply@github.com>",
				"subject":     "Verify",
				"address":     "alice@dbker.com",
				"size":        256,
				"created_at":  "2026-12-11T00:00:00Z",
				"text_body":   "Hi",
				"attachments": []any{},
				"auth_results": map[string]any{
					"spf":         "pass",
					"dkim":        "pass",
					"dmarc":       "pass",
					"dkim_domain": "github.com",
					"from_domain": "github.com",
				},
			})
		case r.Method == "GET" && r.URL.Path == "/api/accounts/acc-1/messages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{
					{
						"id":         "msg-1",
						"sender":     "noreply@github.com",
						"subject":    "Verify",
						"created_at": "2026-12-11T00:00:00Z",
						"auth_results": map[string]any{
							"spf":   "pass",
							"dkim":  "fail",
							"dmarc": "pass",
						},
					},
				},
				"page": 1,
			})
		case r.Method == "GET" && r.URL.Path == "/api/user/mail-auth":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"verify_enabled": true,
				"reject_spoofed": false,
			})
		case r.Method == "PUT" && r.URL.Path == "/api/user/mail-auth":
			_ = json.NewEncoder(w).Encode(body)
		case r.Method == "GET" && r.URL.Path == "/api/user/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                       "u-1",
				"email":                    "pro@example.com",
				"plan":                     "pro",
				"role":                     "user",
				"status":                   "active",
				"max_domains":              100,
				"ops_used":                 5,
				"ops_limit":                100000,
				"domain_count":             1,
				"created_at":               "2026-12-01T00:00:00Z",
				"downgraded":               false,
				"mail_auth_verify":         true,
				"mail_auth_reject_spoofed": false,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	c := NewClient("td_pro_tok", WithBaseURL(srv.URL))

	// 1. Bare username + explicit password draws domain and derives locally
	pw := "secret123"
	res, err := c.Accounts.Create(ctx, "alice", &CreateOptions{Password: &pw})
	if err != nil {
		t.Fatalf("Create bare username failed: %v", err)
	}
	if res.Address != "alice@dbker.com" || res.Password != "" {
		t.Fatalf("unexpected res: %+v", res)
	}
	if len(calls) != 2 || calls[0].path != "/api/domains" || calls[0].auth != "Bearer td_pro_tok" {
		t.Fatalf("unexpected calls: %+v", calls)
	}
	if calls[1].body["auth_key"] != DeriveAuthKey("alice@dbker.com", pw) {
		t.Fatalf("auth_key mismatch")
	}

	// 2. Bare username + nil opts auto-generates password
	calls = nil
	res2, err := c.Accounts.Create(ctx, "bob", nil)
	if err != nil {
		t.Fatalf("Create bare username nil opts failed: %v", err)
	}
	if res2.Address != "bob@dbker.com" || len(res2.Password) != 12 {
		t.Fatalf("unexpected res2: %+v", res2)
	}
	if calls[1].body["auth_key"] != DeriveAuthKey("bob@dbker.com", res2.Password) {
		t.Fatalf("auto-generated password auth_key mismatch")
	}

	// 3. Full address skips /api/domains
	calls = nil
	res3, err := c.Accounts.Create(ctx, "carol@myco.com", &CreateOptions{Password: &pw})
	if err != nil {
		t.Fatalf("Create full address failed: %v", err)
	}
	if res3.Address != "carol@myco.com" || len(calls) != 1 {
		t.Fatalf("unexpected res3=%+v calls=%d", res3, len(calls))
	}

	// 4. Invalid inputs and empty password
	for _, bad := range []string{"", "   ", "@dbker.com", "alice@", "a@b@c.com", "alice bob"} {
		if _, err := c.Accounts.Create(ctx, bad, &CreateOptions{Password: &pw}); err == nil {
			t.Errorf("expected error for invalid target %q", bad)
		}
	}
	emptyPw := ""
	if _, err := c.Accounts.Create(ctx, "alice", &CreateOptions{Password: &emptyPw}); err == nil {
		t.Errorf("expected error for explicit empty password")
	}

	// 5. AuthResults on detail & list
	detail, err := c.Messages.Get(ctx, "acc-1", "msg-1")
	if err != nil || detail.AuthResults == nil || detail.AuthResults.SPF != "pass" || detail.AuthResults.DKIM != "pass" || detail.AuthResults.DMARC != "pass" {
		t.Fatalf("unexpected detail: %+v err=%v", detail, err)
	}
	list, err := c.Messages.List(ctx, "acc-1", nil)
	if err != nil || len(list.Messages) != 1 || list.Messages[0].AuthResults == nil || list.Messages[0].AuthResults.DKIM != "fail" {
		t.Fatalf("unexpected list: %+v err=%v", list, err)
	}

	// 6. Pro user mail-auth settings & profile fields
	me, err := c.User.GetMe(ctx)
	if err != nil || !me.MailAuthVerify || me.MailAuthRejectSpoofed {
		t.Fatalf("unexpected me: %+v err=%v", me, err)
	}
	ma, err := c.User.GetMailAuth(ctx)
	if err != nil || !ma.VerifyEnabled || ma.RejectSpoofed {
		t.Fatalf("unexpected mail-auth: %+v err=%v", ma, err)
	}
	ma2, err := c.User.UpdateMailAuth(ctx, MailAuthSettings{VerifyEnabled: true, RejectSpoofed: true})
	if err != nil || !ma2.VerifyEnabled || !ma2.RejectSpoofed {
		t.Fatalf("unexpected updated mail-auth: %+v err=%v", ma2, err)
	}

	// 7. Empty token omits Authorization header
	calls = nil
	anon := NewClient("", WithBaseURL(srv.URL))
	_, _ = anon.Accounts.ListDomains(ctx)
	if len(calls) != 1 || calls[0].auth != "" {
		t.Fatalf("expected empty Authorization header for anon client, got %q", calls[0].auth)
	}
}
