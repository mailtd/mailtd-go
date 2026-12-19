package mailtd

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (c *Client) systemDomains(ctx context.Context) ([]MailboxDomain, error) {
	var out SystemDomainsResponse
	if err := c.doJSON(ctx, http.MethodGet, "/system-domains", nil, nil, &out); err != nil {
		return nil, err
	}
	if out.Domains == nil {
		return nil, errors.New("missing system domains")
	}
	for _, d := range out.Domains {
		if d.Domain == "" {
			return nil, errors.New("missing system domain name")
		}
	}
	return out.Domains, nil
}

// ListSystemDomains returns the domain names allowed by the server for this credential.
func (c *Client) ListSystemDomains(ctx context.Context) ([]string, error) {
	domains, err := c.systemDomains(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(domains))
	for i, d := range domains {
		names[i] = d.Domain
	}
	return names, nil
}

// ListAvailableDomains includes verified custom domains owned by this active Pro user.
// Custom domains come only from the authenticated personal endpoint. Never return
// its DNS verification tokens, or mix these domains with Catch-All workspaces.
func (c *Client) ListAvailableDomains(ctx context.Context) ([]MailboxDomain, error) {
	domains, err := c.systemDomains(ctx)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(c.token, "td_") && !strings.HasPrefix(c.token, "tm_pro_") {
		return domains, nil
	}
	me, err := c.GetUserMe(ctx)
	if err != nil {
		return nil, err
	}
	if me["status"] != "active" || me["downgraded"] != false {
		return domains, nil
	}
	var own struct {
		Domains []struct {
			ID           string `json:"id"`
			Domain       string `json:"domain"`
			VerifyStatus string `json:"verify_status"`
		} `json:"domains"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/user/domains", nil, nil, &own); err != nil {
		return nil, err
	}
	if own.Domains == nil {
		return nil, errors.New("missing personal domains")
	}
	seen := make(map[string]bool, len(domains))
	for _, d := range domains {
		seen[strings.ToLower(d.Domain)] = true
	}
	for _, d := range own.Domains {
		if d.VerifyStatus != "verified" {
			continue
		}
		if d.Domain == "" {
			return nil, errors.New("missing personal domain name")
		}
		name := strings.ToLower(d.Domain)
		if seen[name] {
			continue
		}
		seen[name] = true
		domains = append(domains, MailboxDomain{ID: d.ID, Domain: d.Domain, Custom: true})
	}
	return domains, nil
}

// ExchangeToken exchanges mailbox credentials for a mailbox JWT via POST /api/v2/token.
func (c *Client) ExchangeToken(ctx context.Context, req TokenExchangeRequest) (*TokenExchangeResponse, error) {
	var out TokenExchangeResponse
	if err := c.doJSON(ctx, http.MethodPost, "/token", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateAccount creates a password-protected personal mailbox via POST /api/v2/accounts.
func (c *Client) CreateAccount(ctx context.Context, req CreateAccountRequest) (*Account, error) {
	var out Account
	if err := c.doJSON(ctx, http.MethodPost, "/accounts", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetAccount fetches a personal mailbox account via GET /api/v2/accounts/{account_id}.
func (c *Client) GetAccount(ctx context.Context, accountID string) (*Account, error) {
	var out Account
	path := "/accounts/" + url.PathEscape(accountID)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAccount deletes a personal mailbox account via DELETE /api/v2/accounts/{account_id}.
func (c *Client) DeleteAccount(ctx context.Context, accountID string) error {
	path := "/accounts/" + url.PathEscape(accountID)
	_, _, err := c.doRaw(ctx, http.MethodDelete, path, nil, nil, "", "*/*")
	return err
}

// ListAccountMessages lists messages in a personal mailbox via GET /api/v2/accounts/{account_id}/messages.
func (c *Client) ListAccountMessages(ctx context.Context, accountID string, page int) (*AccountMessagePage, error) {
	q := url.Values{}
	if page > 0 {
		q.Set("page", strconv.Itoa(page))
	}
	var out AccountMessagePage
	path := "/accounts/" + url.PathEscape(accountID) + "/messages"
	if err := c.doJSON(ctx, http.MethodGet, path, q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetAccountMessage fetches a personal mailbox message via GET /api/v2/accounts/{account_id}/messages/{message_id}.
func (c *Client) GetAccountMessage(ctx context.Context, accountID, messageID string) (*AccountMessageDetail, error) {
	var out AccountMessageDetail
	path := accountMessagePath(accountID, messageID)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAccountMessage deletes a personal mailbox message via DELETE /api/v2/accounts/{account_id}/messages/{message_id}.
func (c *Client) DeleteAccountMessage(ctx context.Context, accountID, messageID string) error {
	path := accountMessagePath(accountID, messageID)
	_, _, err := c.doRaw(ctx, http.MethodDelete, path, nil, nil, "", "*/*")
	return err
}

// GetUserMe fetches the authenticated user profile via GET /api/v2/user/me.
func (c *Client) GetUserMe(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/user/me", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListHistoryMailboxes lists personal mailbox history via GET /api/v2/history/mailboxes.
func (c *Client) ListHistoryMailboxes(ctx context.Context, pageSize int, cursor, query string) (map[string]any, error) {
	q := url.Values{}
	if pageSize > 0 {
		q.Set("page_size", strconv.Itoa(pageSize))
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if query != "" {
		q.Set("q", query)
	}
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/history/mailboxes", q, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SwitchHistoryMailbox switches to a historical personal mailbox via POST /api/v2/history/mailboxes/{account_id}/switch.
func (c *Client) SwitchHistoryMailbox(ctx context.Context, accountID string) (*TokenExchangeResponse, error) {
	var out TokenExchangeResponse
	path := "/history/mailboxes/" + url.PathEscape(accountID) + "/switch"
	if err := c.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type UserAccountsPage struct {
	Accounts   []Account `json:"accounts"`
	NextCursor string    `json:"next_cursor"`
}

// ListUserAccounts lists owned mailboxes, separately from mailbox history.
func (c *Client) ListUserAccounts(ctx context.Context, cursor, query string) (*UserAccountsPage, error) {
	q := url.Values{}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if query != "" {
		q.Set("q", query)
	}
	var out UserAccountsPage
	if err := c.doJSON(ctx, http.MethodGet, "/user/accounts", q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func accountMessagePath(accountID, messageID string) string {
	return "/accounts/" + url.PathEscape(accountID) + "/messages/" + url.PathEscape(messageID)
}

func (c *Client) GetAccountMessageSource(ctx context.Context, accountID, messageID string) ([]byte, error) {
	b, _, err := c.doRaw(ctx, http.MethodGet, accountMessagePath(accountID, messageID)+"/source", nil, nil, "", "message/rfc822, text/plain, */*")
	return b, err
}

func (c *Client) MarkAccountMessageRead(ctx context.Context, accountID, messageID string) error {
	_, _, err := c.doRaw(ctx, http.MethodPut, accountMessagePath(accountID, messageID)+"/read", nil, nil, "", "*/*")
	return err
}

func (c *Client) ClearAccountMessages(ctx context.Context, accountID string) error {
	_, _, err := c.doRaw(ctx, http.MethodDelete, "/accounts/"+url.PathEscape(accountID)+"/messages", nil, nil, "", "*/*")
	return err
}

func (c *Client) DownloadAccountAttachment(ctx context.Context, accountID, messageID string, index int) ([]byte, error) {
	if index < 0 {
		return nil, errors.New("invalid attachment index")
	}
	b, _, err := c.doRaw(ctx, http.MethodGet, accountMessagePath(accountID, messageID)+"/attachments/"+strconv.Itoa(index), nil, nil, "", "*/*")
	return b, err
}

type AccountWaitOptions struct {
	Subject, Sender       string
	Timeout, PollInterval time.Duration
}

// WaitForAccountEmail polls page one until a match, returning nil, nil on expiry.
func (c *Client) WaitForAccountEmail(ctx context.Context, accountID string, opts AccountWaitOptions) (*AccountMessageSummary, error) {
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}
	if opts.PollInterval == 0 {
		opts.PollInterval = 1500 * time.Millisecond
	}
	if opts.Timeout < 0 || opts.PollInterval < 0 {
		return nil, errors.New("invalid polling duration")
	}
	waitCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	for {
		page, err := c.ListAccountMessages(waitCtx, accountID, 1)
		if err == nil {
			for _, m := range page.Messages {
				from := m.From
				if from == "" {
					from = m.Sender
				}
				if strings.Contains(strings.ToLower(m.Subject), strings.ToLower(opts.Subject)) && strings.Contains(strings.ToLower(from), strings.ToLower(opts.Sender)) {
					return &m, nil
				}
			}
			err = c.sleepFn(waitCtx, opts.PollInterval)
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && waitCtx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
	}
}
