// Package pbapi is a small PocketBase REST client for vandag-tui.
package pbapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	defaultTimeout = 30 * time.Second
	// 32 MiB: a 500-record task page with long markdown notes can far
	// exceed 1 MiB, and a truncated page fails to decode.
	maxResponseBytes = 32 << 20
)

// Client talks to one PocketBase server.
type Client struct {
	// BaseURL is the server origin, without a trailing slash.
	BaseURL string
	HTTP    *http.Client
	// Token is the raw PocketBase auth token sent in the Authorization
	// header. Empty when signed out.
	Token string
	tokMu sync.RWMutex // guards Token once requests run concurrently (see SetToken)

	// Injected for tests; New sets the real implementations.
	now      func() time.Time
	sleep    func(ctx context.Context, d time.Duration) error
	hostname func() (string, error)
}

// New returns a client for baseURL with a 30 s HTTP timeout.
func New(baseURL string) *Client {
	return &Client{
		BaseURL:  strings.TrimRight(baseURL, "/"),
		HTTP:     &http.Client{Timeout: defaultTimeout},
		now:      time.Now,
		sleep:    sleepCtx,
		hostname: os.Hostname,
	}
}

// APIError is a non-2xx response. Code is the value of the "error" field in
// the JSON body, or empty when the body had none.
type APIError struct {
	Status int
	Code   string
	// Message is the "message" of the body (PocketBase's own errors and the
	// households route say what was wrong there). It is server text: sanitise
	// it before showing it.
	Message string
	// Fields are the per-field validation errors of a 400, from PocketBase's
	// {"data": {"<field>": {"code": "validation_...", "message": "..."}}}.
	Fields map[string]FieldError
}

// FieldError is one field's validation failure in a 400 response.
type FieldError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// IDExists reports whether this is the 400 PocketBase answers a create whose
// client-chosen id is already taken: a validation error on the id field,
// code validation_not_unique (older releases also say validation_pk_...).
func (e *APIError) IDExists() bool {
	if e == nil || e.Status != 400 {
		return false
	}
	f, ok := e.Fields["id"]
	return ok && (f.Code == "validation_not_unique" || strings.HasPrefix(f.Code, "validation_pk"))
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("pocketbase: HTTP %d", e.Status)
	}
	return fmt.Sprintf("pocketbase: HTTP %d: %s", e.Status, e.Code)
}

// do sends a JSON request. A non-nil body is marshalled as JSON. A 2xx
// response is decoded into out when out is non-nil. Any other status becomes
// an *APIError built from the {"error": "..."} body.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := c.CurrentToken(); tok != "" {
		req.Header.Set("Authorization", tok)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		apiErr := &APIError{Status: resp.StatusCode}
		var eb struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &eb) == nil {
			apiErr.Code, apiErr.Message = eb.Error, eb.Message
		}
		var db struct {
			Data map[string]FieldError `json:"data"`
		}
		if json.Unmarshal(data, &db) == nil { // a body of another shape just has no fields
			apiErr.Fields = db.Data
		}
		return apiErr
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("pocketbase: decode response: %w", err)
		}
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// CurrentToken is the token to send now. Use it, not the Token field, from a
// goroutine that can run while SetToken does.
func (c *Client) CurrentToken() string {
	c.tokMu.RLock()
	defer c.tokMu.RUnlock()
	return c.Token
}

// SetToken replaces the token (after a refresh) safely for concurrent users.
func (c *Client) SetToken(t string) {
	c.tokMu.Lock()
	c.Token = t
	c.tokMu.Unlock()
}

// SwapToken sets the token to next only if it is still prev, and says whether
// it did. A refresh uses it so that a token replaced meanwhile (another
// account signed in) is never overwritten by the refresh of the old one.
func (c *Client) SwapToken(prev, next string) bool {
	c.tokMu.Lock()
	defer c.tokMu.Unlock()
	if c.Token != prev {
		return false
	}
	c.Token = next
	return true
}
