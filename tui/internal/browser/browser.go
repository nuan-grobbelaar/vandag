// Package browser opens a URL in the user's default browser.
package browser

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Open opens rawURL in the default browser. It returns opened=false with a nil
// error when it deliberately skips (SSH session, or Linux with no display).
// Only http and https URLs are accepted. The URL is passed as an argument, never
// through a shell.
func Open(rawURL string) (opened bool, err error) {
	return opener{
		GOOS:   runtime.GOOS,
		Getenv: os.Getenv,
		Run:    startDetached,
	}.open(rawURL)
}

// opener holds the injectable parts of Open so tests can drive them.
type opener struct {
	GOOS   string
	Getenv func(string) string
	// Run starts name with args. It must not block on the browser process.
	Run func(name string, args ...string) error
}

func (o opener) open(rawURL string) (bool, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false, fmt.Errorf("browser: bad URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return false, fmt.Errorf("browser: refusing to open non-http(s) URL")
	}

	if o.Getenv("SSH_CONNECTION") != "" {
		return false, nil
	}

	var name string
	switch o.GOOS {
	case "darwin":
		name = "open"
	case "linux":
		if o.Getenv("DISPLAY") == "" && o.Getenv("WAYLAND_DISPLAY") == "" {
			return false, nil
		}
		name = "xdg-open"
	default:
		return false, fmt.Errorf("browser: unsupported OS %q", o.GOOS)
	}

	if err := o.Run(name, u.String()); err != nil {
		return false, fmt.Errorf("browser: %s: %w", name, err)
	}
	return true, nil
}

// startDetached starts the command without waiting for it. xdg-open can block
// until the browser exits, so we do not wait.
func startDetached(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
