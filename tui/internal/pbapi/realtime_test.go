package pbapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- SSE parser -------------------------------------------------------------

func parseAll(t *testing.T, in string, max int) ([]SSEEvent, error) {
	t.Helper()
	var got []SSEEvent
	err := ReadSSE(strings.NewReader(in), max, func(e SSEEvent) error { got = append(got, e); return nil })
	return got, err
}

func TestSSEMultiLineData(t *testing.T) {
	got, err := parseAll(t, "event: x\ndata: one\ndata: two\ndata:\ndata: four\n\n", 1024)
	if err != nil {
		t.Fatal(err)
	}
	want := []SSEEvent{{Event: "x", Data: "one\ntwo\n\nfour"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestSSELineEndings(t *testing.T) {
	for name, in := range map[string]string{
		"crlf":     "event: a\r\ndata: 1\r\n\r\nevent: b\r\ndata: 2\r\n\r\n",
		"cr":       "event: a\rdata: 1\r\revent: b\rdata: 2\r\r",
		"lf":       "event: a\ndata: 1\n\nevent: b\ndata: 2\n\n",
		"mixed":    "event: a\r\ndata: 1\n\revent: b\ndata: 2\r\n\n",
		"bom":      "\xef\xbb\xbfevent: a\ndata: 1\n\nevent: b\ndata: 2\n\n",
		"no-space": "event:a\ndata:1\n\nevent:b\ndata:2\n\n",
	} {
		got, err := parseAll(t, in, 1024)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := []SSEEvent{{Event: "a", Data: "1"}, {Event: "b", Data: "2"}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %#v, want %#v", name, got, want)
		}
	}
}

func TestSSECommentsKeepalivesAndIDs(t *testing.T) {
	in := ": hello\n\n" + // a comment then a blank line: nothing to dispatch
		"\n\n" + // bare keepalive blank lines
		"id: 42\nretry: 3000\nunknown: field\n: comment in the middle\ndata: x\n\n" +
		"data: y\n\n" // id persists, like lastEventId
	got, err := parseAll(t, in, 1024)
	if err != nil {
		t.Fatal(err)
	}
	want := []SSEEvent{{Event: "message", Data: "x", ID: "42"}, {Event: "message", Data: "y", ID: "42"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestSSEEventWithoutDataAndTruncatedTail(t *testing.T) {
	got, err := parseAll(t, "event: nodata\n\ndata: ok\n\ndata: unterminated", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Data != "ok" {
		t.Fatalf("got %#v", got)
	}
}

func TestSSEOversizedLineRejected(t *testing.T) {
	_, err := parseAll(t, "data: "+strings.Repeat("x", 200)+"\n\n", 100)
	if !errors.Is(err, ErrSSELineTooLong) {
		t.Fatalf("long line: err = %v", err)
	}
	// Each line is small but the event's data adds up.
	_, err = parseAll(t, strings.Repeat("data: "+strings.Repeat("y", 40)+"\n", 5)+"\n", 100)
	if !errors.Is(err, ErrSSELineTooLong) {
		t.Fatalf("long event: err = %v", err)
	}
	// A line with no terminator at all is still bounded.
	_, err = parseAll(t, strings.Repeat("z", 1000), 100)
	if !errors.Is(err, ErrSSELineTooLong) {
		t.Fatalf("unterminated: err = %v", err)
	}
	// Exactly at the limit is fine.
	if _, err = parseAll(t, "data: "+strings.Repeat("x", 94)+"\n\n", 100); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
}

func TestSSEPartialReadsAcrossChunks(t *testing.T) {
	stream := "event: vandag_tasks/*\r\nid: c1\r\ndata: {\"action\":\"create\",\r\ndata: \"n\":1}\r\n\r\n: ka\r\n\r\nevent: b\r\ndata: 2\r\n\r\n"
	pr, pw := io.Pipe()
	go func() {
		for i := 0; i < len(stream); i++ { // one byte per write: every split point
			if _, err := pw.Write([]byte{stream[i]}); err != nil {
				return
			}
		}
		pw.Close()
	}()
	var got []SSEEvent
	if err := ReadSSE(pr, 1024, func(e SSEEvent) error { got = append(got, e); return nil }); err != nil {
		t.Fatal(err)
	}
	want := []SSEEvent{
		{Event: "vandag_tasks/*", Data: "{\"action\":\"create\",\n\"n\":1}", ID: "c1"},
		{Event: "b", Data: "2", ID: "c1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestSSEStopsOnCallbackErrorAndReadError(t *testing.T) {
	boom := errors.New("boom")
	err := ReadSSE(strings.NewReader("data: a\n\ndata: b\n\n"), 100, func(SSEEvent) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	pr, pw := io.Pipe()
	go func() { pw.Write([]byte("data: a")); pw.CloseWithError(boom) }()
	if err := ReadSSE(pr, 100, func(SSEEvent) error { return nil }); !errors.Is(err, boom) {
		t.Fatalf("read error: %v", err)
	}
}

// ---- client against an httptest server ------------------------------------

// sseServer is a fake PocketBase realtime endpoint. Each GET is one
// connection; script(n, conn) drives connection n (1-based).
type sseServer struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	gets       int
	subs       []subReq
	subStatus  int             // 0 = 204
	subFn      func(n int) int // status of the n-th subscribe (1-based), if set
	subAuthHdr []string
	script     func(n int, w http.ResponseWriter, r *http.Request)
}

type subReq struct {
	ClientID      string   `json:"clientId"`
	Subscriptions []string `json:"subscriptions"`
}

func newSSEServer(t *testing.T) *sseServer {
	s := &sseServer{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/realtime", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.gets++
		n := s.gets
		script := s.script
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		script(n, w, r)
	})
	mux.HandleFunc("POST /api/realtime", func(w http.ResponseWriter, r *http.Request) {
		var b subReq
		_ = json.NewDecoder(r.Body).Decode(&b)
		s.mu.Lock()
		s.subs = append(s.subs, b)
		s.subAuthHdr = append(s.subAuthHdr, r.Header.Get("Authorization"))
		st := s.subStatus
		if s.subFn != nil {
			st = s.subFn(len(s.subs))
		}
		s.mu.Unlock()
		if st != 0 {
			w.WriteHeader(st)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *sseServer) getCount() int { s.mu.Lock(); defer s.mu.Unlock(); return s.gets }
func (s *sseServer) subscriptions() []subReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]subReq(nil), s.subs...)
}

func flush(w http.ResponseWriter) { w.(http.Flusher).Flush() }

// holdOpen writes the PB_CONNECT event for client id and then blocks until the
// client goes away, optionally after writing more raw stream text.
func connectThen(id, more string, w http.ResponseWriter, r *http.Request, hold bool) {
	fmt.Fprintf(w, "id: %s\nevent: PB_CONNECT\ndata: {\"clientId\":%q}\n\n", id, id)
	fmt.Fprint(w, more)
	flush(w)
	if hold {
		<-r.Context().Done()
	}
}

func recv(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("channel closed")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	return Event{}
}

func newRT(s *sseServer, token string) *Realtime {
	c := New(s.srv.URL)
	c.Token = token
	rt := c.NewDataRealtime()
	return rt
}

func TestRealtimeSubscribesAndDecodesEvents(t *testing.T) {
	s := newSSEServer(t)
	s.script = func(n int, w http.ResponseWriter, r *http.Request) {
		connectThen("client-1", ""+
			": keepalive\n\n"+
			"event: vandag_tasks/*\ndata: {\"action\":\"create\",\"record\":{\"id\":\"t9\",\"title\":\"New\"}}\n\n"+
			"event: vandag_members/*\ndata: {\"action\":\"update\",\"record\":{\"id\":\"m2\",\"name\":\"Mick\"}}\n\n"+
			"event: vandag_tasks/*\ndata: not json\n\n"+
			"event: vandag_tasks/*\ndata: {\"action\":\"delete\",\"record\":{\"id\":\"t1\"}}\n\n", w, r, true)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := newRT(s, "SECRET-TOKEN").Run(ctx)

	if ev := recv(t, ch); ev.Kind != EventConnected {
		t.Fatalf("first event = %+v", ev)
	}
	subs := s.subscriptions()
	if len(subs) != 1 || subs[0].ClientID != "client-1" ||
		!reflect.DeepEqual(subs[0].Subscriptions, []string{"vandag_members/*", "vandag_tasks/*"}) {
		t.Fatalf("subscribe body = %+v", subs)
	}
	if h := s.subAuthHdr[0]; h != "SECRET-TOKEN" {
		t.Fatalf("Authorization = %q", h)
	}
	type rec struct{ coll, action, id string }
	var got []rec
	for i := 0; i < 3; i++ {
		ev := recv(t, ch)
		if ev.Kind != EventRecord {
			t.Fatalf("event %d = %+v", i, ev)
		}
		var r struct{ ID string }
		_ = json.Unmarshal(ev.Record, &r)
		got = append(got, rec{ev.Collection, ev.Action, strings.ToLower(r.ID)})
	}
	want := []rec{{"vandag_tasks", "create", "t9"}, {"vandag_members", "update", "m2"}, {"vandag_tasks", "delete", "t1"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("records = %+v, want %+v", got, want)
	}
}

func TestRealtimeClientIDFromDataWhenNoID(t *testing.T) {
	s := newSSEServer(t)
	s.script = func(n int, w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "event: PB_CONNECT\ndata: {\"clientId\":\"from-data\"}\n\n")
		flush(w)
		<-r.Context().Done()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := newRT(s, "t").Run(ctx)
	if ev := recv(t, ch); ev.Kind != EventConnected {
		t.Fatalf("got %+v", ev)
	}
	if subs := s.subscriptions(); len(subs) != 1 || subs[0].ClientID != "from-data" {
		t.Fatalf("subs = %+v", subs)
	}
}

func TestRealtimeReconnectsWithBackoffAndResubscribes(t *testing.T) {
	s := newSSEServer(t)
	s.script = func(n int, w http.ResponseWriter, r *http.Request) {
		switch n {
		case 1: // connects, then the server closes it
			connectThen("c1", "", w, r, false)
		case 2, 3, 4: // refused three times
			w.WriteHeader(http.StatusServiceUnavailable)
		case 5: // comes back, then drops again
			connectThen("c5", "", w, r, false)
		default:
			connectThen(fmt.Sprintf("c%d", n), "", w, r, true)
		}
	}
	var mu sync.Mutex
	var sleeps []time.Duration
	rt := newRT(s, "tok")
	rt.sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		sleeps = append(sleeps, d)
		mu.Unlock()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := rt.Run(ctx)

	var kinds []EventKind
	for len(kinds) < 5 {
		ev := recv(t, ch)
		kinds = append(kinds, ev.Kind)
		if ev.Kind == EventDisconnected && ev.Err == nil {
			t.Fatal("Disconnected without a cause")
		}
	}
	// conn1: Connected, Disconnected (server closed). conn2-4 fail but the
	// outage is announced once. conn5: Connected, Disconnected. conn6: Connected.
	want := []EventKind{EventConnected, EventDisconnected, EventConnected, EventDisconnected, EventConnected}
	if !reflect.DeepEqual(kinds[:5], want) {
		t.Fatalf("kinds = %v, want prefix %v", kinds, want)
	}
	cancel()
	mu.Lock()
	defer mu.Unlock()
	// conn1 was connected, so its loss waits 200; conn2, 3, 4 fail and wait
	// 300, 500, 1000; conn5 connects (the count restarts) and drops: 200.
	wantSleeps := []time.Duration{200 * time.Millisecond, 300 * time.Millisecond, 500 * time.Millisecond, 1000 * time.Millisecond, 200 * time.Millisecond}
	if len(sleeps) < len(wantSleeps) || !reflect.DeepEqual(sleeps[:len(wantSleeps)], wantSleeps) {
		t.Fatalf("sleeps = %v, want prefix %v", sleeps, wantSleeps)
	}
	subs := s.subscriptions()
	if len(subs) < 3 || subs[0].ClientID != "c1" || subs[1].ClientID != "c5" || subs[2].ClientID != "c6" {
		t.Fatalf("resubscribed with %+v", subs)
	}
	for _, h := range s.subAuthHdr {
		if h != "tok" {
			t.Fatalf("a subscribe lacked the auth header: %q", h)
		}
	}
}

func TestRealtimeBackoffCapsAtTwoSeconds(t *testing.T) {
	s := newSSEServer(t)
	s.script = func(n int, w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) }
	var mu sync.Mutex
	var sleeps []time.Duration
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := newRT(s, "t")
	rt.sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		sleeps = append(sleeps, d)
		n := len(sleeps)
		mu.Unlock()
		if n == 10 {
			close(done)
			cancel()
		}
		return ctx.Err()
	}
	ch := rt.Run(ctx)
	<-done
	for range ch { // drain until closed
	}
	mu.Lock()
	defer mu.Unlock()
	want := []time.Duration{200, 300, 500, 1000, 1200, 1500, 2000, 2000, 2000, 2000}
	for i, w := range want {
		if sleeps[i] != w*time.Millisecond {
			t.Fatalf("sleeps = %v", sleeps)
		}
	}
}

func TestRealtimeAuthErrorOnSubscribeIsTerminal(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		s := newSSEServer(t)
		s.subStatus = status
		s.script = func(n int, w http.ResponseWriter, r *http.Request) { connectThen("c", "", w, r, true) }
		rt := newRT(s, "bad")
		rt.sleep = func(ctx context.Context, d time.Duration) error {
			t.Error("retried after an auth error")
			return ctx.Err()
		}
		ctx, cancel := context.WithCancel(context.Background())
		ch := rt.Run(ctx)
		ev := recv(t, ch)
		var ae *APIError
		if ev.Kind != EventAuthError || !errors.As(ev.Err, &ae) || ae.Status != status {
			t.Fatalf("status %d: event = %+v", status, ev)
		}
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("event after the auth error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("channel not closed after an auth error")
		}
		if n := s.getCount(); n != 1 {
			t.Fatalf("opened %d streams, want 1", n)
		}
		cancel()
	}
}

func TestRealtimeSubscribeServerErrorRetries(t *testing.T) {
	s := newSSEServer(t)
	s.subStatus = http.StatusBadRequest // the SDK retries these
	s.script = func(n int, w http.ResponseWriter, r *http.Request) { connectThen("c", "", w, r, false) }
	slept := make(chan struct{}, 8)
	rt := newRT(s, "t")
	rt.sleep = func(ctx context.Context, d time.Duration) error {
		select {
		case slept <- struct{}{}:
		default:
		}
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := rt.Run(ctx)
	if ev := recv(t, ch); ev.Kind != EventDisconnected {
		t.Fatalf("got %+v", ev)
	}
	<-slept
	<-slept
	if s.getCount() < 2 {
		t.Fatalf("no retry: %d connections", s.getCount())
	}
}

func TestRealtimeConnectTimeout(t *testing.T) {
	s := newSSEServer(t)
	s.script = func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 1 { // never sends PB_CONNECT
			flush(w)
			<-r.Context().Done()
			return
		}
		connectThen("c2", "", w, r, true)
	}
	rt := newRT(s, "t")
	rt.connectTimeout = 50 * time.Millisecond
	rt.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := rt.Run(ctx)
	ev := recv(t, ch)
	if ev.Kind != EventDisconnected || ev.Err == nil || !strings.Contains(ev.Err.Error(), "took too long") {
		t.Fatalf("got %+v", ev)
	}
	if ev := recv(t, ch); ev.Kind != EventConnected {
		t.Fatalf("after the timeout: %+v", ev)
	}
}

func TestRealtimeOversizedEventDropsTheStream(t *testing.T) {
	s := newSSEServer(t)
	s.script = func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 1 {
			connectThen("c1", "event: vandag_tasks/*\ndata: "+strings.Repeat("x", 5000)+"\n\n", w, r, true)
			return
		}
		connectThen("c2", "", w, r, true)
	}
	rt := newRT(s, "t")
	rt.maxLine = 1000
	rt.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := rt.Run(ctx)
	recv(t, ch) // Connected
	ev := recv(t, ch)
	if ev.Kind != EventDisconnected || !errors.Is(ev.Err, ErrSSELineTooLong) {
		t.Fatalf("got %+v", ev)
	}
	if ev := recv(t, ch); ev.Kind != EventConnected {
		t.Fatalf("no reconnect: %+v", ev)
	}
}

func TestRealtimeNeverPutsTheTokenInErrors(t *testing.T) {
	// A refused connection: the error text must not carry the token.
	c := New("http://127.0.0.1:1") // nothing listens
	c.Token = "SECRET-TOKEN"
	rt := c.NewDataRealtime()
	rt.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ev := recv(t, rt.Run(ctx))
	if ev.Kind != EventDisconnected || ev.Err == nil {
		t.Fatalf("got %+v", ev)
	}
	if strings.Contains(ev.Err.Error(), "SECRET-TOKEN") || strings.Contains(rt.String(), "SECRET-TOKEN") {
		t.Fatal("token leaked")
	}
}

// settled waits for the goroutine count to fall back to at most base+slack.
func settled(base, slack int) (int, bool) {
	var n int
	for i := 0; i < 100; i++ {
		runtime.GC()
		n = runtime.NumGoroutine()
		if n <= base+slack {
			return n, true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return n, false
}

func TestRealtimeCancelStopsEverything(t *testing.T) {
	s := newSSEServer(t)
	s.script = func(n int, w http.ResponseWriter, r *http.Request) { connectThen("c", "", w, r, true) }
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	base := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	ch := newRT(s, "t").Run(ctx)
	if ev := recv(t, ch); ev.Kind != EventConnected {
		t.Fatalf("got %+v", ev)
	}
	cancel()
	select { // the channel closes once the goroutine has stopped
	case _, ok := <-ch:
		for ok {
			_, ok = <-ch
		}
	case <-time.After(5 * time.Second):
		t.Fatal("channel not closed after cancel")
	}
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	s.srv.CloseClientConnections()
	if n, ok := settled(base, 2); !ok {
		buf := make([]byte, 1<<16)
		t.Fatalf("goroutines: %d before, %d after\n%s", base, n, buf[:runtime.Stack(buf, true)])
	}
}

func TestRealtimeCancelWhileBlockedOnFullChannelAndInBackoff(t *testing.T) {
	// A consumer that never reads: the goroutine must still stop on cancel.
	s := newSSEServer(t)
	s.script = func(n int, w http.ResponseWriter, r *http.Request) {
		var more strings.Builder
		for i := 0; i < eventBuffer+10; i++ {
			more.WriteString("event: vandag_tasks/*\ndata: {\"action\":\"update\",\"record\":{\"id\":\"t\"}}\n\n")
		}
		connectThen("c", more.String(), w, r, true)
	}
	base := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	ch := newRT(s, "t").Run(ctx)
	time.Sleep(200 * time.Millisecond) // let it fill the buffer and block
	cancel()
	for range ch {
	}
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	s.srv.CloseClientConnections()
	if n, ok := settled(base, 2); !ok {
		t.Fatalf("goroutines: %d before, %d after", base, n)
	}
}

func TestRealtimeSubscribe401RefreshesOnceThenResubscribes(t *testing.T) {
	s := newSSEServer(t)
	s.subFn = func(n int) int {
		if n == 1 {
			return http.StatusUnauthorized
		}
		return 0
	}
	s.script = func(n int, w http.ResponseWriter, r *http.Request) {
		connectThen(fmt.Sprintf("c%d", n), "", w, r, true)
	}
	c := New(s.srv.URL)
	c.Token = "old"
	var refreshes int
	rt := c.NewDataRealtime().WithRefresh(func(ctx context.Context) error {
		refreshes++
		c.SetToken("new")
		return nil
	})
	rt.sleep = func(ctx context.Context, d time.Duration) error {
		t.Error("slept: the retry must be immediate")
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := rt.Run(ctx)
	if ev := recv(t, ch); ev.Kind != EventConnected {
		t.Fatalf("got %+v", ev)
	}
	if refreshes != 1 || len(s.subAuthHdr) != 2 || s.subAuthHdr[0] != "old" || s.subAuthHdr[1] != "new" {
		t.Fatalf("refreshes %d headers %v", refreshes, s.subAuthHdr)
	}
}

func TestRealtimeRefreshFailureOrSecondRefusalIsTerminal(t *testing.T) {
	for name, refreshErr := range map[string]error{"refresh fails": ErrUnauthorized, "still refused": nil} {
		s := newSSEServer(t)
		s.subStatus = http.StatusUnauthorized
		s.script = func(n int, w http.ResponseWriter, r *http.Request) { connectThen("c", "", w, r, true) }
		var refreshes int
		rt := newRT(s, "t").WithRefresh(func(ctx context.Context) error { refreshes++; return refreshErr })
		rt.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
		ctx, cancel := context.WithCancel(context.Background())
		ch := rt.Run(ctx)
		ev := recv(t, ch)
		if ev.Kind != EventAuthError || refreshes != 1 {
			t.Fatalf("%s: event %+v refreshes %d", name, ev, refreshes)
		}
		cancel()
	}
}
