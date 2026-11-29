// Package localstore keeps a household's tasks in one JSON file on this
// machine, for a context of kind `local` (§11.8). It implements
// backend.Tasks the way the server does: the same record shape, the same
// *pbapi.APIError answers (404 for a missing record, 400 with field errors for
// a refused body), a client-chosen 15-character id honoured on create, the
// server's stamps (stamp.pb.js) and the next occurrence of a repeating task
// (recurrence.pb.js, in recurrence.go).
//
// The file is JSON in os.UserConfigDir()/vandag/local/<context>.json, mode
// 0600 in 0700 directories. Reads never create anything. Every write takes an
// flock on <file>.lock, re-reads the file, applies the change and replaces the
// file by renaming a temp file over it, so two processes (the TUI and the MCP
// server) never lose each other's updates. A file that cannot be read, or that
// a newer version wrote, is an error that names it and is never overwritten.
package localstore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"vandag/tui/internal/backend"
	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/taskops"
)

const (
	dirPerm  fs.FileMode = 0o700
	filePerm fs.FileMode = 0o600
	// Version is the file format this package reads and writes.
	Version = 1
	// DefaultMember is the local member's name when the context sets none.
	DefaultMember = "Me"
	idAlphabet    = "abcdefghijklmnopqrstuvwxyz0123456789"
	idLength      = 15
	// pbLayout is how PocketBase prints a date: 2026-11-26 09:15:04.123Z.
	pbLayout = "2006-01-02 15:04:05.000Z"
)

// *Store is the local side of the backend seam (§11.8.1).
var _ backend.Tasks = (*Store)(nil)

// DefaultPath is os.UserConfigDir()/vandag/local/<context>.json.
func DefaultPath(context string) (string, error) {
	if err := contexts.ValidName(context); err != nil {
		return "", err
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("localstore: locate config dir: %w", err)
	}
	return filepath.Join(dir, "vandag", "local", context+".json"), nil
}

// Options says which file a Store works on and who the one member is.
type Options struct {
	// Path is the JSON file. Context is the context's name: the household's
	// name, and what the member and household ids are derived from while the
	// file does not exist yet.
	Path, Context string
	// Member is the local member's display name ("" = DefaultMember).
	Member string
	// Timezone is the household's IANA zone ("" = the machine's, LocalZone).
	Timezone string
	// Now is the clock (nil = time.Now); NewID makes task ids (nil =
	// taskops.NewTaskID).
	Now   func() time.Time
	NewID func() string
}

// document is the file.
type document struct {
	Version   int              `json:"version"`
	Household domain.Household `json:"household"`
	Members   []domain.Member  `json:"members"`
	Tasks     []domain.Task    `json:"tasks"`
	// extra holds top-level keys this version does not know, kept on rewrite.
	extra map[string]json.RawMessage
}

// knownKeys are the document's own top-level keys.
var knownKeys = map[string]bool{"version": true, "household": true, "members": true, "tasks": true}

// encode is the document as JSON, with the unknown top-level keys it was read
// with put back.
func (d *document) encode() ([]byte, error) {
	b, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for k, v := range d.extra {
		if !knownKeys[k] {
			m[k] = v
		}
	}
	return json.MarshalIndent(m, "", "  ")
}

// sig is what Changed compares: the file's size and modification time.
type sig struct {
	exists bool
	size   int64
	mod    time.Time
}

// Store is the file at Path. It is safe for concurrent use.
type Store struct {
	o        Options
	memberID domain.MemberID
	houseID  domain.HouseholdID

	smu  sync.Mutex // guards seen
	seen sig
}

// mu serialises writes within the process (flock does too on unix, but not on
// platforms where lockFile does nothing).
var mu sync.Mutex

