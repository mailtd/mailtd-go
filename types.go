package mailtd

import (
	"bytes"
	"encoding/json"
)

// ── Domains ──────────────────────────────────────────────────────────────────

type CreateDomainRequest struct {
	Domain string `json:"domain"`
}

type DomainDnsRecord struct {
	Type     string `json:"type"`
	Host     string `json:"host"`
	Value    string `json:"value"`
	Priority *int   `json:"priority,omitempty"`
}

type Domain struct {
	DomainID          int64             `json:"domain_id"`
	Domain            string            `json:"domain"`
	Status            string            `json:"status"`
	IsHostedSubdomain bool              `json:"is_hosted_subdomain"`
	VerifiedAt        *string           `json:"verified_at,omitempty"`
	VerifyToken       *string           `json:"verify_token,omitempty"`
	DNSRecords        []DomainDnsRecord `json:"dns_records,omitempty"`
	CreatedAt         string            `json:"created_at"`
}

type SwitchDomainModeRequest struct {
	TargetMode string `json:"target_mode"`
}

type SwitchDomainModeResponse struct {
	Domain          string  `json:"domain"`
	Mode            string  `json:"mode"`
	Status          string  `json:"status"`
	DomainID        *int64  `json:"domain_id,omitempty"`
	Track1DomainID  *string `json:"track1_domain_id,omitempty"`
	DeletedMessages *uint64 `json:"deleted_messages,omitempty"`
}

type DomainListResponse struct {
	Domains           []Domain `json:"domains"`
	MaxCustomDomains  int      `json:"max_custom_domains"`
	CustomDomainsUsed int      `json:"custom_domains_used"`
}

type DomainVerifyResponse struct {
	Domain      Domain `json:"domain"`
	MXVerified  bool   `json:"mx_verified"`
	TXTVerified bool   `json:"txt_verified"`
}

type DomainDeleteResponse struct {
	Domain             string `json:"domain"`
	Status             string `json:"status"`
	DeletedMessages    uint64 `json:"deleted_messages"`
	AsyncReapScheduled bool   `json:"async_reap_scheduled"`
}

// ── Inboxes & Messages ───────────────────────────────────────────────────────

type AttachmentManifestEntry struct {
	AttID              string `json:"att_id"`
	Filename           string `json:"filename"`
	ContentType        string `json:"content_type"`
	ContentDisposition string `json:"content_disposition"`
	DecodedSize        uint64 `json:"decoded_size"`
	PartBodyOffset     uint64 `json:"part_body_offset,omitempty"`
	PartBodyLen        uint64 `json:"part_body_len,omitempty"`
	TransferEncoding   string `json:"transfer_encoding,omitempty"`
}

type MessageSummary struct {
	ID        string   `json:"id"`
	DomainID  int64    `json:"domain_id"`
	Domain    string   `json:"domain"`
	To        string   `json:"to"`
	From      string   `json:"from"`
	Subject   string   `json:"subject"`
	RawSize   int      `json:"raw_size"`
	Time      string   `json:"time"`
	Tags      []string `json:"tags,omitempty"`
	TextPlain *string  `json:"text_plain,omitempty"`
	TextHTML  *string  `json:"text_html,omitempty"`
}

type MessageDetail struct {
	ID          string                    `json:"id"`
	DomainID    int64                     `json:"domain_id"`
	Domain      string                    `json:"domain"`
	To          string                    `json:"to"`
	From        string                    `json:"from"`
	Subject     string                    `json:"subject"`
	RawSize     int                       `json:"raw_size"`
	Time        string                    `json:"time"`
	Headers     map[string]any            `json:"headers"`
	TextPlain   *string                   `json:"text_plain,omitempty"`
	TextHTML    *string                   `json:"text_html,omitempty"`
	Attachments []AttachmentManifestEntry `json:"attachments"`
	Tags        []string                  `json:"tags,omitempty"`
}

type InboxListOptions struct {
	Skip          *int
	Cursor        string
	Limit         int
	Sort          string
	DecodeSubject *bool
	Full          *bool
	Wait          string
	Delete        string
	Tag           string
}

