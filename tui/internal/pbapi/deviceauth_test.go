package pbapi

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStartDeviceAuth(t *testing.T) {
	tests := []struct {
		name        string
		deviceName  string
		hostname    string
		hostErr     error
		startStatus int
		startCode   string
		wantSent    string
		wantCode    string // expected APIError.Code when non-empty
		wantOK      bool
	}{
		{name: "success with explicit name", deviceName: "my-laptop", startStatus: 200, wantSent: "my-laptop", wantOK: true},
		{name: "empty name defaults to hostname", hostname: "studio.local", startStatus: 200, wantSent: "studio.local", wantOK: true},
		{name: "hostname truncated to 64 chars", hostname: strings.Repeat("h", 70), startStatus: 200, wantSent: strings.Repeat("h", 64), wantOK: true},
		{name: "hostname error falls back", hostErr: errors.New("no host"), startStatus: 200, wantSent: "vandag-tui", wantOK: true},
		{name: "invalid_request", deviceName: strings.Repeat("x", 80), startStatus: 400, startCode: "invalid_request", wantSent: strings.Repeat("x", 80), wantCode: "invalid_request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeServer(t)
			f.startStatus = tt.startStatus
			f.startCode = tt.startCode
			c, _ := newTestClient(f)
			c.hostname = func() (string, error) { return tt.hostname, tt.hostErr }

			got, err := c.StartDeviceAuth(context.Background(), tt.deviceName)
			if f.deviceName[0] != tt.wantSent {
				t.Fatalf("device_name sent = %q, want %q", f.deviceName[0], tt.wantSent)
			}
			if tt.wantCode != "" {
				var apiErr *APIError
				if !errors.As(err, &apiErr) || apiErr.Code != tt.wantCode {
					t.Fatalf("err = %v, want APIError code %q", err, tt.wantCode)
				}
				if got != nil {
					t.Fatalf("got %+v with error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.DeviceCode != "DEV-CODE-SECRET" || got.UserCode != "WDJB-MJHT" ||
				got.VerificationURI != "https://vandag.test/link" ||
				got.VerificationURIComplete != "https://vandag.test/link?code=WDJB-MJHT" ||
				got.ExpiresIn != 600 || got.Interval != 5 {
				t.Fatalf("unexpected DeviceStart: %+v", got)
			}
		})
	}
}

func TestPollDeviceToken(t *testing.T) {
	pending := reply{status: 400, code: "authorization_pending"}
	slow := reply{status: 400, code: "slow_down"}
	ok := reply{status: 200}
	tests := []struct {
		name      string
		replies   []reply
		interval  int
		expiresIn int
		wantErr   error
		wantCode  string // expected APIError.Code for unknown errors
		wantOK    bool
		wantCalls int
		wantWaits []time.Duration
	}{
		{name: "pending then success", replies: []reply{pending, pending, ok}, interval: 5, expiresIn: 600,
			wantOK: true, wantCalls: 3, wantWaits: []time.Duration{5 * time.Second, 5 * time.Second}},
		{name: "slow_down raises interval by 5s", replies: []reply{slow, ok}, interval: 5, expiresIn: 600,
			wantOK: true, wantCalls: 2, wantWaits: []time.Duration{10 * time.Second}},
		{name: "repeated slow_down keeps adding 5s", replies: []reply{slow, slow, ok}, interval: 5, expiresIn: 600,
			wantOK: true, wantCalls: 3, wantWaits: []time.Duration{10 * time.Second, 15 * time.Second}},
		{name: "slow_down persists across pending", replies: []reply{slow, pending, ok}, interval: 5, expiresIn: 600,
			wantOK: true, wantCalls: 3, wantWaits: []time.Duration{10 * time.Second, 10 * time.Second}},
		{name: "zero interval uses 5s default", replies: []reply{pending, ok}, interval: 0, expiresIn: 600,
			wantOK: true, wantCalls: 2, wantWaits: []time.Duration{5 * time.Second}},
		{name: "access_denied", replies: []reply{reply{status: 400, code: "access_denied"}}, interval: 5, expiresIn: 600,
			wantErr: ErrDenied, wantCalls: 1},
		{name: "expired_token", replies: []reply{pending, reply{status: 400, code: "expired_token"}}, interval: 5, expiresIn: 600,
			wantErr: ErrExpired, wantCalls: 2, wantWaits: []time.Duration{5 * time.Second}},
		{name: "invalid_grant", replies: []reply{reply{status: 400, code: "invalid_grant"}}, interval: 5, expiresIn: 600,
			wantErr: ErrInvalidGrant, wantCalls: 1},
		{name: "unknown error code is returned as-is", replies: []reply{reply{status: 400, code: "boom"}}, interval: 5, expiresIn: 600,
			wantCode: "boom", wantCalls: 1},
		{name: "ExpiresIn deadline stops polling", replies: []reply{pending}, interval: 5, expiresIn: 12,
			wantErr: ErrExpired, wantCalls: 3,
			wantWaits: []time.Duration{5 * time.Second, 5 * time.Second, 2 * time.Second}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeServer(t)
			f.tokenReplies = tt.replies
			c, clk := newTestClient(f)
			s := &DeviceStart{DeviceCode: "DEV-CODE-SECRET", UserCode: "WDJB-MJHT", Interval: tt.interval, ExpiresIn: tt.expiresIn}

			res, err := c.PollDeviceToken(context.Background(), s)

			if f.tokenCallCount() != tt.wantCalls {
				t.Fatalf("token calls = %d, want %d", f.tokenCallCount(), tt.wantCalls)
			}
			if !reflect.DeepEqual(clk.sleeps, tt.wantWaits) {
				t.Fatalf("waits = %v, want %v", clk.sleeps, tt.wantWaits)
			}
			for _, body := range f.tokenBodies {
				if len(body) != 1 || body["device_code"] != "DEV-CODE-SECRET" {
					t.Fatalf("token body = %v, want only device_code", body)
				}
			}
			switch {
			case tt.wantOK:
				if err != nil || res == nil || res.Token != "TOKEN-VALUE-XYZ" {
					t.Fatalf("got (%+v, %v), want token", res, err)
				}
				if !strings.Contains(string(res.Record), "pat@example.com") {
					t.Fatalf("record not preserved: %s", res.Record)
				}
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) || res != nil {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
			default:
				var apiErr *APIError
				if !errors.As(err, &apiErr) || apiErr.Code != tt.wantCode {
					t.Fatalf("err = %v, want APIError code %q", err, tt.wantCode)
				}
			}
		})
	}
}

func TestPollDeviceTokenNoDeviceCode(t *testing.T) {
	f := newFakeServer(t)
	c, _ := newTestClient(f)
	if _, err := c.PollDeviceToken(context.Background(), &DeviceStart{}); err == nil {
		t.Fatal("expected error for empty device code")
	}
	if f.tokenCallCount() != 0 {
		t.Fatal("polled without a device code")
	}
}

func TestPollDeviceTokenEmptyToken(t *testing.T) {
	f := newFakeServer(t)
	f.tokenReplies = []reply{{noToken: true}}
	c, _ := newTestClient(f)
	res, err := c.PollDeviceToken(context.Background(), &DeviceStart{DeviceCode: "d", Interval: 1, ExpiresIn: 60})
	if err == nil || res != nil {
		t.Fatalf("got (%+v, %v), want error for token-less success", res, err)
	}
}

func TestPollDeviceTokenCancel(t *testing.T) {
	t.Run("already cancelled", func(t *testing.T) {
		f := newFakeServer(t)
		f.tokenReplies = []reply{{status: 400, code: "authorization_pending"}}
		c, _ := newTestClient(f)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := c.PollDeviceToken(ctx, &DeviceStart{DeviceCode: "d", Interval: 5, ExpiresIn: 600})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if f.tokenCallCount() != 0 {
			t.Fatalf("polled %d times after cancel", f.tokenCallCount())
		}
	})

	t.Run("cancelled while waiting", func(t *testing.T) {
		f := newFakeServer(t)
		f.tokenReplies = []reply{{status: 400, code: "authorization_pending"}}
		c, _ := newTestClient(f)
		ctx, cancel := context.WithCancel(context.Background())
		c.sleep = func(ctx context.Context, d time.Duration) error {
			cancel()
			return ctx.Err()
		}
		_, err := c.PollDeviceToken(ctx, &DeviceStart{DeviceCode: "d", Interval: 5, ExpiresIn: 600})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if f.tokenCallCount() != 1 {
			t.Fatalf("token calls = %d, want 1", f.tokenCallCount())
		}
	})

	t.Run("real timer honours deadline", func(t *testing.T) {
		f := newFakeServer(t)
		f.tokenReplies = []reply{{status: 400, code: "authorization_pending"}}
		c := New(f.srv.URL) // real clock and sleep
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := c.PollDeviceToken(ctx, &DeviceStart{DeviceCode: "d", Interval: 60, ExpiresIn: 600})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("waited %v; sleep ignored ctx", elapsed)
		}
	})
}

func TestRefresh(t *testing.T) {
	tests := []struct {
		name        string
		token       string
		refreshCode int
		wantErr     error
		wantReqs    int
	}{
		{name: "success sends token and returns new one", token: "OLD-TOKEN", wantReqs: 1},
		{name: "401 is ErrUnauthorized", token: "OLD-TOKEN", refreshCode: 401, wantErr: ErrUnauthorized, wantReqs: 1},
		{name: "no token means ErrUnauthorized without a request", token: "", wantErr: ErrUnauthorized, wantReqs: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeServer(t)
			f.refreshCode = tt.refreshCode
			c, _ := newTestClient(f)
			c.Token = tt.token

			res, err := c.Refresh(context.Background())
			if len(f.refreshAuth) != tt.wantReqs {
				t.Fatalf("requests = %d, want %d", len(f.refreshAuth), tt.wantReqs)
			}
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || res != nil {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if f.refreshAuth[0] != tt.token {
				t.Fatalf("Authorization = %q, want %q", f.refreshAuth[0], tt.token)
			}
			if res.Token != "REFRESHED-TOKEN" {
				t.Fatalf("token = %q", res.Token)
			}
		})
	}
}