// Open prepares the store for o, reading the file when there is one (to learn
// the ids it was created with). It never creates anything. A file that cannot
// be used is an error that names it.
func Open(o Options) (*Store, error) {
	if o.Path == "" {
		return nil, errors.New("localstore: no file path")
	}
	if err := contexts.ValidName(o.Context); err != nil {
		return nil, err
	}
	if o.Member == "" {
		o.Member = DefaultMember
	}
	if o.Timezone == "" {
		o.Timezone = LocalZone()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NewID == nil {
		o.NewID = taskops.NewTaskID
	}
	s := &Store{o: o}
	d, err := s.read()
	if err != nil {
		return nil, err
	}
	s.memberID, s.houseID = d.Members[0].ID, d.Household.ID
	return s, nil
}

// Path is the file.
func (s *Store) Path() string { return s.o.Path }

// Me is the local member.
func (s *Store) Me() domain.Member {
	m := s.view(s.virtual()).Members[0]
	m.ID, m.Household = s.memberID, s.houseID // the file's ids, once it has them
	return m
}

// HouseholdID is the id of the one household.
func (s *Store) HouseholdID() domain.HouseholdID { return s.houseID }

// derivedID is a valid 15-character id taken from SHA-256 of seed.
func derivedID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	out := make([]byte, idLength)
	for i := range out {
		out[i] = idAlphabet[int(sum[i])%len(idAlphabet)]
	}
	return string(out)
}

func initialOf(name string) string {
	for _, r := range name {
		return string(unicode.ToUpper(r))
	}
	return ""
}

// virtual is the document of a file that does not exist yet: the household and
// its one member, no tasks. Reads show it; the first write stores it.
func (s *Store) virtual() *document {
	hid := derivedID("vandag-local:household:" + s.o.Context)
	return &document{
		Version:   Version,
		Household: domain.Household{ID: hid, Name: s.o.Context, Timezone: s.o.Timezone},
		Members: []domain.Member{{
			ID: derivedID("vandag-local:member:" + s.o.Context), Household: hid,
			Name: s.o.Member, Initial: initialOf(s.o.Member), Role: domain.RoleAdult, Sort: 1,
		}},
	}
}

// view lays what contexts.json says (the household's name and zone, the
// member's name) over d, so editing the context takes effect at once. It
// returns a copy and leaves d alone.
func (s *Store) view(d *document) *document {
	out := *d
	out.Household.Name, out.Household.Timezone = s.o.Context, s.o.Timezone
	out.Members = append([]domain.Member(nil), d.Members...)
	out.Members[0].Name, out.Members[0].Initial = s.o.Member, initialOf(s.o.Member)
	return &out
}

func (s *Store) fileErr(format string, a ...any) error {
	return fmt.Errorf("local tasks file %s: %s", s.o.Path, fmt.Sprintf(format, a...))
}

