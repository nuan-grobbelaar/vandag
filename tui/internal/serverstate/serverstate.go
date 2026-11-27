// Package serverstate remembers which server vandag-tui last signed in to, so
// the Connect screen can prefill it. It holds a URL, never a credential, and
// is kept apart from authstore: the file is JSON in
// os.UserConfigDir()/vandag/state.json, written atomically with mode 0600 in
// a 0700 directory (the same pattern as seenstore).
package serverstate

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

const (
	dirPerm  fs.FileMode = 0o700
	filePerm fs.FileMode = 0o600
	version              = 1
)

// DefaultPath is os.UserConfigDir()/vandag/state.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("serverstate: locate config dir: %w", err)
	}
	return filepath.Join(dir, "vandag", "state.json"), nil
}

type doc struct {
	Version    int    `json:"version"`
	LastServer string `json:"last_server"`
}

// Store is the state file at Path.
type Store struct{ Path string }

var mu sync.Mutex

// Load returns the last server, or "" when there is none or the file is
// unreadable (it is only a convenience: a bad file is never an error).
func (s Store) Load() string {
	mu.Lock()
	defer mu.Unlock()
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return ""
	}
	var d doc
	if json.Unmarshal(data, &d) != nil {
		return ""
	}
	return d.LastServer
}

// Save stores server as the last one used. A corrupt file is replaced.
func (s Store) Save(server string) (err error) {
	mu.Lock()
	defer mu.Unlock()
	path := s.Path
	if real, rerr := filepath.EvalSymlinks(s.Path); rerr == nil {
		path = real // a symlinked file is written through
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("serverstate: create %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(doc{Version: version, LastServer: server}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("serverstate: create temp file: %w", err)
	}
	name := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if err = tmp.Chmod(filePerm); err != nil {
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return fmt.Errorf("serverstate: replace %s: %w", path, err)
	}
	return nil
}
