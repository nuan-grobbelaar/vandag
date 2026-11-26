package pbapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// PocketBase realtime (SSE), ported from the JS SDK's RealtimeService
// (node_modules/pocketbase/dist, SDK 0.27) with the same protocol:
//
//  1. GET /api/realtime opens a text/event-stream. Its first event is
//     PB_CONNECT; the client id is the event's id field (the SDK reads
//     lastEventId; the data also carries {"clientId": ...}, used as a fallback).
//  2. POST /api/realtime {clientId, subscriptions} with the Authorization
//     header sets the topics. The topic of a collection is "<name>/*".
//  3. Events arrive as `event: <topic>` / `data: {"action","record"}`.
//  4. A dropped stream is reopened after 200, 300, 500, 1000, 1200, 1500, then
//     every 2000 ms (the SDK's predefinedReconnectIntervals, reused for the
//     last value), the count restarting once a connection has been fully set
//     up. The SDK gives a connection attempt 15 s to receive PB_CONNECT and
//     finish the subscribe call (maxConnectTimeout); so does this.
//
// Differences from the SDK: an initial failure is retried too (the SDK rejects
// the first connect() and leaves retrying to the caller; DataContext's own
// comment says realtime must come up as soon as connectivity returns), and a
// 401/403 on the subscribe call ends the stream with an auth error instead of
// retrying for ever. The SDK sends the token only on the POST; so does this.
// The token is never put in an error or log text.

// The collections the web subscribes to (DataContext), as event.Collection
// names them.
const (
	CollectionMembers = collectionMembers
	CollectionTasks   = collectionTasks
)

// Realtime tuning, from the SDK.
const (
	connectTimeout = 15 * time.Second
	// MaxSSELine bounds one SSE line and one event's data (a task record is
	// about 1 KB): a longer one is a protocol error, not something to buffer
	// without limit.
	MaxSSELine  = 1 << 20
	eventBuffer = 16
)

var reconnectIntervals = []time.Duration{
	200 * time.Millisecond, 300 * time.Millisecond, 500 * time.Millisecond,
	1000 * time.Millisecond, 1200 * time.Millisecond, 1500 * time.Millisecond,
	2000 * time.Millisecond,
}

// ErrSSELineTooLong is returned when a line or an event exceeds the limit.
var ErrSSELineTooLong = errors.New("sse: line too long")

// EventKind says what an Event is.
type EventKind int

const (
	// EventConnected: the stream is open and the subscriptions are set. It is
	// sent after every (re)connect; events may have been missed in between, so
	// the owner should reload.
	EventConnected EventKind = iota + 1
	// EventDisconnected: the stream was lost or could not be opened. Sent once
	// per outage, not once per retry. The client keeps retrying.
	EventDisconnected
	// EventRecord: a create/update/delete of a record.
	EventRecord
	// EventAuthError: the server refused the subscription (401/403). The
	// client has stopped and the channel closes after this event.
	EventAuthError
)

// Event is one thing that happened on the stream.
type Event struct {
	Kind EventKind
	// Collection, Action and Record are set for EventRecord. Record is the
	// raw JSON of the record, to be decoded by the caller.
	Collection string
	Action     string
	Record     json.RawMessage
	// Err is the cause of an EventDisconnected, or the *APIError of an
	// EventAuthError.
	Err error
}

// Realtime is one subscription to a set of collections.
type Realtime struct {
	c      *Client
	topics []string
	httpc  *http.Client

	// Injected for tests.
	sleep          func(ctx context.Context, d time.Duration) error
	connectTimeout time.Duration
	maxLine        int
	intervals      []time.Duration
	refresh        func(ctx context.Context) error
}

// WithRefresh sets what to try once when the server refuses the subscription
// with 401/403: refresh the token (the next subscribe reads it through
// Client.CurrentToken) and connect again. Only when that fails, or the retry
// is refused again, does the stream end with an auth error.
func (r *Realtime) WithRefresh(f func(ctx context.Context) error) *Realtime {
	r.refresh = f
	return r
}

