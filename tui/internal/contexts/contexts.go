// Package contexts keeps the named places tasks live in (§11): a space on
// a server, or (later) a file on this machine. The file is JSON in
// os.UserConfigDir()/vandag/contexts.json, written atomically with mode 0600
// in a 0700 directory (the same pattern as serverstate). It holds names and
// URLs, never a credential.
//
// Fields this version does not know (anything a later version adds) are kept when the file is rewritten. A file that cannot be
// used is a load error that names it; it is never rewritten to "fix" it, and
// reading never creates it.
package contexts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"vandag/tui/internal/serverstate"
)

const (
	dirPerm  fs.FileMode = 0o700
	filePerm fs.FileMode = 0o600
	// Version is the file format this package reads and writes.
	Version = 1
	// DefaultName is the context derived from the last server signed in to.
	DefaultName = "default"
)

// Kinds of context.
const (
	KindServer = "server"
	KindLocal  = "local"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidName checks name against the naming rule. The name is quoted in the
// error, so a hostile one cannot put escape sequences on a terminal.
func ValidName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid context name %q: use 1 to 32 lowercase letters, digits or hyphens, starting with a letter or digit", name)
	}
	return nil
}

// DefaultPath is os.UserConfigDir()/vandag/contexts.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("contexts: locate config dir: %w", err)
	}
	return filepath.Join(dir, "vandag", "contexts.json"), nil
}

// Context is one entry. Server is set for the server kind; Name and Timezone
// are the optional settings of a local one (§11.8): the member's display name
// and the space's IANA zone. Space (server kind, optional) is the id
// of the space of the account this context works on (§11.9).
type Context struct {
	Kind     string
	Server   string
	Name     string
	Timezone string
	Space    string                     // JSON key "space"; files written by v0.3.0 call it "household" (read, never written)
	extra    map[string]json.RawMessage // fields this version ignores, kept on rewrite
}

// MarshalJSON writes the known fields and the kept ones.
func (c Context) MarshalJSON() ([]byte, error) {
	m := make(map[string]json.RawMessage, len(c.extra)+2)
	for k, v := range c.extra {
		m[k] = v
	}
	kind, _ := json.Marshal(c.Kind)
	m["kind"] = kind
	for k, v := range map[string]string{"server": c.Server, "name": c.Name, "timezone": c.Timezone, "space": c.Space} {
		if v != "" {
			raw, _ := json.Marshal(v)
			m[k] = raw
		}
	}
	return json.Marshal(m)
}

// UnmarshalJSON reads the known fields and keeps the rest.
func (c *Context) UnmarshalJSON(data []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	*c = Context{}
	for _, f := range []struct {
		key string
		dst *string
	}{{"kind", &c.Kind}, {"server", &c.Server}, {"name", &c.Name}, {"timezone", &c.Timezone}, {"space", &c.Space}} {
		if raw, ok := m[f.key]; ok {
			if err := json.Unmarshal(raw, f.dst); err != nil {
				return fmt.Errorf("%q must be a string", f.key)
			}
			delete(m, f.key)
		}
	}
	// v0.3.0 wrote the key as "household": accept it, and never write it back.
	if raw, ok := m["household"]; ok {
		var old string
		if err := json.Unmarshal(raw, &old); err != nil {
			return fmt.Errorf("%q must be a string", "household")
		}
		delete(m, "household")
		if c.Space != "" && old != "" && old != c.Space {
			return fmt.Errorf("has both %q and %q (the old name of %q) and they differ", "space", "household", "space")
		}
		if c.Space == "" {
			c.Space = old
		}
	}
	if len(m) > 0 {
		c.extra = m
	}
	return nil
}

// File is the parsed contexts file.
type File struct {
	Current  string
	Contexts map[string]Context
	// Derived is true when there is no file: the contexts come from serverstate
	// and nothing is on disk until an Update writes them.
	Derived bool
	extra   map[string]json.RawMessage
}

