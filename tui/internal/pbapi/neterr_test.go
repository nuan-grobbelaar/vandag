package pbapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestNetworkErrorClassification(t *testing.T) {
	// A closed server gives a refused connection on the same address.
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()

	fiveHundred := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":"boom"}`)
	}))
	t.Cleanup(fiveHundred.Close)

	// Canceled before the request starts.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	// Server that never answers, so only the client timeout can end the call.
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) })

	tests := []struct {
		name        string
		do          func() error
		wantNetwork bool
		wantRetry   bool
		wantAPI     bool
	}{
		{
			name: "connection refused is a network failure",
			do: func() error {
				return New(closedURL).DeleteTask(context.Background(), "t1")
			},
			wantNetwork: true,
			wantRetry:   true,
		},
		{
			name: "500 is an API error, not a network failure",
			do: func() error {
				return New(fiveHundred.URL).DeleteTask(context.Background(), "t1")
			},
			wantAPI: true,
		},
		{
			name: "canceled ctx is retryable but not a network failure",
			do: func() error {
				return New(fiveHundred.URL).DeleteTask(canceledCtx, "t1")
			},
			wantRetry: true,
		},
		{
			name: "client timeout is a network failure",
			do: func() error {
				c := New(slow.URL)
				c.HTTP.Timeout = 50 * time.Millisecond
				return c.DeleteTask(context.Background(), "t1")
			},
			wantNetwork: true,
			wantRetry:   true,
		},
		{
			name: "nil error is neither",
			do:   func() error { return nil },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.do()
			if err == nil {
				if IsNetworkFailure(err) || IsRetryable(err) {
					t.Errorf("nil error classified as failure")
				}
				return
			}
			if got := IsNetworkFailure(err); got != tt.wantNetwork {
				t.Errorf("IsNetworkFailure(%v) = %v, want %v", err, got, tt.wantNetwork)
			}
			if got := IsRetryable(err); got != tt.wantRetry {
				t.Errorf("IsRetryable(%v) = %v, want %v", err, got, tt.wantRetry)
			}
			var isAPI bool
			if _, ok := asAPIError(err); ok {
				isAPI = true
			}
			if isAPI != tt.wantAPI {
				t.Errorf("is *APIError = %v, want %v (err %v)", isAPI, tt.wantAPI, err)
			}
		})
	}
}

func asAPIError(err error) (*APIError, bool) {
	var e *APIError
	ok := errors.As(err, &e)
	return e, ok
}

func TestRequestNotSent(t *testing.T) {
	dns := &url.Error{Op: "Post", Err: &net.DNSError{Err: "no such host", Name: "x"}}
	refused := &url.Error{Op: "Post", Err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}}
	reset := &url.Error{Op: "Post", Err: &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}}
	timeout := &url.Error{Op: "Post", Err: context.DeadlineExceeded}
	for _, c := range []struct {
		err  error
		want bool
	}{{dns, true}, {refused, true}, {reset, false}, {timeout, false}, {errors.New("x"), false}, {&APIError{Status: 500}, false}} {
		if got := RequestNotSent(c.err); got != c.want {
			t.Errorf("%v: got %v", c.err, got)
		}
	}
}