// NewRealtime prepares a subscription to the given collections (each as
// "<name>/*"). The stream uses its own http.Client: the Client's has a 30 s
// timeout that would cut an open stream.
func (c *Client) NewRealtime(collections ...string) *Realtime {
	topics := make([]string, len(collections))
	for i, name := range collections {
		topics[i] = name + "/*"
	}
	hc := &http.Client{}
	if c.HTTP != nil {
		hc.Transport = c.HTTP.Transport
		hc.CheckRedirect = c.HTTP.CheckRedirect
		hc.Jar = c.HTTP.Jar
	}
	return &Realtime{
		c: c, topics: topics, httpc: hc,
		sleep: sleepCtx, connectTimeout: connectTimeout, maxLine: MaxSSELine,
		intervals: reconnectIntervals,
	}
}

// NewDataRealtime subscribes to what DataContext subscribes to: the tasks and
// members collections (not households).
func (c *Client) NewDataRealtime() *Realtime {
	return c.NewRealtime(collectionMembers, collectionTasks)
}

// Run opens the stream and keeps it open until ctx is cancelled or the server
// refuses the subscription. Events come on the returned channel, which is
// closed when Run's goroutine has stopped (nothing is left running after
// that). The caller must keep reading, or cancel ctx.
func (r *Realtime) Run(ctx context.Context) <-chan Event {
	ch := make(chan Event, eventBuffer)
	go func() {
		defer close(ch)
		r.loop(ctx, ch)
	}()
	return ch
}