// Names are the context names, sorted.
func (f File) Names() []string {
	names := make([]string, 0, len(f.Contexts))
	for n := range f.Contexts {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Get returns the named context.
func (f File) Get(name string) (Context, bool) {
	c, ok := f.Contexts[name]
	return c, ok
}

// CurrentContext is the current context and its name; ok is false when none
// is current.
func (f File) CurrentContext() (name string, c Context, ok bool) {
	c, ok = f.Contexts[f.Current]
	return f.Current, c, ok
}

// Lookup is Get with an error that lists the known names.
func (f File) Lookup(name string) (Context, error) {
	if err := ValidName(name); err != nil {
		return Context{}, err
	}
	if c, ok := f.Contexts[name]; ok {
		return c, nil
	}
	if len(f.Contexts) == 0 {
		return Context{}, fmt.Errorf("no context named %q (none are defined; add one with: vandag-tui context add NAME --server URL)", name)
	}
	return Context{}, fmt.Errorf("no context named %q; known contexts: %s", name, strings.Join(f.Names(), ", "))
}

// OnServer returns the names of the server contexts on server, other than
// except, sorted. They share one sign-in (§11.1).
func (f File) OnServer(server, except string) []string {
	var out []string
	for _, n := range f.Names() {
		if c := f.Contexts[n]; n != except && c.Kind == KindServer && c.Server == server {
			out = append(out, n)
		}
	}
	return out
}

// FirstOnServer is the first context on server (by name), if any.
func (f File) FirstOnServer(server string) (string, bool) {
	if names := f.OnServer(server, ""); len(names) > 0 {
		return names[0], true
	}
	return "", false
}

// FreeName is base, or base-2, base-3, ... whichever is not taken.
func (f File) FreeName(base string) string {
	return FreeIn(base, func(n string) bool { _, taken := f.Contexts[n]; return taken })
}

// FreeIn is base, or base-2, base-3, ... whichever taken reports free.
func FreeIn(base string, taken func(name string) bool) string {
	name := base
	for i := 2; taken(name); i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// SlugMax is the longest Slug: 28 characters, so that a "-2" ... "-999"
// suffix still fits the 32 a name may have.
const SlugMax = 28

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug turns text (a space name, a host) into the base of a context name:
// lower-case, every run of anything but a-z and 0-9 one hyphen, hyphens
// trimmed from both ends, cut to SlugMax. It is empty when nothing is left.
func Slug(s string) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > SlugMax {
		s = strings.Trim(s[:SlugMax], "-")
	}
	return s
}

// Set creates or updates a server context. server must already be
// normalised. The first context in an empty file becomes current.
func (f *File) Set(name, server string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	if server == "" {
		return fmt.Errorf("context %q needs a server", name)
	}
	if f.Contexts == nil {
		f.Contexts = map[string]Context{}
	}
	c := f.Contexts[name] // an update keeps what this version does not know
	if c.Kind == KindLocal {
		return fmt.Errorf("context %q is a local context, not a server one", name)
	}
	if c.Server != server { // a space belongs to its server
		c.Space = ""
	}
	c.Kind, c.Server = KindServer, server
	f.Contexts[name] = c
	if f.Current == "" && len(f.Contexts) == 1 { // the first context of an empty file
		f.Current = name
	}
	return nil
}

var spaceRE = regexp.MustCompile(`^[a-z0-9]{15}$`)

// ValidSpace checks a space id (a PocketBase record id).
func ValidSpace(id string) error {
	if !spaceRE.MatchString(id) {
		return fmt.Errorf("invalid space id %q: expected 15 lowercase letters and digits (see: vandag-tui space list)", id)
	}
	return nil
}

// SetSpace records the space a server context works on, keeping every
// other field. An empty id clears it.
func (f *File) SetSpace(name, id string) error {
	c, err := f.Lookup(name)
	if err != nil {
		return err
	}
	if c.Kind != KindServer {
		return fmt.Errorf("context %q is a local context: it has no space to choose", name)
	}
	if id != "" {
		if err := ValidSpace(id); err != nil {
			return err
		}
	}
	c.Space = id
	f.Contexts[name] = c
	return nil
}

// AddLocal creates a local context for a name that is not taken yet. name is
// the member's display name and timezone the space's zone; both may be
// empty (defaults apply when it is opened). The first context of an empty file
// becomes current.
func (f *File) AddLocal(name, member, timezone string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	if _, ok := f.Contexts[name]; ok {
		return fmt.Errorf("context %q already exists", name)
	}
	if f.Contexts == nil {
		f.Contexts = map[string]Context{}
	}
	f.Contexts[name] = Context{Kind: KindLocal, Name: member, Timezone: timezone}
	if f.Current == "" && len(f.Contexts) == 1 {
		f.Current = name
	}
	return nil
}

// Add is Set for a name that is not taken yet.
func (f *File) Add(name, server string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	if _, ok := f.Contexts[name]; ok {
		return fmt.Errorf("context %q already exists", name)
	}
	return f.Set(name, server)
}

// Use makes name current.
func (f *File) Use(name string) error {
	if _, err := f.Lookup(name); err != nil {
		return err
	}
	f.Current = name
	return nil
}

// Remove deletes name. The current context cannot be removed.
func (f *File) Remove(name string) error {
	if _, err := f.Lookup(name); err != nil {
		return err
	}
	if name == f.Current {
		return fmt.Errorf("context %q is the current one; switch to another first (vandag-tui context use NAME)", name)
	}
	delete(f.Contexts, name)
	return nil
}

// Store is the contexts file at Path. StatePath is serverstate's file, which
// supplies the derived `default` context while there is no file ("" = none).
type Store struct {
	Path      string
	StatePath string
}

var mu sync.Mutex

// Load reads the file. A missing file is not an error: the contexts are
// derived (File.Derived) and nothing is created.
func (s Store) Load() (File, error) {
	mu.Lock()
	defer mu.Unlock()
	return s.load()
}

func (s Store) load() (File, error) {
	if s.Path == "" { // no config directory to look in
		return s.derive(), nil
	}
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return s.derive(), nil
	}
	if err != nil {
		return File{}, fmt.Errorf("contexts: read %s: %w", s.Path, err)
	}
	f, err := parse(data)
	if err != nil {
		return File{}, fmt.Errorf("contexts file %s: %w", s.Path, err)
	}
	return f, nil
}

func (s Store) derive() File {
	f := File{Contexts: map[string]Context{}, Derived: true}
	if s.StatePath == "" {
		return f
	}
	if server := (serverstate.Store{Path: s.StatePath}).Load(); server != "" {
		f.Contexts[DefaultName] = Context{Kind: KindServer, Server: server}
		f.Current = DefaultName
	}
	return f
}

func parse(data []byte) (File, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return File{}, errors.New("is not valid JSON")
	}
	var version int
	if v, ok := raw["version"]; !ok || json.Unmarshal(v, &version) != nil || version != Version {
		return File{}, fmt.Errorf("unsupported version (this vandag-tui reads version %d)", Version)
	}
	delete(raw, "version")
	f := File{Contexts: map[string]Context{}}
	if v, ok := raw["current"]; ok {
		if json.Unmarshal(v, &f.Current) != nil {
			return File{}, errors.New(`"current" must be a string`)
		}
		delete(raw, "current")
	}
	if v, ok := raw["contexts"]; ok {
		if err := json.Unmarshal(v, &f.Contexts); err != nil {
			return File{}, fmt.Errorf(`"contexts" is not valid: %w`, err)
		}
		delete(raw, "contexts")
		if f.Contexts == nil {
			f.Contexts = map[string]Context{}
		}
	}
	if len(raw) > 0 {
		f.extra = raw
	}
	return f, f.check()
}

