package mailtd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestQuickGuest(t *testing.T) {
	requests := make(chan CreateAccountRequest, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected credential")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v2/system-domains":
			writeJSON(w, 200, SystemDomainsResponse{Domains: []MailboxDomain{
				{Domain: "other.test"}, {Domain: " Default.TEST ", Default: true},
			}})
		case "POST /api/v2/accounts":
			var req CreateAccountRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			select {
			case requests <- req:
			default:
				t.Error("unexpected additional creation attempt")
				w.WriteHeader(400)
				return
			}
			if len(requests) == 1 {
				writeJSON(w, 200, map[string]any{"status": "retry", "required_difficulty": 16, "token": "challenge"})
				return
			}
			writeJSON(w, 201, Account{ID: "id", Address: req.Address, Token: "mailbox"})
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	var delay time.Duration
	client := New("", WithBaseURL(srv.URL), WithSleepFunc(func(_ context.Context, d time.Duration) error {
		delay += d
		return nil
	}))
	box, err := client.Quick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if delay != time.Second || len(requests) != 2 || client.token != "" || box.ID != "id" || box.Token != "mailbox" ||
		!strings.HasSuffix(box.Address, "@default.test") {
		t.Fatal("invalid quick mailbox")
	}
	for _, pattern := range []string{`^[a-zA-Z0-9]{6}$`, `[A-Z]`, `[a-z]`, `[0-9]`} {
		if !regexp.MustCompile(pattern).MatchString(box.Password) {
			t.Fatalf("quick password does not match %s", pattern)
		}
	}
	for d := 15; d <= 16; d++ {
		req := <-requests
		p := req.PoW
		if req.Password != box.Password || req.Address != box.Address || p["d"] != float64(d) ||
			(d == 15 && p["token"] != nil) || (d == 16 && p["token"] != "challenge") {
			t.Fatal("challenge or credentials changed")
		}
		hash := sha256.Sum256([]byte(fmt.Sprintf("%s%.0f%s", req.Address, p["t"], p["n"])))
		if hash[0] != 0 || hash[1]>>(16-d) != 0 {
			t.Fatal("invalid proof")
		}
	}
}

func TestQuickDoesNotReplayCreate(t *testing.T) {
	for _, tc := range []struct {
		name, token string
		status      int
		wantSuccess bool
	}{
		{"personal", "td_owner", 201, true},
		{"rejected", "td_invalid", 401, false},
		{"unexpected challenge", "td_invalid", 200, false},
		{"excessive difficulty", "", 200, false},
		{"limited", "", 429, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.token != "" && r.Header.Get("Authorization") != "Bearer "+tc.token {
					t.Error("lost credential")
				}
				if r.URL.Path == "/api/v2/system-domains" {
					writeJSON(w, 200, SystemDomainsResponse{Domains: []MailboxDomain{{Domain: "example.org"}}})
					return
				}
				posts.Add(1)
				var req CreateAccountRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.PoW == nil) != (tc.token != "") {
					t.Error("wrong creation path")
				}
				switch tc.status {
				case 201:
					writeJSON(w, 201, Account{ID: "a", Token: "session", Address: req.Address})
				case 200:
					writeJSON(w, 200, map[string]any{"status": "retry", "required_difficulty": 24, "token": "challenge"})
				default:
					writeJSON(w, tc.status, map[string]string{"error": "refused"})
				}
			}))
			defer srv.Close()
			_, err := New(tc.token, WithBaseURL(srv.URL)).Quick(context.Background())
			if (err == nil) != tc.wantSuccess || posts.Load() != 1 {
				t.Fatalf("creation attempts %d, err %v", posts.Load(), err)
			}
		})
	}
}

func TestQuickProofCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := solveProof(ctx, "alice@example.org", 1, 23, "challenge"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