func (r *Realtime) loop(ctx context.Context, ch chan<- Event) {
	emit := func(ev Event) bool {
		select {
		case ch <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}
	attempts := 0
	announced := false // Disconnected already sent for the current outage
	refreshed := false // one token refresh per refusal, until a connection works
	for ctx.Err() == nil {
		connected := false
		err := r.session(ctx, func() bool {
			connected = true
			announced = false
			attempts = 0
			refreshed = false
			return emit(Event{Kind: EventConnected})
		}, emit)
		if ctx.Err() != nil {
			return
		}
		var ae *APIError
		if errors.As(err, &ae) && (ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden) {
			if r.refresh != nil && !refreshed {
				refreshed = true
				if r.refresh(ctx) == nil {
					continue // reconnect at once with the new token
				}
				if ctx.Err() != nil {
					return
				}
			}
			emit(Event{Kind: EventAuthError, Err: ae})
			return
		}
		if connected {
			attempts = 0
		}
		if !announced {
			announced = true
			if !emit(Event{Kind: EventDisconnected, Err: err}) {
				return
			}
		}
		d := r.intervals[min(attempts, len(r.intervals)-1)]
		attempts++
		if r.sleep(ctx, d) != nil {
			return
		}
	}
}

// session runs one connection until it ends, and returns why.
func (r *Realtime) session(ctx context.Context, onConnected func() bool, emit func(Event) bool) error {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// maxConnectTimeout: PB_CONNECT and the subscribe call must be done in time.
	var timedOut atomic.Bool
	timer := time.AfterFunc(r.connectTimeout, func() { timedOut.Store(true); cancel() })
	defer timer.Stop()
	wrap := func(err error) error {
		if timedOut.Load() && ctx.Err() == nil {
			return errors.New("realtime: connect took too long")
		}
		return err
	}

	req, err := http.NewRequestWithContext(cctx, http.MethodGet, r.c.BaseURL+"/api/realtime", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := r.httpc.Do(req)
	if err != nil {
		return wrap(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &APIError{Status: resp.StatusCode}
	}

	connected := false
	err = ReadSSE(resp.Body, r.maxLine, func(ev SSEEvent) error {
		switch {
		case ev.Event == "PB_CONNECT":
			id := ev.ID
			if id == "" {
				var d struct {
					ClientID string `json:"clientId"`
				}
				_ = json.Unmarshal([]byte(ev.Data), &d)
				id = d.ClientID
			}
			if id == "" {
				return errors.New("realtime: PB_CONNECT without a client id")
			}
			if err := r.subscribe(cctx, id); err != nil {
				return err
			}
			connected = true
			timer.Stop()
			if !onConnected() {
				return ctx.Err()
			}
		case !connected:
			// An event before the subscription is set cannot be ours.
		default:
			var d struct {
				Action string          `json:"action"`
				Record json.RawMessage `json:"record"`
			}
			if json.Unmarshal([]byte(ev.Data), &d) != nil || d.Action == "" || len(d.Record) == 0 {
				return nil // the SDK hands such an event to its listener as {}; there is nothing to apply
			}
			name, _, _ := strings.Cut(ev.Event, "/")
			if !emit(Event{Kind: EventRecord, Collection: name, Action: d.Action, Record: d.Record}) {
				return ctx.Err()
			}
		}
		return nil
	})
	if err == nil {
		err = io.EOF // the server closed the stream
	}
	return wrap(err)
}

// subscribe POSTs the topic list for clientID with the auth header.
func (r *Realtime) subscribe(ctx context.Context, clientID string) error {
	body, err := json.Marshal(map[string]any{"clientId": clientID, "subscriptions": r.topics})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.c.BaseURL+"/api/realtime", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := r.c.CurrentToken(); tok != "" { // read now: a refresh may have changed it
		req.Header.Set("Authorization", tok)
	}
	resp, err := r.httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &APIError{Status: resp.StatusCode}
	}
	return nil
}

// ---- SSE parser -------------------------------------------------------------

// SSEEvent is one dispatched event of an event stream.
type SSEEvent struct {
	// Event is the event type; "message" when the stream gave none.
	Event string
	// Data is the data lines joined with "\n".
	Data string
	// ID is the last event id the stream has set (it persists from one event
	// to the next, like EventSource.lastEventId).
	ID string
}

// ReadSSE parses an event stream (WHATWG HTML, "Server-sent events") from r and
// calls fn for each event, until r ends, fn fails, or a line (or one event's
// data) is longer than maxLine bytes, which is ErrSSELineTooLong. Lines end in
// LF, CRLF or a lone CR; comments (": ...") and keepalives are skipped; an
// event with no data lines is not dispatched; one still open when r ends is
// dropped. It returns nil at a clean end of r.
func ReadSSE(r io.Reader, maxLine int, fn func(SSEEvent) error) error {
	br := bufio.NewReaderSize(r, 4096)
	var (
		data      []byte
		hasData   bool
		eventType string
		lastID    string
		first     = true
		skipLF    bool
	)
	var line []byte
	for {
		b, err := br.ReadByte()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if skipLF { // the LF of a CRLF whose CR already ended the line
			skipLF = false
			if b == '\n' {
				continue
			}
		}
		if b != '\n' && b != '\r' {
			if len(line) >= maxLine {
				return ErrSSELineTooLong
			}
			line = append(line, b)
			continue
		}
		skipLF = b == '\r'
		l := line
		line = line[:0:0]
		if first {
			l = bytes.TrimPrefix(l, []byte("\xef\xbb\xbf")) // a BOM before the first line
			first = false
		}
		if len(l) == 0 { // blank line: dispatch
			if hasData {
				name := eventType
				if name == "" {
					name = "message"
				}
				if err := fn(SSEEvent{Event: name, Data: string(data), ID: lastID}); err != nil {
					return err
				}
			}
			data, hasData, eventType = nil, false, ""
			continue
		}
		if l[0] == ':' {
			continue // comment, also the usual keepalive
		}
		field, value, _ := bytes.Cut(l, []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(field) {
		case "event":
			eventType = string(value)
		case "data":
			if len(data)+len(value)+1 > maxLine {
				return ErrSSELineTooLong
			}
			if hasData {
				data = append(data, '\n')
			}
			data = append(data, value...)
			hasData = true
		case "id":
			if !bytes.ContainsRune(value, 0) {
				lastID = string(value)
			}
		}
		// "retry" and unknown fields are ignored.
	}
}

// String makes a *Realtime safe to print: it never shows the token.
func (r *Realtime) String() string {
	return fmt.Sprintf("realtime(%s %v)", r.c.BaseURL, r.topics)
}
