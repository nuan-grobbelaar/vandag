// Package keysfile reads the user's key bindings from
// os.UserConfigDir()/vandag/keys.json and writes the starter file for
// `vandag-tui keys init`. The TUI only ever reads the file; init is the one
// writer, atomic, mode 0600 in a 0700 directory (the same pattern as
// contexts and serverstate).
//
// The format is {"version":1,"bindings":{"<action>":["key", ...]}}. Only the
// actions listed change. Reading never fails: whatever cannot be used is
// reported in Result and the defaults stand (docs/tui-design.md §12).
package keysfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"vandag/tui/internal/ui/keymap"
)

const (
	dirPerm  fs.FileMode = 0o700
	filePerm fs.FileMode = 0o600
	// Version is the only format version there is.
	Version = 1
	// MaxSize is the biggest keys file read (a full one is about 2 KiB).
	MaxSize = 64 << 10
)

// DefaultPath is os.UserConfigDir()/vandag/keys.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("keysfile: locate config dir: %w", err)
	}
	return filepath.Join(dir, "vandag", "keys.json"), nil
}

// Result is what Load found.
type Result struct {
	Path   string
	Exists bool
	// Err is set when the file as a whole cannot be used (unreadable, not
	// JSON, wrong version): the defaults stand. It is never set for an absent
	// file.
	Err error
	// Config holds the bindings that are in use.
	Config keymap.Config
	// Problems are the bindings that were ignored, each with the reason.
	Problems []keymap.Problem
}

// Notice is the one line the TUI shows ("" when there is nothing to say).
func (r Result) Notice() string {
	switch {
	case r.Err != nil:
		return "keys.json: " + r.Err.Error() + ", using the default keys — see vandag-tui keys"
	case len(r.Problems) == 1:
		return "keys.json: ignored 1 binding — see vandag-tui keys"
	case len(r.Problems) > 1:
		return fmt.Sprintf("keys.json: ignored %d bindings — see vandag-tui keys", len(r.Problems))
	}
	return ""
}

type doc struct {
	Version  *int                       `json:"version"`
	Bindings map[string]json.RawMessage `json:"bindings"`
}

// Load reads path. An absent file is the defaults, silently. path "" is "no
// file".
func Load(path string) Result {
	r := Result{Path: path}
	if path == "" {
		return r
	}
	// Stat follows symlinks: only a regular file (or a link to one) is opened,
	// so a FIFO or a device cannot block start-up or fill memory.
	fi, err := os.Stat(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			r.Exists = true
			r.Err = fmt.Errorf("could not be read (%s)", reason(err))
		}
		return r
	}
	r.Exists = true
	if !fi.Mode().IsRegular() {
		r.Err = errors.New("is not a regular file")
		return r
	}
	if fi.Size() > MaxSize {
		r.Err = fmt.Errorf("is too large (over %d KiB)", MaxSize/1024)
		return r
	}
	f, err := os.Open(path)
	if err != nil {
		r.Err = fmt.Errorf("could not be read (%s)", reason(err))
		return r
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxSize+1)) // it may have grown since the stat
	if err != nil {
		r.Err = fmt.Errorf("could not be read (%s)", reason(err))
		return r
	}
	if len(data) > MaxSize {
		r.Err = fmt.Errorf("is too large (over %d KiB)", MaxSize/1024)
		return r
	}
	var d doc
	if err := json.Unmarshal(data, &d); err != nil {
		r.Err = errors.New("is not valid JSON")
		return r
	}
	switch {
	case d.Version == nil:
		r.Err = errors.New("has no \"version\"")
		return r
	case *d.Version != Version:
		r.Err = fmt.Errorf("has version %d, this vandag-tui reads version %d", *d.Version, Version)
		return r
	}
	user := map[string][]string{}
	var bad []keymap.Problem
	names := make([]string, 0, len(d.Bindings))
	for n := range d.Bindings {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		var keys []string
		if err := json.Unmarshal(d.Bindings[n], &keys); err != nil || keys == nil {
			bad = append(bad, keymap.Problem{Action: n, Reason: "must be a list of key names, e.g. [\"x\"]"})
			continue
		}
		user[n] = keys
	}
	cfg, probs := keymap.Resolve(user)
	r.Config, r.Problems = cfg, append(bad, probs...)
	return r
}

func reason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// Starter is the file `keys init` writes: every action with its default keys.
func Starter() ([]byte, error) {
	b := map[string][]string{}
	for _, a := range keymap.Actions() {
		keys := keymap.Config{}.KeysFor(a.Name)
		if a.Name == "quit" {
			keys = keys[:len(keys)-1] // ctrl+c is always there: not worth writing down
		}
		b[a.Name] = keys
	}
	return marshal(b)
}

// marshal writes the bindings in the registry's order, so the file reads like
// `vandag-tui keys`.
func marshal(b map[string][]string) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("{\n  \"version\": 1,\n  \"bindings\": {\n")
	acts := keymap.Actions()
	for i, a := range acts {
		keys, err := json.Marshal(b[a.Name])
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&buf, "    %q: %s", a.Name, keys)
		if i < len(acts)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString("  }\n}\n")
	return buf.Bytes(), nil
}

// ErrExists is Init's refusal to overwrite.
var ErrExists = errors.New("keys file already exists")

// Init writes the starter file at path. It refuses to replace an existing file
// unless force is set.
func Init(path string, force bool) (err error) {
	if path == "" {
		return errors.New("keysfile: no config directory to keep the file in")
	}
	if !force {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%w: %s (use --force to replace it)", ErrExists, path)
		}
	}
	data, err := Starter()
	if err != nil {
		return err
	}
	target := path
	if real, rerr := filepath.EvalSymlinks(path); rerr == nil {
		target = real // a symlinked file is written through
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("keysfile: create %s: %w", dir, err)
	}
	// vandag's own directory: an older or looser one is made private too. A
	// symlinked file's real directory (a dotfiles repo, say) is not ours.
	if dir == filepath.Dir(path) {
		if err := os.Chmod(dir, dirPerm); err != nil {
			return fmt.Errorf("keysfile: secure %s: %w", dir, err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".keys-*.tmp")
	if err != nil {
		return fmt.Errorf("keysfile: create temp file: %w", err)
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
	if err = os.Rename(name, target); err != nil {
		return fmt.Errorf("keysfile: replace %s: %w", target, err)
	}
	return nil
}
