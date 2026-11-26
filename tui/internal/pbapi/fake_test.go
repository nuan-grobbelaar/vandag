package pbapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// reply is one canned response for the /token endpoint.
type reply struct {
	status  int
	code    string // "" means success
	noToken bool   // success with an empty token field
}

// fakeServer implements the §9.2 contract for the device routes and
// auth-refresh. Token replies are consumed in order; the last one repeats.
type fakeServer struct {
	t *testing.T

	mu           sync.Mutex
	startStatus  int
	startCode    string
	deviceName   []string // device_name values received by /start
	tokenReplies []reply
	tokenCalls   int
	tokenBodies  []map[string]string
	refreshAuth  []string
	refreshCode  int // 0 means success
	srv          *httptest.Server
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{t: t, startStatus: http.StatusOK, refreshCode: 0}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/vandag/device/start", f.start)
	mux.HandleFunc("POST /api/vandag/device/token", f.token)
	mux.HandleFunc("POST /api/collections/users/auth-refresh", f.refresh)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func writeErr(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func (f *fakeServer) start(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceName string `json:"device_name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.deviceName = append(f.deviceName, body.DeviceName)
	status, code := f.startStatus, f.startCode
	f.mu.Unlock()
	if status != http.StatusOK {
		writeErr(w, status, code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"device_code":               "DEV-CODE-SECRET",
		"user_code":                 "WDJB-MJHT",
		"verification_uri":          "https://vandag.test/link",
		"verification_uri_complete": "https://vandag.test/link?code=WDJB-MJHT",
		"expires_in":                600,
		"interval":                  5,
	})
}

func (f *fakeServer) token(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.tokenBodies = append(f.tokenBodies, body)
	i := f.tokenCalls
	f.tokenCalls++
	if i >= len(f.tokenReplies) {
		i = len(f.tokenReplies) - 1
	}
	rep := f.tokenReplies[i]
	f.mu.Unlock()
	if rep.code != "" {
		writeErr(w, rep.status, rep.code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if rep.noToken {
		_ = json.NewEncoder(w).Encode(map[string]any{"record": map[string]any{}})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token":  "TOKEN-VALUE-XYZ",
		"record": map[string]any{"id": "u1", "email": "pat@example.com"},
	})
}

func (f *fakeServer) refresh(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.refreshAuth = append(f.refreshAuth, r.Header.Get("Authorization"))
	code := f.refreshCode
	f.mu.Unlock()
	if code != 0 {
		writeErr(w, code, "")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token":  "REFRESHED-TOKEN",
		"record": map[string]any{"id": "u1", "email": "pat@example.com"},
	})
}

func (f *fakeServer) tokenCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokenCalls
}

// fakeClock drives Client.now and Client.sleep. Sleeps advance the clock and
// are recorded so tests can assert the exact waits.
type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func newTestClient(f *fakeServer) (*Client, *fakeClock) {
	c := New(f.srv.URL)
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	c.now = func() time.Time { return clk.now }
	c.sleep = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		clk.sleeps = append(clk.sleeps, d)
		clk.now = clk.now.Add(d)
		return nil
	}
	return c, clk
}
