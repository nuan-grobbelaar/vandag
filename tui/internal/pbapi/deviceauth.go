package pbapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// DeviceStart is the server's answer to POST /api/vandag/device/start.
// DeviceCode is secret: it goes only in the /token request body, never in a URL.
type DeviceStart struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"` // seconds
	Interval                int    `json:"interval"`   // seconds
}

// AuthResult is the server's answer to a successful token or refresh call.
type AuthResult struct {
	Token  string          `json:"token"`
	Record json.RawMessage `json:"record"`
}

var (
	ErrDenied       = errors.New("pbapi: sign-in was denied")
	ErrExpired      = errors.New("pbapi: device code expired")
	ErrInvalidGrant = errors.New("pbapi: unknown device code")
	ErrUnauthorized = errors.New("pbapi: not signed in or token rejected")
)

const (
	maxDeviceNameLen = 64
	defaultInterval  = 5 * time.Second
	slowDownStep     = 5 * time.Second // RFC 8628 section 3.5
	fallbackHostname = "vandag-tui"
)

// StartDeviceAuth asks the server for a device and user code. An empty
// deviceName defaults to the hostname, truncated to 64 characters.
func (c *Client) StartDeviceAuth(ctx context.Context, deviceName string) (*DeviceStart, error) {
	if deviceName == "" {
		deviceName = c.defaultDeviceName()
	}
	var out DeviceStart
	err := c.do(ctx, http.MethodPost, "/api/vandag/device/start",
		map[string]string{"device_name": deviceName}, &out)
	if err != nil {
		return nil, err
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return nil, errors.New("pbapi: start response missing codes")
	}
	return &out, nil
}

func (c *Client) defaultDeviceName() string {
	h, err := c.hostname()
	if err != nil || h == "" {
		h = fallbackHostname
	}
	if r := []rune(h); len(r) > maxDeviceNameLen {
		h = string(r[:maxDeviceNameLen])
	}
	return h
}

// PollDeviceToken polls /token until it gets a token, hits a terminal error,
// ctx is cancelled, or s.ExpiresIn seconds have passed (ErrExpired).
// authorization_pending waits Interval; slow_down adds 5 s to Interval.
func (c *Client) PollDeviceToken(ctx context.Context, s *DeviceStart) (*AuthResult, error) {
	if s == nil || s.DeviceCode == "" {
		return nil, errors.New("pbapi: missing device code")
	}
	interval := time.Duration(s.Interval) * time.Second
	if interval <= 0 {
		interval = defaultInterval
	}
	deadline := c.now().Add(time.Duration(s.ExpiresIn) * time.Second)
	body := map[string]string{"device_code": s.DeviceCode}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !c.now().Before(deadline) {
			return nil, ErrExpired
		}

		var res AuthResult
		err := c.do(ctx, http.MethodPost, "/api/vandag/device/token", body, &res)
		if err == nil {
			if res.Token == "" {
				return nil, errors.New("pbapi: token response had no token")
			}
			return &res, nil
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			return nil, err // transport error or ctx cancellation
		}
		switch apiErr.Code {
		case "authorization_pending":
		case "slow_down":
			interval += slowDownStep
		case "access_denied":
			return nil, ErrDenied
		case "expired_token":
			return nil, ErrExpired
		case "invalid_grant":
			return nil, ErrInvalidGrant
		default:
			return nil, err
		}

		wait := interval
		if remaining := deadline.Sub(c.now()); remaining < wait {
			wait = remaining // wake at the deadline, then return ErrExpired
		}
		if err := c.sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// Refresh exchanges the current token for a new one via auth-refresh.
// A 401 from the server returns ErrUnauthorized.
func (c *Client) Refresh(ctx context.Context) (*AuthResult, error) {
	if c.CurrentToken() == "" {
		return nil, ErrUnauthorized
	}
	var res AuthResult
	err := c.do(ctx, http.MethodPost, "/api/collections/users/auth-refresh", nil, &res)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if res.Token == "" {
		return nil, errors.New("pbapi: refresh response had no token")
	}
	return &res, nil
}
