package mailtd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// StreamMessage is the compact private SSE payload, not a full inbox row.
type StreamMessage struct {
	ID        string   `json:"id"`
	DomainID  int64    `json:"domain_id"`
	LocalPart string   `json:"local_part"`
	Sender    string   `json:"sender"`
	Subject   string   `json:"subject"`
	RawSize   int      `json:"raw_size"`
	Tags      []string `json:"tags,omitempty"`
}

type StreamOptions struct {
	// Backfill emits unseen messages from the newest 50 rows on reconnect.
	Backfill bool
}

// StreamMessages blocks until cancellation, a callback error, terminal event or reconnect exhaustion.
func (s *CatchAllService) StreamMessages(ctx context.Context, domain, inbox string, opts StreamOptions, onMessage func(StreamMessage) error) error {
	if onMessage == nil {
		return errors.New("missing SSE callback")
	}
	c := s.client
	path := "/domains/" + url.PathEscape(domain) + "/stream"
	if inbox != "" {
		path += "/" + escapeInboxSegment(inbox)
	}
	seen := make(map[string]bool)
	var recent [512]string
	pos := 0
	emit := func(msg StreamMessage) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if msg.ID == "" {
			return errors.New("missing SSE message id")
		}
		if seen[msg.ID] {
			return nil
		}
		delete(seen, recent[pos])
		recent[pos] = msg.ID
		pos = (pos + 1) % len(recent)
		seen[msg.ID] = true
		return onMessage(msg)
	}
	connected := false
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.buildURL(path, nil), nil)
		if err != nil {
			return err
		}
		c.setHeaders(req, "text/event-stream")
		delay, _ := c.computeRetryDelay(nil, attempt)
		resp, err := c.httpClient.Do(req)
		if err == nil {
			retry := false
			if resp.StatusCode != http.StatusOK {
				body, readErr := io.ReadAll(io.LimitReader(resp.Body, 65536))
				resp.Body.Close()
				if readErr != nil {
					return readErr
				}
				retry = resp.StatusCode == 429 || resp.StatusCode == 503
				var hint time.Duration
				delay, hint = c.computeRetryDelay(resp.Header, attempt)
				err = parseErrorResponse(resp.StatusCode, body, resp.Header, hint)
			} else {
				retry, err = s.consumeStream(req.Context(), resp, domain, inbox, connected && opts.Backfill, emit, &delay)
				connected = true
			}
			if !retry {
				return err
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt >= c.maxRetries {
			return err
		}
		if err := c.sleepFn(ctx, min(delay, c.maxBackoff)); err != nil {
			return err
		}
	}
}

func (s *CatchAllService) consumeStream(ctx context.Context, resp *http.Response, domain, inbox string, backfill bool, emit func(StreamMessage) error, delay *time.Duration) (bool, error) {
	defer resp.Body.Close()
	media, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(media), "text/event-stream") {
		return false, errors.New("expected text/event-stream")
	}
	if backfill {
		page, err := s.ListMessages(ctx, domain, inbox, &InboxListOptions{Limit: 50, Sort: "descending"})
		if err != nil {
			return false, err
		}
		for i := len(page.Msgs) - 1; i >= 0; i-- {
			m := page.Msgs[i]
			if err := emit(StreamMessage{
				ID: m.ID, DomainID: m.DomainID, LocalPart: m.To, Sender: m.From,
				Subject: m.Subject, RawSize: m.RawSize, Tags: m.Tags,
			}); err != nil {
				return false, err
			}
		}
	}
	return readEvents(resp.Body, emit, delay, s.client.maxBackoff)
}

// Only transport failures and explicit drain events request a reconnect.
func readEvents(r io.Reader, emit func(StreamMessage) error, delay *time.Duration, maxDelay time.Duration) (bool, error) {
	scanner := bufio.NewScanner(r)
	event := "message"
	var data []byte
	for scanner.Scan() {
		line := scanner.Text()
		if len(data)+len(line) > 65536 {
			return false, errors.New("SSE frame too large")
		}
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			data = append(data, line[5:]...)
			data = append(data, '\n')
		case line == "":
			if len(data) == 0 {
				event = "message"
				continue
			}
			switch event {
			case "message":
				var msg StreamMessage
				if err := json.Unmarshal(data, &msg); err != nil {
					return false, err
				}
				if err := emit(msg); err != nil {
					return false, err
				}
			case "reconnect":
				var hint struct {
					RetryMS *int64 `json:"retry_ms"`
				}
				if err := json.Unmarshal(data, &hint); err != nil {
					return false, err
				}
				if hint.RetryMS != nil && *hint.RetryMS >= 0 {
					*delay = time.Duration(min(*hint.RetryMS, maxDelay.Milliseconds())) * time.Millisecond
				}
				return true, errors.New("SSE reconnect requested")
			case "error", "quota_exceeded":
				apiErr := parseErrorResponse(200, data, nil, 0)
				if apiErr.Code == "http_200" {
					apiErr.Code = event
				}
				return false, apiErr
			}
			event = "message"
			data = data[:0]
		}
	}
	if err := scanner.Err(); err != nil {
		return true, fmt.Errorf("SSE read: %w", err)
	}
	return true, io.ErrUnexpectedEOF
}