// check is the load-time rule set: names, kinds, servers and `current`.
func (f File) check() error {
	for _, name := range f.Names() {
		if err := ValidName(name); err != nil {
			return err
		}
		c := f.Contexts[name]
		switch c.Kind {
		case KindServer:
			if c.Server == "" {
				return fmt.Errorf("context %q has no server", name)
			}
			if c.Space != "" {
				if err := ValidSpace(c.Space); err != nil {
					return fmt.Errorf("context %q: %w", name, err)
				}
			}
		case KindLocal:
			if c.Space != "" {
				return fmt.Errorf("context %q is local and cannot have a space", name)
			}
		default:
			return fmt.Errorf("context %q has an unknown kind %q", name, c.Kind)
		}
	}
	if f.Current != "" {
		if _, ok := f.Contexts[f.Current]; !ok {
			return fmt.Errorf("current context %q is not defined", f.Current)
		}
	}
	return nil
}

// Update loads the file (or the derived contexts), applies fn and writes the
// result atomically. When fn fails nothing is written. Writing a derived file
// keeps the derived `default` in it.
func (s Store) Update(fn func(*File) error) error {
	mu.Lock()
	defer mu.Unlock()
	if s.Path != "" { // another vandag-tui process may be changing the file too
		path := s.Path
		if real, rerr := filepath.EvalSymlinks(s.Path); rerr == nil {
			path = real
		}
		if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
			return fmt.Errorf("contexts: create %s: %w", filepath.Dir(path), err)
		}
		unlock, err := lockFile(path + ".lock")
		if err != nil {
			return fmt.Errorf("contexts: lock %s: %w", path, err)
		}
		defer unlock()
	}
	f, err := s.load()
	if err != nil {
		return err
	}
	before := f.duplicates()
	if err := fn(&f); err != nil {
		return err
	}
	if err := f.newDuplicate(before); err != nil {
		return err
	}
	return s.write(f)
}

