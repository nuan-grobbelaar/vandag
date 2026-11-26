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
	if c.Token != "" {
		req.Header.Set("Authorization", c.Token)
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
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &eb) == nil {
			apiErr.Code = eb.Error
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