// read parses the file. A missing file is the virtual document; one that is
// not valid, that has another version or no member is an error naming it.
func (s *Store) read() (*document, error) {
	data, err := os.ReadFile(s.o.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return s.virtual(), nil
	}
	if err != nil {
		return nil, s.fileErr("%v", err)
	}
	var raw struct {
		Version *int `json:"version"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return nil, s.fileErr("is not valid JSON")
	}
	if raw.Version == nil || *raw.Version != Version {
		return nil, s.fileErr("unsupported version (this vandag-tui reads version %d)", Version)
	}
	var d document
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, s.fileErr("is not valid: %v", err)
	}
	if len(d.Members) == 0 || d.Household.ID == "" || d.Members[0].ID == "" {
		return nil, s.fileErr("has no household or member")
	}
	var all map[string]json.RawMessage
	_ = json.Unmarshal(data, &all) // it parsed above
	for k, v := range all {
		if !knownKeys[k] {
			if d.extra == nil {
				d.extra = map[string]json.RawMessage{}
			}
			d.extra[k] = v
		}
	}
	return &d, nil
}

// stat is the file's signature now.
func (s *Store) stat() sig {
	fi, err := os.Stat(s.o.Path)
	if err != nil {
		return sig{}
	}
	return sig{exists: true, size: fi.Size(), mod: fi.ModTime()}
}

// MarkSeen records the file as it is now as the state a reader is about to
// load. Call it just before a full load; Changed then says whether anything
// has been written since.
func (s *Store) MarkSeen() {
	st := s.stat()
	s.smu.Lock()
	s.seen = st
	s.smu.Unlock()
}

// Changed says whether the file differs (size or modification time, or
// existence) from what it was at the last MarkSeen.
func (s *Store) Changed() bool {
	st := s.stat()
	s.smu.Lock()
	defer s.smu.Unlock()
	return st != s.seen
}

// snapshot reads the file for a read call.
func (s *Store) snapshot(ctx context.Context) (*document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, err := s.read()
	if err != nil {
		return nil, err
	}
	return s.view(d), nil
}

// ListMembers implements backend.Tasks.
func (s *Store) ListMembers(ctx context.Context) ([]domain.Member, error) {
	d, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	ms := append([]domain.Member{}, d.Members...)
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].Sort < ms[j].Sort })
	return ms, nil
}

// ListTasks implements backend.Tasks.
func (s *Store) ListTasks(ctx context.Context) ([]domain.Task, error) {
	d, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return append([]domain.Task{}, d.Tasks...), nil
}

// GetHousehold implements backend.Tasks.
func (s *Store) GetHousehold(ctx context.Context, id domain.HouseholdID) (domain.Household, error) {
	d, err := s.snapshot(ctx)
	if err != nil {
		return domain.Household{}, err
	}
	if id != d.Household.ID {
		return domain.Household{}, notFound("household")
	}
	return d.Household, nil
}

// GetTask implements backend.Tasks.
func (s *Store) GetTask(ctx context.Context, id domain.TaskID) (domain.Task, error) {
	d, err := s.snapshot(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	if i := indexOf(d.Tasks, id); i >= 0 {
		return d.Tasks[i], nil
	}
	return domain.Task{}, notFound("task")
}

func indexOf(ts []domain.Task, id domain.TaskID) int {
	for i, t := range ts {
		if t.ID == id {
			return i
		}
	}
	return -1
}

// update runs fn on the file's current document under the lock and writes the
// result. When fn fails, or the file cannot be read, nothing is written.
func (s *Store) update(ctx context.Context, fn func(d *document) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	path := s.o.Path
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // a symlinked file is written through
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return s.fileErr("create %s: %v", dir, err)
	}
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return s.fileErr("lock: %v", err)
	}
	defer unlock()
	d, err := s.read()
	if err != nil {
		return err
	}
	d = s.view(d)
	if err := fn(d); err != nil {
		return err
	}
	return s.write(path, d)
}

func (s *Store) write(path string, d *document) (err error) {
	if d.Tasks == nil {
		d.Tasks = []domain.Task{}
	}
	data, err := d.encode()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".local-*.tmp")
	if err != nil {
		return s.fileErr("create temp file: %v", err)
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
	if _, err = tmp.Write(append(data, '\n')); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return s.fileErr("replace: %v", err)
	}
	return nil
}

// stampNow is the time of a write as PocketBase prints it, and the instant.
func (s *Store) stampNow() (string, time.Time) {
	t := s.o.Now().UTC().Truncate(time.Millisecond)
	return t.Format(pbLayout), t
}

// LocalZone is the machine's time zone as an IANA name: $TZ, else the zone
// /etc/localtime points into, else "UTC".
func LocalZone() string { return zoneName(os.Getenv("TZ"), "/etc/localtime") }

// ValidZone says whether name is an IANA zone name a household may use:
// LoadLocation accepts "" and "Local" (the machine's zone, which is not a name
// that means the same thing anywhere else), so they are refused here.
func ValidZone(name string) bool {
	if name == "" || name == "Local" || strings.HasPrefix(name, "/") {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

func zoneName(tz, localtime string) string {
	if tz = strings.TrimPrefix(tz, ":"); ValidZone(tz) {
		return tz
	}
	if target, err := filepath.EvalSymlinks(localtime); err == nil {
		if i := strings.LastIndex(target, "zoneinfo/"); i >= 0 && ValidZone(target[i+len("zoneinfo/"):]) {
			return target[i+len("zoneinfo/"):]
		}
	}
	return "UTC"
}