type InboxListResponse struct {
	Domain     string           `json:"domain"`
	To         string           `json:"to"`
	Msgs       []MessageSummary `json:"msgs"`
	NextCursor *string          `json:"next_cursor,omitempty"`
}

type MessageHeadersResponse struct {
	ID      string         `json:"id"`
	Headers map[string]any `json:"headers"`
}

type MessageLinksResponse struct {
	ID    string            `json:"id"`
	Links []json.RawMessage `json:"links"`
}

type MessageSmtpLogResponse struct {
	ID      string   `json:"id"`
	SMTPLog []string `json:"smtplog"`
}

type MessageAttachmentsResponse struct {
	ID          string                    `json:"id"`
	Attachments []AttachmentManifestEntry `json:"attachments"`
}

type DeleteMessagesResponse struct {
	Status string `json:"status"`
	Count  uint64 `json:"count"`
}

type InjectMessageRequest struct {
	From    string         `json:"from"`
	Subject string         `json:"subject"`
	Text    *string        `json:"text,omitempty"`
	HTML    *string        `json:"html,omitempty"`
	Headers map[string]any `json:"headers,omitempty"`
}

type InjectMessageResponse struct {
	Dropped bool   `json:"dropped,omitempty"`
	Status  string `json:"status,omitempty"`
	ID      string `json:"id,omitempty"`
	Domain  string `json:"domain,omitempty"`
	To      string `json:"to,omitempty"`
}

// ── Routing Rules ────────────────────────────────────────────────────────────

type RuleCondition struct {
	Field     string `json:"field"`
	Operation string `json:"operation"`
	Value     string `json:"value"`
}

type RuleAction struct {
	Action     string `json:"action"`
	ActionData any    `json:"action_data,omitempty"` // TAG also accepts a string or a list of strings.
}

