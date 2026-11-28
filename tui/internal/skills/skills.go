// Package skills holds the Claude Code skills that ship inside vandag-tui and
// installs them. Each skill is a SKILL.md under <name>/, embedded in the
// binary: YAML frontmatter with name and description, then instructions for
// the model. The same instructions are also served as MCP prompts.
package skills

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed vandag-*/SKILL.md
var files embed.FS

// Skill is one embedded skill.
type Skill struct {
	// Name matches the directory and the frontmatter name.
	Name string
	// Description is the frontmatter description: when to use the skill.
	Description string
	// File is the whole SKILL.md, frontmatter included.
	File []byte
	// Body is File without the frontmatter.
	Body string
}

// ParseFrontmatter splits a SKILL.md into its frontmatter keys and the body.
// It understands what the skills use: a leading "---" line, "key: value"
// lines (the value may be wrapped in single or double quotes), a closing
// "---" line. Anything else is an error.
func ParseFrontmatter(data []byte) (meta map[string]string, body string, err error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return nil, "", errors.New("no frontmatter: the file must start with ---")
	}
	head, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return nil, "", errors.New("frontmatter is not closed with ---")
	}
	meta = map[string]string{}
	for _, line := range strings.Split(head, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(k) == "" || strings.HasPrefix(line, " ") {
			return nil, "", fmt.Errorf("frontmatter line %q is not key: value", line)
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		meta[strings.TrimSpace(k)] = v
	}
	return meta, strings.TrimLeft(body, "\n"), nil
}

// All returns every embedded skill, sorted by name.
func All() []Skill {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		panic("skills: " + err.Error())
	}
	var out []Skill
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		data, err := files.ReadFile(e.Name() + "/SKILL.md")
		if err != nil {
			panic("skills: " + err.Error())
		}
		meta, body, err := ParseFrontmatter(data)
		if err != nil {
			panic("skills: " + e.Name() + ": " + err.Error())
		}
		out = append(out, Skill{Name: meta["name"], Description: meta["description"], File: data, Body: body})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns the skill called name.
func Get(name string) (Skill, bool) {
	for _, s := range All() {
		if s.Name == name {
			return s, true
		}
	}
	return Skill{}, false
}

// Names lists the skill names.
func Names() []string {
	var out []string
	for _, s := range All() {
		out = append(out, s.Name)
	}
	return out
}

// DefaultDir is ~/.claude/skills, where Claude Code looks for personal skills.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot find the home directory (use --dir): %w", err)
	}
	return filepath.Join(home, ".claude", "skills"), nil
}

// Install writes every skill to dir/<name>/SKILL.md and says what it did on
// out. A different existing file is not overwritten unless force is set (and
// nothing at all is written if any file conflicts). Directories are created
// 0755 and files 0644.
//
// Every lookup, mkdir and create below dir goes through an os.Root opened on
// dir (and one on each skill directory), so a symlink swapped in while the
// install runs cannot send a write outside dir: the kernel-checked root
// refuses to leave it. A symlink at dir/<name> or dir/<name>/SKILL.md is also
// refused outright, with or without force. dir itself may be a symlink (that
// is the caller's choice). Overwriting a file removes it and creates it again
// (exclusively), so it is not atomic.
func Install(dir string, force bool, out io.Writer) error {
	all := All()
	if dir == "" {
		return errors.New("empty install directory")
	}
	var root *os.Root
	switch fi, err := os.Stat(dir); {
	case err == nil && !fi.IsDir():
		return fmt.Errorf("%s is not a directory", dir)
	case err == nil:
		r, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		root = r
		defer func() { _ = root.Close() }()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	type job struct {
		skill     Skill
		dirExists bool
		unchanged bool
	}
	var jobs []job
	var problems []string
	for _, s := range all {
		j := job{skill: s}
		if root != nil {
			switch fi, err := root.Lstat(s.Name); {
			case err == nil && fi.Mode()&os.ModeSymlink != 0:
				return fmt.Errorf("refusing to write through a symlink: %s", filepath.Join(dir, s.Name))
			case err == nil && !fi.IsDir():
				return fmt.Errorf("%s exists and is not a directory", filepath.Join(dir, s.Name))
			case err == nil:
				j.dirExists = true
			case !errors.Is(err, fs.ErrNotExist):
				return err
			}
		}
		if j.dirExists {
			file := filepath.Join(dir, s.Name, "SKILL.md")
			rel := s.Name + "/SKILL.md"
			switch fi, err := root.Lstat(rel); {
			case err == nil && fi.Mode()&os.ModeSymlink != 0:
				return fmt.Errorf("refusing to write through a symlink: %s", file)
			case err == nil && !fi.Mode().IsRegular():
				return fmt.Errorf("%s exists and is not a regular file", file)
			case err == nil:
				f, err := root.Open(rel)
				if err != nil {
					return err
				}
				cur, rerr := io.ReadAll(f)
				_ = f.Close()
				if rerr != nil {
					return rerr
				}
				if bytes.Equal(cur, s.File) {
					j.unchanged = true
				} else if !force {
					problems = append(problems, file)
				}
			case !errors.Is(err, fs.ErrNotExist):
				return err
			}
		}
		jobs = append(jobs, j)
	}
	if len(problems) > 0 {
		return fmt.Errorf("these files exist and differ (use --force to overwrite): %s", strings.Join(problems, ", "))
	}

	if root == nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		r, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		root = r
		defer func() { _ = root.Close() }()
	}
	for _, j := range jobs {
		file := filepath.Join(dir, j.skill.Name, "SKILL.md")
		if j.unchanged {
			fmt.Fprintf(out, "unchanged %s\n", file)
			continue
		}
		if err := writeSkill(root, j.skill, j.dirExists); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		fmt.Fprintf(out, "wrote %s\n", file)
	}
	return nil
}

// writeSkill creates (or replaces) name/SKILL.md inside root.
func writeSkill(root *os.Root, s Skill, dirExists bool) error {
	if !dirExists {
		if err := root.Mkdir(s.Name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		d, err := root.Open(s.Name)
		if err != nil {
			return err
		}
		err = d.Chmod(0o755) // not the umask's business
		_ = d.Close()
		if err != nil {
			return err
		}
	}
	sub, err := root.OpenRoot(s.Name) // refuses a symlink that leads out of dir
	if err != nil {
		return err
	}
	defer func() { _ = sub.Close() }()
	if fi, err := sub.Lstat("SKILL.md"); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return errors.New("refusing to replace a symlink or non-regular file")
		}
		if err := sub.Remove("SKILL.md"); err != nil {
			return err
		}
	}
	f, err := sub.OpenFile("SKILL.md", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(s.File); err != nil {
		_ = f.Close()
		_ = sub.Remove("SKILL.md")
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
