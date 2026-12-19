<p align="center">
  <a href="https://mail.td">
    <img src="https://mail.td/logo-readme.svg" width="180" alt="Mail.td">
  </a>
</p>

<p align="center">
  <a href="https://pkg.go.dev/github.com/mailtd/mailtd-go/v3"><img src="https://pkg.go.dev/badge/github.com/mailtd/mailtd-go/v3.svg" alt="Go Reference"></a>
  <a href="https://github.com/mailtd/mailtd-go/releases"><img src="https://img.shields.io/github/v/tag/mailtd/mailtd-go?label=version" alt="Go Module Version"></a>
  <img src="https://img.shields.io/badge/Go-1.22%2B-007D9C" alt="Go 1.22+">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-4C9A2A" alt="MIT License"></a>
</p>

# Mail.td Go SDK

Official Go (`>=1.22`) SDK for **[Mail.td](https://mail.td)** — a receive-only email platform for **Personal Mailboxes** and **Email Testing (Private Inboxes)**.

### What you can do

- **Personal Mailboxes** — create receive-only mailboxes on system or verified custom domains, list and read incoming messages (plain text, HTML, attachments), and manage webhooks and API tokens.
- **Email Testing / Private Inboxes** — receive mail on unlimited `*@domain` addresses for QA, staging, and Go integration tests, wait for incoming emails with server-side `?wait=` long-polling, inject synthetic test emails over HTTP, and configure rules.
- **Pure Go stdlib** — zero third-party runtime dependencies, `context.Context` support, typed structs, keyset `MessageIterator`, and automatic `429`/`503` retries for read-only requests. Writes and reads with `delete` are never replayed by the retry loop. Use `WithExactBaseURL` for a gateway that already routes a custom path to API v2.

## Installation

The v3 SDK uses the Mail.td HTTP API v2. With Go 1.22 or newer, run these commands in a new directory to install the published module.

```bash
go mod init example.com/mailtd-demo
go get github.com/mailtd/mailtd-go/v3
```

This guide describes the source in this checkout. To try it before release, use `go mod init example.com/mailtd-demo` in a new directory, save the example as `main.go` and run the commands below instead of `go get`. Replace the path with the absolute path to the SDK directory containing `go.mod`.

```bash
go mod edit -replace=github.com/mailtd/mailtd-go/v3=/absolute/path/to/mailtd-go
go mod tidy
```

## Quick Start

### Create a random mailbox

The generated password is six characters long and includes uppercase letters, lowercase letters and digits.

Each call generates an address on a system domain and a new password. With no API token, the SDK computes proof of work locally. A personal API token skips this step. The SDK keeps the original client credentials unchanged and never switches to guest mode on an authentication error.

Save this as `main.go` and run `go run .`. To create a mailbox under your personal account instead, replace `mailtd.New("")` with `mailtd.New(token)` using your personal API token.

```go
package main

import (
    "context"
    "fmt"
    "log"

    mailtd "github.com/mailtd/mailtd-go/v3"
)

func main() {
    ctx := context.Background()
    box, err := mailtd.New("").Quick(ctx)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println("Send a message to", box.Address)

    inbox := mailtd.New(box.Token)
    message, err := inbox.WaitForAccountEmail(ctx, box.ID, mailtd.AccountWaitOptions{})
    if err != nil {
        log.Fatal(err)
    }
    if message == nil {
        fmt.Println("No message arrived within 30 seconds")
        return
    }
    fmt.Println(message.Subject)
}
```

Save `box.Password` and `box.Token` securely. The SDK omits them from ordinary formatted output and JSON serialization. Cancel the context to stop a pending proof or request.

Only an explicit server challenge can trigger another creation attempt. The SDK waits at least one second between attempts, reuses the same address and password, and handles up to three difficulty increases. It does not repeat a failed POST on a network error or HTTP 429.

### Personal Mailboxes

1. Sign in to [API Tokens](https://mail.td/pro/tokens) and select your personal workspace. Create a personal API token (`personal_full`) and copy its `td_` value.
2. Set `MAILTD_TOKEN` to that token and `MAILTD_MAILBOX_PASSWORD` to a new, strong password for the mailbox. Keep both private. In Bash, paste each value at the hidden prompt.

```bash
read -r -s -p "Mail.td API token: " MAILTD_TOKEN
echo
read -r -s -p "New mailbox password: " MAILTD_MAILBOX_PASSWORD
echo
export MAILTD_TOKEN MAILTD_MAILBOX_PASSWORD
```

3. Save the example as `main.go` and run `go run .`. Each run creates a new mailbox.
4. Send an email from your usual email app to the printed address within 60 seconds. The program prints the first message’s subject and plain text. Mail.td only receives mail. Use a test message without sensitive information.

`ListSystemDomains(ctx)` returns system domain names only. `ListAvailableDomains(ctx)` also includes your verified custom domains when Pro is active. Each result has a `Domain` field. The example uses the first available domain.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	mailtd "github.com/mailtd/mailtd-go/v3"
)

func main() {
	client := mailtd.New(os.Getenv("MAILTD_TOKEN"))
	ctx := context.Background()

	domains, err := client.ListAvailableDomains(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if len(domains) == 0 {
		log.Fatal("No mailbox domains available")
	}
	password := os.Getenv("MAILTD_MAILBOX_PASSWORD")
	if password == "" {
		log.Fatal("Set MAILTD_MAILBOX_PASSWORD")
	}
	account, err := client.CreateAccount(ctx, mailtd.CreateAccountRequest{
		Address:  fmt.Sprintf("inbox-%d@%s", time.Now().UnixMilli(), domains[0].Domain),
		Password: password,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Send email to", account.Address)
	fmt.Println("Mailbox ID", account.ID)
	first, err := client.WaitForAccountEmail(ctx, account.ID, mailtd.AccountWaitOptions{
		Timeout: time.Minute,
	})
	if err != nil {
		log.Fatal(err)
	}
	if first == nil {
		fmt.Println("No message arrived within 60 seconds")
		return
	}
	msg, err := client.GetAccountMessage(ctx, account.ID, first.ID)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(msg.Subject, msg.TextBody)
}
```

If the wait expires, the mailbox still exists. Keep its ID and call `client.ListAccountMessages(ctx, account.ID, 1)` with that ID to check again. Rerunning the entire example creates another address.

### Email Testing / Private Inboxes

Signup creates your hosted domain automatically. Call `client.CatchAll.ListDomains(ctx)` with a personal token and select the domain marked `IsHostedSubdomain`. A scoped token lists domains in its bound workspace. Send a message to `alice@` followed by your actual domain. You can use this address immediately without creating a mailbox.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	mailtd "github.com/mailtd/mailtd-go/v3"
)

func main() {
	client := mailtd.New(os.Getenv("MAILTD_TOKEN"))
	ctx := context.Background()

	// "private" queries all active private domains (or pass an exact domain).
	// "alice" is any recipient prefix before @ (e.g. alice@t-abc12345.qmq.me; use "*" for all inboxes).
	page, err := client.CatchAll.WaitForEmail(ctx, "private", "alice", "30s", nil)
	if err != nil {
		log.Fatal(err)
	}
	if len(page.Msgs) == 0 {
		fmt.Println("No message arrived within 30 seconds")
		return
	}
	latest := page.Msgs[0]
	msg, err := client.CatchAll.GetMessage(ctx, latest.Domain, "", latest.ID, "")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(msg.Subject)
	if msg.TextPlain != nil {
		fmt.Println(*msg.TextPlain)
	}
}
```

Any `*@<your-domain>` address works without pre-creating mailboxes. Call `client.CatchAll.ListMessages(ctx, "private", "alice", nil)` to fetch existing messages immediately without waiting.

## Help and troubleshooting

Run `go doc github.com/mailtd/mailtd-go/v3.Client` from the example module to see the available client methods.

- **Missing method** — Check which SDK version your project uses. The installation section explains how to run this checkout.
- **401 or 403** — Verify the token and workspace. A scoped testing token cannot create a personal mailbox.
- **No private mail** — Confirm that the recipient uses your active domain and the same local part as the example (`alice`). Check whether a DROP rule matched.

## Error Handling

Use `mailtd.AsAPIError` to inspect structured API error envelopes:

```go
_, err := client.CatchAll.ListDomains(ctx)
if apiErr, ok := mailtd.AsAPIError(err); ok {
	fmt.Printf("HTTP %d (%s): %s [request_id=%s]\n",
		apiErr.Status, apiErr.Code, apiErr.Message, apiErr.RequestID)
} else if err != nil {
	log.Fatal(err)
}
```

## Personal mailbox operations

`client.ListUserAccounts(ctx, cursor, query)` returns owned accounts and the next cursor. Pass empty strings for the first page. `client.WaitForAccountEmail(ctx, accountID, mailtd.AccountWaitOptions{Subject: "login", Sender: "example.org"})` polls page one for a case-insensitive match, including existing mail. It defaults to 30 seconds with a 1.5-second interval and returns `nil, nil` on expiry. Caller cancellation returns the context error.

Use `GetAccountMessageSource(ctx, accountID, messageID)` and `DownloadAccountAttachment(ctx, accountID, messageID, index)` for bytes. `MarkAccountMessageRead(ctx, accountID, messageID)` marks one message read. `ClearAccountMessages(ctx, accountID)` deletes all messages in that mailbox.

## Private SSE

```go
ctx, cancel := context.WithCancel(context.Background())
defer cancel()
err := client.CatchAll.StreamMessages(ctx, "private", "alice",
    mailtd.StreamOptions{Backfill: true}, func(msg mailtd.StreamMessage) error {
        fmt.Println(msg.ID, msg.Subject)
        return nil
    })
```

Pass an empty inbox for the entire domain. Cancel the context to interrupt reads or backoff. Callbacks run synchronously and may return an error to unsubscribe. Use a context deadline for a total time limit.

SSE uses the client's Bearer header. Use a token bound to the target workspace. API tokens ignore `X-Tenant-Id`. Summaries include the message ID, domain ID, local part, sender, subject, raw size and optional tags. Fetch details by ID when needed.

The subscription uses the client's retry budget (default 3 reconnects in total) for disconnects, server drain, HTTP 429 and 503. Authentication failures and stream errors such as `quota_exceeded` or `slow_consumer` terminate the subscription. In-stream API errors retain HTTP status 200. Check the error code. Exhaustion raises or returns an error.

Optional backfill opens the new stream first, then reads the newest 50 inbox rows, oldest first within that page. This consumes read quota and can include earlier mail. The last 512 message IDs are deduplicated. Larger gaps require reconciliation through the paginated inbox API. Backfill is off by default.

## Scoped credentials and injection

Administrators can create `catchall_scoped` tokens in personal and team workspaces. Choose `read`, `write` or `admin`. Omitting scope retains the server default of `admin`. Never send scope with `personal_full`. Keep the returned one-time token secret.

```go
issued, err := client.Tokens.Create(ctx, mailtd.CreateTokenRequest{
    Name: "CI reader", AccessMode: "catchall_scoped", Scope: "read",
})
```

For `InjectEmail` and `InjectRawEmail`, check `result.Dropped` before using `result.ID`. DROP keeps status, domain and recipient. The absent ID decodes to an empty string and is omitted on JSON encoding.

## Documentation

Full API reference, webhook signing guide, and MCP integration docs: [https://mail.td/api](https://mail.td/api).

## License

MIT — see [LICENSE](LICENSE).
