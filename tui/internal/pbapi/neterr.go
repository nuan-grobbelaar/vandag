package pbapi

import (
	"context"
	"errors"
	"net"
	"net/url"
)

// Ported from src/data/networkError.ts.
//
// The TS checks ClientResponseError.status === 0 (no response at all) and
// !isAbort. In Go, "no response at all" is a transport failure from
// http.Client.Do, which comes back as a *url.Error wrapping a net.Error
// (dial, DNS, refused, client timeout). A server reply of any status is an
// *APIError, never a network failure. A canceled context is excluded because
// the caller caused it, as isAbort is in the TS.
//
// IsRetryable mirrors isRetryableFailure: a network failure, or an aborted
// request (cancel or deadline). Replays that fail this way stay queued in the
// TS and should here too.

// IsNetworkFailure reports whether err means the request got no HTTP response.
func IsNetworkFailure(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var ue *url.Error
	if !errors.As(err, &ue) {
		// Decode errors, body-read errors, and so on: a response did arrive.
		return false
	}
	// Dial, DNS, connection refused, TLS handshake, and the client's own
	// timeout are all net.Error values. A context deadline arrives as
	// context.DeadlineExceeded, which also implements net.Error.
	var ne net.Error
	return errors.As(ue.Err, &ne)
}

// IsRetryable reports whether a failed request should be kept and tried again
// later: a network failure, or a canceled or deadline-exceeded context.
func IsRetryable(err error) bool {
	if IsNetworkFailure(err) {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// RequestNotSent reports whether err proves the request never reached the
// server: the connection could not even be made (DNS failure, connection
// refused, no route). A timeout, a reset or a cancelled context says nothing
// about whether the server stored the write, so it is not "not sent".
func RequestNotSent(err error) bool {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return false
	}
	var dns *net.DNSError
	if errors.As(ue.Err, &dns) {
		return !dns.IsTimeout
	}
	var op *net.OpError
	return errors.As(ue.Err, &op) && op.Op == "dial" && !op.Timeout()
}
