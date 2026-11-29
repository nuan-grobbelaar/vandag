// Package cache keeps the last successfully loaded members, tasks and
// household on disk, the TUI's counterpart of the web app's M5 read cache
// (DataContext.tsx). It is read at cold start only when the load fails with a
// network failure, so the app opens on what it knew last and says OFFLINE.
//
// One file per (server, user) in os.UserCacheDir()/vandag-tui/, written
// atomically with mode 0600; the directory is created 0700 and never chmod-ed
// if it already exists (the same file safety as seenstore and authstore). A file older than MaxAge, of another version, or
// not valid JSON is not used. The text in it is what the server sent; the
// reader sanitises it like any other server data.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"vandag/tui/internal/domain"
)

const (
	dirPerm  fs.FileMode = 0o700
	filePerm fs.FileMode = 0o600
	version              = 1
)

// MaxAge is how old a cache may be and still be shown. Beyond it the data is
// more likely to mislead than to help.
const MaxAge = 30 * 24 * time.Hour

var (
	// ErrNone: there is no cache file.
	ErrNone = errors.New("cache: no cached data")
	// ErrExpired: the cache is older than MaxAge.
	ErrExpired = errors.New("cache: cached data is too old")
	// ErrCorrupt: the file is not a valid cache.
	ErrCorrupt = errors.New("cache: cache file is corrupt")
)

// Snapshot is what one load returned.
type Snapshot struct {
	Members   []domain.Member  `json:"members"`
	Tasks     []domain.Task    `json:"tasks"`
	Household domain.Household `json:"household"`
	// Me is the signed-in member's id, so an offline start knows whose day to
	// show without asking the server.
	Me string `json:"me,omitempty"`
	// SavedAt is when the snapshot was written.
	SavedAt time.Time `json:"savedAt"`
}

// Store is the cache of one server and user.
type Store struct {
	Path string
	// Now is the clock for SavedAt and expiry; default time.Now.
	Now    func() time.Time
	mu     sync.Mutex
	closed bool
}

// Close makes every later Save a no-op, after any Save in flight has finished:
// a load that was still out when the person signed out must not write the
// cache file again.
func (s *Store) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// FileName is the cache file's name for a server and user.
func FileName(server, user string) string {
	sum := sha256.Sum256([]byte(server + "\x00" + user))
	return "cache-" + hex.EncodeToString(sum[:8]) + ".json"
}

// DefaultPath is os.UserCacheDir()/vandag-tui/cache-<hash of server and user>.json.
func DefaultPath(server, user string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("cache: locate cache dir: %w", err)
	}
	return filepath.Join(dir, "vandag-tui", FileName(server, user)), nil
}

// New is the store at path.
func New(path string) *Store { return &Store{Path: path, Now: time.Now} }

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

type document struct {
	Version int `json:"version"`
	Snapshot
}

// Save writes snap (stamping SavedAt). Best effort for the caller: a cache
// that cannot be written must never stop the app.
func (s *Store) Save(snap Snapshot) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	snap.SavedAt = s.now()
	path := s.Path
	if real, rerr := filepath.EvalSymlinks(s.Path); rerr == nil {
		path = real
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("cache: create %s: %w", dir, err)
	}
	// An existing directory is never chmod-ed (it may be a symlink target's).
	data, err := json.Marshal(document{Version: version, Snapshot: snap})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cache-*.tmp")
	if err != nil {
		return fmt.Errorf("cache: create temp file: %w", err)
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
		return fmt.Errorf("cache: replace %s: %w", path, err)
	}
	return nil
}

// Load returns the cached snapshot, or ErrNone, ErrExpired or ErrCorrupt.
func (s *Store) Load() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Snapshot{}, ErrNone
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("cache: read %s: %w", s.Path, err)
	}
	var d document
	if err := json.Unmarshal(data, &d); err != nil || d.Version != version || d.SavedAt.IsZero() {
		return Snapshot{}, ErrCorrupt
	}
	if age := s.now().Sub(d.SavedAt); age > MaxAge {
		return Snapshot{}, ErrExpired
	}
	return d.Snapshot, nil
}
