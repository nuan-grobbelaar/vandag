package browser

import (
	"errors"
	"reflect"
	"testing"
)

type call struct {
	name string
	args []string
}

// recorder is an injected Run that records calls and returns err.
type recorder struct {
	calls []call
	err   error
}

func (r *recorder) run(name string, args ...string) error {
	r.calls = append(r.calls, call{name, args})
	return r.err
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestOpen(t *testing.T) {
	const good = "https://vandag.example.com/link?code=WDJB-MJHT"
	tests := []struct {
		name       string
		goos       string
		env        map[string]string
		url        string
		runErr     error
		wantOpened bool
		wantErr    bool
		wantCall   *call
	}{
		{
			name: "darwin runs open with URL as argument",
			goos: "darwin", url: good, wantOpened: true,
			wantCall: &call{"open", []string{good}},
		},
		{
			name: "linux with DISPLAY runs xdg-open",
			goos: "linux", env: map[string]string{"DISPLAY": ":0"}, url: good, wantOpened: true,
			wantCall: &call{"xdg-open", []string{good}},
		},
		{
			name: "linux with WAYLAND_DISPLAY runs xdg-open",
			goos: "linux", env: map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, url: good, wantOpened: true,
			wantCall: &call{"xdg-open", []string{good}},
		},
		{
			name: "skipped under SSH_CONNECTION",
			goos: "darwin", env: map[string]string{"SSH_CONNECTION": "1.2.3.4 22 5.6.7.8 22"}, url: good,
		},
		{
			name: "skipped under SSH_CONNECTION on linux with display",
			goos: "linux", env: map[string]string{"SSH_CONNECTION": "x", "DISPLAY": ":0"}, url: good,
		},
		{
			name: "skipped on linux without display",
			goos: "linux", url: good,
		},
		{
			name: "file scheme rejected", goos: "darwin", url: "file:///etc/passwd", wantErr: true,
		},
		{
			name: "javascript scheme rejected", goos: "darwin", url: "javascript:alert(1)", wantErr: true,
		},
		{
			name: "custom scheme rejected", goos: "darwin", url: "vscode://open?x=1", wantErr: true,
		},
		{
			name: "missing host rejected", goos: "darwin", url: "https:///path", wantErr: true,
		},
		{
			name: "command failure reported as not opened", goos: "darwin", url: good, runErr: errors.New("exec failed"),
			wantErr: true, wantCall: &call{"open", []string{good}},
		},
		{
			name: "unsupported OS errors", goos: "windows", url: good, wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recorder{err: tt.runErr}
			o := opener{GOOS: tt.goos, Getenv: envOf(tt.env), Run: rec.run}

			opened, err := o.open(tt.url)

			if opened != tt.wantOpened {
				t.Fatalf("opened = %v, want %v", opened, tt.wantOpened)
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantCall == nil {
				if len(rec.calls) != 0 {
					t.Fatalf("runner called: %+v", rec.calls)
				}
				return
			}
			if len(rec.calls) != 1 {
				t.Fatalf("runner calls = %d, want 1", len(rec.calls))
			}
			if rec.calls[0].name != tt.wantCall.name || !reflect.DeepEqual(rec.calls[0].args, tt.wantCall.args) {
				t.Fatalf("call = %+v, want %+v", rec.calls[0], *tt.wantCall)
			}
		})
	}
}
