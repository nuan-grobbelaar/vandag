// Package seenstore remembers when the user last looked at the Updates
// screen, the TUI's counterpart of the web app's `vandag_updates_last_seen`
// localStorage key. It is kept apart from authstore on purpose: this is a
// harmless timestamp, not a credential, and must never be able to disturb
// the sign-in file.
//
// The file is JSON in os.UserConfigDir()/vandag/, written atomically with
// mode 0600 in a 0700 directory. One file holds every server and user, each
// with its own timestamp.
package seenstore

import (
	"encoding/json"
	"errors"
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

// DefaultPath is os.UserConfigDir()/vandag/seen.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("seenstore: locate config dir: %w", err)
	}
	return filepath.Join(dir, "vandag", "seen.json"), nil
}

type entry struct {
	Server     string `json:"server"`
	User       string `json:"user"`
	LastSeenMs int64  `json:"last_seen_ms"`
}

type doc struct {
	Version int     `json:"version"`
	Entries []entry `json:"entries"`
}

// Scope is the stored last-seen time of one user on one server. It
// implements ui.SeenStore.
type Scope struct {
	Path, Server, User string
}

// New returns the store for (server, user) in the file at path.
func New(path, server, user string) *Scope {
	return &Scope{Path: path, Server: server, User: user}
}

var mu sync.Mutex // one process, one file: serialise read-modify-write

// read returns the document. A missing file is an empty document; a file that
// is not valid is an error (and the caller starts afresh).
func (s *Scope) read() (doc, error) {
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return doc{Version: version}, nil
	}
	if err != nil {
		return doc{Version: version}, fmt.Errorf("seenstore: read %s: %w", s.Path, err)
	}
	var d doc
	if err := json.Unmarshal(data, &d); err != nil {
		return doc{Version: version}, fmt.Errorf("seenstore: %s is not valid JSON", s.Path)
	}
	return d, nil
}

// LastSeen returns the stored time in milliseconds since the epoch, 0 when
// there is none. An unreadable or corrupt file gives 0 and the error: the
// caller treats it as "never looked", the web's default.
func (s *Scope) LastSeen() (int64, error) {
	mu.Lock()
	defer mu.Unlock()
	d, err := s.read()
	if err != nil {
		return 0, err
	}
	for _, e := range d.Entries {
		if e.Server == s.Server && e.User == s.User && e.LastSeenMs > 0 {
			return e.LastSeenMs, nil
		}
	}
	return 0, nil
}

// SetLastSeen stores ms for this server and user, keeping everyone else's.
// A corrupt file is replaced.
func (s *Scope) SetLastSeen(ms int64) error {
	mu.Lock()
	defer mu.Unlock()
	d, _ := s.read() // corrupt: start afresh
	d.Version = version
	found := false
	for i := range d.Entries {
		if d.Entries[i].Server == s.Server && d.Entries[i].User == s.User {
			d.Entries[i].LastSeenMs = ms
			found = true
		}
	}
	if !found {
		d.Entries = append(d.Entries, entry{Server: s.Server, User: s.User, LastSeenMs: ms})
	}
	return s.write(d)
}

// Forget removes this server and user's entry, keeping everyone else's (the
// file goes when it was the last one). It is part of signing out. A missing or
// unreadable file holds nothing of ours, so it is left alone.
func (s *Scope) Forget() error {
	mu.Lock()
	defer mu.Unlock()
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return nil
	}
	var d doc
	if json.Unmarshal(data, &d) != nil {
		return nil
	}
	kept := d.Entries[:0:0]
	for _, e := range d.Entries {
		if e.Server != s.Server || e.User != s.User {
			kept = append(kept, e)
		}
	}
	if len(kept) == len(d.Entries) {
		return nil
	}
	if len(kept) == 0 {
		if err := os.Remove(s.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("seenstore: remove %s: %w", s.Path, err)
		}
		return nil
	}
	d.Entries, d.Version = kept, version
	return s.write(d)
}

func (s *Scope) write(d doc) (err error) {
	// A symlinked seen.json is written through: the temp file lives next to
	// the real file and replaces it, so the link survives.
	path := s.Path
	if real, rerr := filepath.EvalSymlinks(s.Path); rerr == nil {
		path = real
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("seenstore: create %s: %w", dir, err)
	}
	// A directory that already existed is never chmod-ed: it may be a symlink
	// target's directory or someone else's. The file inside is 0600.
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".seen-*.tmp")
	if err != nil {
		return fmt.Errorf("seenstore: create temp file: %w", err)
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
		return fmt.Errorf("seenstore: replace %s: %w", path, err)
	}
	return nil
}
