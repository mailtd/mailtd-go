package mailtd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// APIError represents a unified Mail.td API v2 error response.
type APIError struct {
	Status     int             `json:"status"`
	Code       string          `json:"error"`
	Message    string          `json:"message"`
	RequestID  string          `json:"request_id,omitempty"`
	Details    json.RawMessage `json:"details,omitempty"`
	Headers    http.Header     `json:"-"`
	RetryAfter time.Duration   `json:"-"`
}

func (e *APIError) Error() string {
	if e.RequestID != "" {
		return fmt.Sprintf("[HTTP %d] %s: %s (request_id=%s)", e.Status, e.Code, e.Message, e.RequestID)
	}
	return fmt.Sprintf("[HTTP %d] %s: %s", e.Status, e.Code, e.Message)
}

// AsAPIError extracts an *APIError from err if present.
func AsAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}

type errorEnvelopeWire struct {
	Error     string          `json:"error"`
	Code      string          `json:"code"`
	Message   string          `json:"message"`
	RequestID string          `json:"request_id"`
	Details   json.RawMessage `json:"details"`
}

func parseErrorResponse(status int, body []byte, headers http.Header, retryAfter time.Duration) *APIError {
	apiErr := &APIError{
		Status:     status,
		Code:       fmt.Sprintf("http_%d", status),
		Message:    http.StatusText(status),
		RequestID:  headers.Get("X-Request-Id"),
		Headers:    headers.Clone(),
		RetryAfter: retryAfter,
	}
	if apiErr.Message == "" {
		apiErr.Message = fmt.Sprintf("HTTP %d", status)
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return apiErr
	}

	var env errorEnvelopeWire
	if err := json.Unmarshal(body, &env); err == nil {
		if env.Error != "" {
			apiErr.Code = env.Error
		} else if env.Code != "" {
			apiErr.Code = env.Code
		}
		if env.Message != "" {
			apiErr.Message = env.Message
		} else if apiErr.Code != fmt.Sprintf("http_%d", status) {
			apiErr.Message = apiErr.Code
		}
		if env.RequestID != "" {
			apiErr.RequestID = env.RequestID
		}
		if len(env.Details) > 0 && string(env.Details) != "null" {
			apiErr.Details = append(json.RawMessage(nil), env.Details...)
		}
		return apiErr
	}

	apiErr.Message = trimmed
	return apiErr
}