// DuplicateOf names another server context than name that points at the
// same server and space (an empty space counts as a value), if any.
func (f File) DuplicateOf(name, server, space string) (string, bool) {
	for _, other := range f.Names() {
		c := f.Contexts[other]
		if other != name && c.Kind == KindServer && c.Server == server && c.Space == space {
			return other, true
		}
	}
	return "", false
}

// duplicates is the set of "a\x00b" pairs (a < b) of server contexts that
// point at the same server and space.
func (f File) duplicates() map[string]bool {
	out := map[string]bool{}
	names := f.Names()
	for i, a := range names {
		ca := f.Contexts[a]
		if ca.Kind != KindServer {
			continue
		}
		for _, b := range names[i+1:] {
			cb := f.Contexts[b]
			if cb.Kind == KindServer && cb.Server == ca.Server && cb.Space == ca.Space {
				out[a+"\x00"+b] = true
			}
		}
	}
	return out
}

// newDuplicate refuses an update that made two server contexts point at the
// same server and space. Duplicates the file already had are left alone, so
// an older file still loads and can be tidied with `context rm`.
func (f File) newDuplicate(before map[string]bool) error {
	for pair := range f.duplicates() {
		if before[pair] {
			continue
		}
		a, b, _ := strings.Cut(pair, "\x00")
		c := f.Contexts[a]
		what := "the same server (" + c.Server + ")"
		if c.Space != "" {
			what = "the same space on " + c.Server
		}
		return fmt.Errorf("contexts %q and %q would both point at %s: keep one (vandag-tui context use NAME)", a, b, what)
	}
	return nil
}

func (f File) encode() ([]byte, error) {
	m := make(map[string]any, len(f.extra)+3)
	for k, v := range f.extra {
		m[k] = v
	}
	m["version"] = Version
	if f.Current != "" {
		m["current"] = f.Current
	}
	m["contexts"] = f.Contexts
	return json.MarshalIndent(m, "", "  ")
}

func (s Store) write(f File) (err error) {
	if s.Path == "" {
		return errors.New("contexts: no config directory to keep the file in")
	}
	path := s.Path
	if real, rerr := filepath.EvalSymlinks(s.Path); rerr == nil {
		path = real // a symlinked file is written through
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("contexts: create %s: %w", dir, err)
	}
	data, err := f.encode()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".contexts-*.tmp")
	if err != nil {
		return fmt.Errorf("contexts: create temp file: %w", err)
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
		return fmt.Errorf("contexts: replace %s: %w", path, err)
	}
	return nil
}
