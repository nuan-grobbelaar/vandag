package pbapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func startWith(t *testing.T, body map[string]any) (*DeviceStart, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()
	return New(srv.URL).StartDeviceAuth(context.Background(), "")
}

func goodStart() map[string]any {
	return map[string]any{"device_code": "DEV", "user_code": "WDJB-MJHT", "verification_uri": "https://vandag.test/link",
		"verification_uri_complete": "https://vandag.test/link?code=WDJB-MJHT", "expires_in": 600, "interval": 5}
}

func TestStartRejectsHostileResponses(t *testing.T) {
	if _, err := startWith(t, goodStart()); err != nil {
		t.Fatalf("good response refused: %v", err)
	}
	for name, edit := range map[string]func(map[string]any){
		"ESC in user code":    func(m map[string]any) { m["user_code"] = "AB\x1b]52;c;x\x07CD" },
		"lowercase code":      func(m map[string]any) { m["user_code"] = "abcd-efgh" },
		"short code":          func(m map[string]any) { m["user_code"] = "AB" },
		"long code":           func(m map[string]any) { m["user_code"] = strings.Repeat("A", 17) },
		"ESC in uri":          func(m map[string]any) { m["verification_uri"] = "https://vandag.test/\x1b[2Jlink" },
		"ESC in complete":     func(m map[string]any) { m["verification_uri_complete"] = "https://vandag.test/l?c=\x1b]0;x\x07" },
		"newline in complete": func(m map[string]any) { m["verification_uri_complete"] = "https://vandag.test/l\nSecond line" },
		"javascript scheme":   func(m map[string]any) { m["verification_uri"] = "javascript:alert(1)" },
		"no host":             func(m map[string]any) { m["verification_uri"] = "https:///link" },
		"userinfo":            func(m map[string]any) { m["verification_uri_complete"] = "https://a:b@vandag.test/l" },
		"missing uri":         func(m map[string]any) { delete(m, "verification_uri") },
		"space in uri":        func(m map[string]any) { m["verification_uri"] = "https://vandag.test/a b" },
	} {
		m := goodStart()
		edit(m)
		if s, err := startWith(t, m); err == nil || s != nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%s: the error repeats the hostile text", name)
		}
	}
}

func TestSwapTokenOnlyIfUnchanged(t *testing.T) {
	c := New("https://x.example.com")
	c.SetToken("a")
	if !c.SwapToken("a", "b") || c.CurrentToken() != "b" {
		t.Fatal("swap of the current token must work")
	}
	if c.SwapToken("a", "c") || c.CurrentToken() != "b" {
		t.Fatal("swap of a replaced token must be refused")
	}
}