type Rule struct {
	ID           string          `json:"id"`
	DomainID     int64           `json:"domain_id"`
	Name         string          `json:"name"`
	Priority     int             `json:"priority"`
	Enabled      bool            `json:"enabled"`
	MatchType    string          `json:"match_type"`
	Conditions   []RuleCondition `json:"conditions"`
	Actions      []RuleAction    `json:"actions"`
	FailureCount int             `json:"failure_count"`
	LastError    *string         `json:"last_error,omitempty"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
}

type RuleListResponse struct {
	Rules []Rule `json:"rules"`
}

type CreateRuleRequest struct {
	Name       string          `json:"name"`
	Priority   *int            `json:"priority,omitempty"`
	Enabled    *bool           `json:"enabled,omitempty"`
	MatchType  string          `json:"match_type"`
	Conditions []RuleCondition `json:"conditions,omitempty"`
	Actions    []RuleAction    `json:"actions"`
}

type UpdateRuleRequest struct {
	Name       *string          `json:"name,omitempty"`
	Priority   *int             `json:"priority,omitempty"`
	Enabled    *bool            `json:"enabled,omitempty"`
	MatchType  *string          `json:"match_type,omitempty"`
	Conditions *[]RuleCondition `json:"conditions,omitempty"`
	Actions    *[]RuleAction    `json:"actions,omitempty"`
}

type RuleDeliveryLogEntry struct {
	MsgID      string  `json:"msg_id"`
	Action     string  `json:"action"`
	Status     string  `json:"status"`
	HTTPStatus *int    `json:"http_status,omitempty"`
	Error      *string `json:"error,omitempty"`
	Attempt    int     `json:"attempt"`
	Timestamp  string  `json:"timestamp"`
}

type RuleDeliveriesResponse struct {
	Deliveries []RuleDeliveryLogEntry `json:"deliveries"`
}

// ── Inbound Webhooks ─────────────────────────────────────────────────────────

// CreateInboundEndpointRequest creates an inbound webhook endpoint.
// HMACProvider accepts "none" (default) or "generic".
// Name is optional (defaults to "Inbound Webhook"); SigningSecret is optional and only allowed for "generic".
type CreateInboundEndpointRequest struct {
	DomainID      int64  `json:"domain_id"`
	Name          string `json:"name,omitempty"`
	HMACProvider  string `json:"hmac_provider,omitempty"` // "none" | "generic"
	SigningSecret string `json:"signing_secret,omitempty"`
}

// RotateInboundSecretRequest is the optional payload for rotating a "generic" inbound endpoint secret.
type RotateInboundSecretRequest struct {
	SigningSecret string `json:"signing_secret,omitempty"`
}

type InboundEndpoint struct {
	ID           string `json:"id"`
	DomainID     int64  `json:"domain_id"`
	Name         string `json:"name"`
	EndpointID   string `json:"endpoint_id"`
	HMACProvider string `json:"hmac_provider"` // "none" | "generic"
	Enabled      bool   `json:"enabled"`
	HasSecret    bool   `json:"has_secret"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

type InboundEndpointListResponse struct {
	Endpoints []InboundEndpoint `json:"endpoints"`
}

type InboundEndpointSecretResponse struct {
	Endpoint      InboundEndpoint `json:"endpoint"`
	SigningSecret *string         `json:"signing_secret,omitempty"`
}

// ── Unified Outbound Webhooks ────────────────────────────────────────────────

type UnifiedWebhook struct {
	ID              string   `json:"id"`
	Scope           string   `json:"scope"`
	Kind            string   `json:"kind"`
	Name            string   `json:"name"`
	URL             string   `json:"url"`
	Events          []string `json:"events"`
	DomainID        *int64   `json:"domain_id,omitempty"`
	DomainName      *string  `json:"domain_name,omitempty"`
	SubscribeAll    bool     `json:"subscribe_all"`
	Enabled         bool     `json:"enabled"`
	Status          string   `json:"status"`
	FailureCount    int      `json:"failure_count"`
	LastError       *string  `json:"last_error,omitempty"`
	LastTriggeredAt *string  `json:"last_triggered_at,omitempty"`
	RuleCount       int64    `json:"rule_count"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

type UnifiedWebhookListResponse struct {
	Webhooks         []UnifiedWebhook `json:"webhooks"`
	MailboxesLimit   int64            `json:"mailboxes_limit"`
	MailboxesUsed    int              `json:"mailboxes_used"`
	CatchAllLimit    int              `json:"catchall_limit"`
	CatchAllUsed     int              `json:"catchall_used"`
	MailboxesAllowed bool             `json:"mailboxes_allowed"`
}

type CreateWebhookRequest struct {
	Scope        string   `json:"scope"`
	Kind         *string  `json:"kind,omitempty"`
	Name         *string  `json:"name,omitempty"`
	URL          string   `json:"url"`
	Events       []string `json:"events,omitempty"`
	DomainID     *int64   `json:"domain_id,omitempty"`
	SubscribeAll *bool    `json:"subscribe_all,omitempty"`
}

// NullableInt64 represents a tri-state optional nullable int64 JSON field:
//   - zero value (Set=false): omitted during JSON marshaling (leave unchanged)
//   - NullableInt64Null() (Set=true, Value=nil): marshals as explicit JSON null (clear value)
//   - NullableInt64Value(v) (Set=true, Value=&v): marshals as JSON integer v
type NullableInt64 struct {
	Set   bool
	Value *int64
}

// NullableInt64Value constructs a set NullableInt64 holding v.
func NullableInt64Value(v int64) NullableInt64 {
	val := v
	return NullableInt64{Set: true, Value: &val}
}

// NullableInt64Null constructs a set NullableInt64 representing explicit JSON null.
func NullableInt64Null() NullableInt64 {
	return NullableInt64{Set: true, Value: nil}
}

func (n NullableInt64) MarshalJSON() ([]byte, error) {
	if !n.Set || n.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*n.Value)
}

func (n *NullableInt64) UnmarshalJSON(data []byte) error {
	n.Set = true
	if string(bytes.TrimSpace(data)) == "null" {
		n.Value = nil
		return nil
	}
	var v int64
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	n.Value = &v
	return nil
}

type UpdateWebhookRequest struct {
	Name         *string       `json:"name,omitempty"`
	URL          *string       `json:"url,omitempty"`
	DomainID     NullableInt64 `json:"domain_id,omitempty"`
	SubscribeAll *bool         `json:"subscribe_all,omitempty"`
	Enabled      *bool         `json:"enabled,omitempty"`
}

func (r UpdateWebhookRequest) MarshalJSON() ([]byte, error) {
	payload := make(map[string]any, 5)
	if r.Name != nil {
		payload["name"] = *r.Name
	}
	if r.URL != nil {
		payload["url"] = *r.URL
	}
	if r.DomainID.Set {
		if r.DomainID.Value == nil {
			payload["domain_id"] = nil
		} else {
			payload["domain_id"] = *r.DomainID.Value
		}
	}
	if r.SubscribeAll != nil {
		payload["subscribe_all"] = *r.SubscribeAll
	}
	if r.Enabled != nil {
		payload["enabled"] = *r.Enabled
	}
	return json.Marshal(payload)
}

type WebhookSecretResponse struct {
	Webhook       UnifiedWebhook `json:"webhook"`
	SigningSecret *string        `json:"signing_secret,omitempty"`
}

type WebhookDelivery struct {
	ID         string  `json:"id"`
	EventType  string  `json:"event_type"`
	EventID    string  `json:"event_id"`
	Status     string  `json:"status"`
	StatusCode *int    `json:"status_code,omitempty"`
	Error      *string `json:"error,omitempty"`
	Attempt    int     `json:"attempt"`
	DurationMs *int    `json:"duration_ms,omitempty"`
	CreatedAt  string  `json:"created_at"`
}

type WebhookDeliveriesResponse struct {
	Deliveries []WebhookDelivery `json:"deliveries"`
}

type TestWebhookResponse struct {
	OK         bool    `json:"ok"`
	StatusCode *int    `json:"status_code,omitempty"`
	DurationMs uint64  `json:"duration_ms"`
	Error      *string `json:"error,omitempty"`
}

// ── Teams, Members & Unified API Tokens ──────────────────────────────────────

type TeamWorkspaceSummary struct {
	TenantID   int64  `json:"tenant_id"`
	PlanID     string `json:"plan_id"`
	Role       string `json:"role"`
	IsPersonal bool   `json:"is_personal"`
}

type PendingInvitation struct {
	ID           string `json:"id"`
	TenantID     int64  `json:"tenant_id"`
	Role         string `json:"role"`
	InvitedEmail string `json:"invited_email"`
	CreatedAt    string `json:"created_at"`
}

type TeamsResponse struct {
	ActiveTeams        []TeamWorkspaceSummary `json:"active_teams"`
	PendingInvitations []PendingInvitation    `json:"pending_invitations"`
}

type TeamMember struct {
	ID           string  `json:"id"`
	UserID       *string `json:"user_id,omitempty"`
	InvitedEmail string  `json:"invited_email"`
	Role         string  `json:"role"`
	Status       string  `json:"status"`
	CreatedAt    string  `json:"created_at"`
}

type TeamMembersListResponse struct {
	Members []TeamMember `json:"members"`
}

type InviteMemberRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

type UpdateMemberRoleRequest struct {
	Role string `json:"role"`
}

type CreateTokenRequest struct {
	Scope      string `json:"scope,omitempty"`
	Name       string `json:"name"`
	AccessMode string `json:"access_mode,omitempty"`
}

type TokenInfo struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	AccessMode string  `json:"access_mode"`
	Scope      string  `json:"scope"`
	LastUsedAt *string `json:"last_used_at,omitempty"`
	CreatedAt  string  `json:"created_at"`
}

type TokenListResponse struct {
	Tokens []TokenInfo `json:"tokens"`
}

type CreateTokenResponse struct {
	TokenInfo TokenInfo `json:"token_info"`
	Token     string    `json:"token"`
}

// ── Billing, Stats & Load Testing ────────────────────────────────────────────

type BillingPlanLimits struct {
	MaxCustomDomains  int   `json:"max_custom_domains"`
	StorageLimitBytes int64 `json:"storage_limit_bytes"`
	MaxMsgSizeBytes   int64 `json:"max_msg_size_bytes"`
	DailyReadLimit    *int  `json:"daily_read_limit,omitempty"`
	DailyReceiveLimit int   `json:"daily_receive_limit"`
	SMTPRPSLimit      int   `json:"smtp_rps_limit"`
	APIRPSLimit       int   `json:"api_rps_limit"`
	MaxSeats          int   `json:"max_seats"`
}

type BillingPlanUsage struct {
	StorageUsedBytes   int64 `json:"storage_used_bytes"`
	DailyReadsUsed     int64 `json:"daily_reads_used"`
	DailyReceived      int64 `json:"daily_received"`
	CustomDomainsCount int   `json:"custom_domains_count"`
	ActiveSeats        int   `json:"active_seats"`
}

type BillingPlanResponse struct {
	AccountTier           *string           `json:"account_tier,omitempty"`
	WorkspacePlan         string            `json:"workspace_plan"`
	WorkspaceRole         *string           `json:"workspace_role,omitempty"`
	CatchAllProvisioned   bool              `json:"catchall_provisioned"`
	PlusStatus            *string           `json:"plus_status,omitempty"`
	PlusPaidUntil         *string           `json:"plus_paid_until,omitempty"`
	PlusCancelAtPeriodEnd bool              `json:"plus_cancel_at_period_end"`
	Limits                BillingPlanLimits `json:"limits"`
	Usage                 *BillingPlanUsage `json:"usage,omitempty"`
}

type DailyStatPoint struct {
	Date                 string `json:"date"`
	ReceivedCount        int64  `json:"received_count"`
	DroppedCount         int64  `json:"dropped_count"`
	InjectedCount        int64  `json:"injected_count"`
	InboundWebhookCount  int64  `json:"inbound_webhook_count"`
	APIReadsCount        int64  `json:"api_reads_count"`
	WebhookDeliveriesOK  int64  `json:"webhook_deliveries_ok"`
	WebhookDeliveriesErr int64  `json:"webhook_deliveries_err"`
	BytesReceived        int64  `json:"bytes_received"`
}

type TeamStatsResponse struct {
	Days  int              `json:"days"`
	Stats []DailyStatPoint `json:"stats"`
}

type StartLoadTestRequest struct {
	DurationMinutes int `json:"duration_minutes"`
}

type LoadTestStatusResponse struct {
	SessionID       string  `json:"session_id,omitempty"`
	Active          bool    `json:"active"`
	Domain          string  `json:"domain"`
	RecipientPrefix *string `json:"recipient_prefix,omitempty"`
	HeaderToken     *string `json:"header_token,omitempty"`
	TotalMessages   uint64  `json:"total_messages"`
	TotalBytes      uint64  `json:"total_bytes"`
	RPS             float64 `json:"rps"`
	LatencyP50Ms    float64 `json:"latency_p50_ms"`
	LatencyP95Ms    float64 `json:"latency_p95_ms"`
	LatencyP99Ms    float64 `json:"latency_p99_ms"`
	StartedAt       *string `json:"started_at,omitempty"`
	ExpiresAt       *string `json:"expires_at,omitempty"`
}

type StartLoadTestResponse struct {
	SessionID       string  `json:"session_id"`
	TargetPrefix    string  `json:"target_prefix"`
	TokenHeader     string  `json:"token_header"`
	Active          bool    `json:"active"`
	Domain          string  `json:"domain"`
	RecipientPrefix string  `json:"recipient_prefix"`
	HeaderToken     string  `json:"header_token"`
	MaxDurationSecs *int64  `json:"max_duration_secs"`
	MaxRPS          *int    `json:"max_rps,omitempty"`
	MaxMsgs         *uint64 `json:"max_msgs,omitempty"`
	IdleTimeoutSecs *int64  `json:"idle_timeout_secs,omitempty"`
	TotalMessages   uint64  `json:"total_messages"`
	TotalBytes      uint64  `json:"total_bytes"`
	RPS             float64 `json:"rps"`
	LatencyP50Ms    float64 `json:"latency_p50_ms"`
	LatencyP95Ms    float64 `json:"latency_p95_ms"`
	LatencyP99Ms    float64 `json:"latency_p99_ms"`
	StartedAt       string  `json:"started_at"`
	ExpiresAt       string  `json:"expires_at"`
}

type StopLoadTestResponse struct {
	Stopped     bool                    `json:"stopped"`
	FinalStatus *LoadTestStatusResponse `json:"final_status,omitempty"`
}

// ── Personal Mailboxes Types ─────────────────────────────────────────────────

// MailboxDomain is a domain available for creating a personal mailbox.
type MailboxDomain struct {
	ID        string `json:"id,omitempty"`
	Domain    string `json:"domain"`
	Default   bool   `json:"default,omitempty"`
	ProOnly   bool   `json:"pro_only,omitempty"`
	SortOrder int    `json:"sort_order,omitempty"`
	Custom    bool   `json:"custom,omitempty"`
}

type SystemDomainsResponse struct {
	Domains []MailboxDomain `json:"domains"`
}

type CreateAccountRequest struct {
	Address  string         `json:"address"`
	Password string         `json:"password,omitempty"`
	AuthKey  string         `json:"auth_key,omitempty"`
	PoW      map[string]any `json:"pow,omitempty"`
}

// Account represents a personal mailbox returned by CreateAccount or GetAccount.
type Account struct {
	ID                      string `json:"id"`
	Address                 string `json:"address"`
	Token                   string `json:"token,omitempty"`
	Role                    string `json:"role,omitempty"`
	Quota                   int64  `json:"quota,omitempty"`
	Used                    int64  `json:"used,omitempty"`
	CreatedAt               string `json:"created_at,omitempty"`
	SuggestedNextDifficulty *int   `json:"suggested_next_difficulty,omitempty"`
}

// AccountMessageSummary represents a message summary in a personal mailbox listing.
type AccountMessageSummary struct {
	ID          string          `json:"id"`
	Sender      string          `json:"sender"`
	From        string          `json:"from,omitempty"`
	Subject     string          `json:"subject,omitempty"`
	PreviewText string          `json:"preview_text,omitempty"`
	Size        int64           `json:"size"`
	IsRead      bool            `json:"is_read"`
	CreatedAt   string          `json:"created_at"`
	AuthResults json.RawMessage `json:"auth_results,omitempty"`
}

// AccountMessagePage represents a paginated list of personal mailbox messages.
type AccountMessagePage struct {
	Messages []AccountMessageSummary `json:"messages"`
	Page     int                     `json:"page"`
}

// AccountMessageAttachment represents an attachment on a personal mailbox message.
type AccountMessageAttachment struct {
	Index       int    `json:"index"`
	Filename    string `json:"filename"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	ContentID   string `json:"content_id,omitempty"`
	StoreFID    string `json:"store_fid,omitempty"`
}

// AccountMessageDetail represents a full personal mailbox message.
type AccountMessageDetail struct {
	ID          string                     `json:"id"`
	Sender      string                     `json:"sender"`
	From        string                     `json:"from,omitempty"`
	Subject     string                     `json:"subject,omitempty"`
	Address     string                     `json:"address"`
	Size        int64                      `json:"size"`
	CreatedAt   string                     `json:"created_at"`
	TextBody    string                     `json:"text_body"`
	HTMLBody    string                     `json:"html_body"`
	Attachments []AccountMessageAttachment `json:"attachments"`
	AuthResults json.RawMessage            `json:"auth_results,omitempty"`
}

type TokenExchangeRequest struct {
	Address  string `json:"address"`
	Password string `json:"password,omitempty"`
	AuthKey  string `json:"auth_key,omitempty"`
}

type TokenExchangeResponse struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	Token   string `json:"token"`
}
