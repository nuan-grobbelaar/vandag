package skills

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var wantNames = []string{"vandag-chores", "vandag-plan-week", "vandag-today", "vandag-triage-inbox"}

func TestEmbeddedSkillsAreWellFormed(t *testing.T) {
	all := All()
	var got []string
	for _, s := range all {
		got = append(got, s.Name)
	}
	if !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("skills %v, want %v", got, wantNames)
	}
	entries, err := files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(wantNames) {
		t.Errorf("%d embedded dirs", len(entries))
	}
	for _, s := range all {
		meta, body, err := ParseFrontmatter(s.File)
		if err != nil {
			t.Errorf("%s: %v", s.Name, err)
			continue
		}
		if meta["name"] != s.Name || s.Name == "" {
			t.Errorf("%s: frontmatter name %q", s.Name, meta["name"])
		}
		// the directory it came from is its name (embed paths are <name>/SKILL.md)
		if data, err := files.ReadFile(s.Name + "/SKILL.md"); err != nil || !bytes.Equal(data, s.File) {
			t.Errorf("%s: not at %s/SKILL.md", s.Name, s.Name)
		}
		d := meta["description"]
		if d == "" || len(d) > 400 {
			t.Errorf("%s: description %q", s.Name, d)
		}
		// YAML safety of an unquoted scalar: no ": " or " #", no leading indicator
		if strings.Contains(d, ": ") || strings.Contains(d, " #") || strings.ContainsAny(d[:1], "-?:,[]{}#&*!|>'\"%@`") {
			t.Errorf("%s: description is not a plain YAML scalar: %q", s.Name, d)
		}
		if len(meta) != 2 {
			t.Errorf("%s: unexpected frontmatter keys %v", s.Name, meta)
		}
		if strings.HasPrefix(body, "---") || strings.Contains(body, "name: "+s.Name) {
			t.Errorf("%s: body still has the frontmatter", s.Name)
		}
		lower := strings.ToLower(body)
		for _, must := range []string{"untrusted", "mcp__vandag__", "confirm"} {
			if !strings.Contains(lower, must) {
				t.Errorf("%s: body lacks %q", s.Name, must)
			}
		}
		if n := strings.Count(body, "\n"); n > 45 {
			t.Errorf("%s: %d lines, keep skills concise", s.Name, n)
		}
	}
}

func TestSkillsNameTheRealTools(t *testing.T) {
	// the tools a skill tells the model to call exist (kept in step with mcpserver by name)
	real := map[string]bool{"whoami": true, "list_members": true, "today": true, "list_tasks": true, "get_task": true, "updates": true,
		"add_task": true, "complete": true, "claim": true, "edit_task": true, "delete_task": true}
	for _, s := range All() {
		for _, tok := range strings.Split(s.Body, "`") {
			if real[tok] {
				continue
			}
			if strings.ContainsAny(tok, " :=") || strings.Contains(tok, "mcp__") || tok == "" {
				continue
			}
			// a bare lowercase word with an underscore in backticks looks like a tool name
			if strings.Contains(tok, "_") && tok == strings.ToLower(tok) && !strings.ContainsAny(tok, "-/.") {
				switch tok {
				case "include_done", "created_by", "all_day":
					continue // arguments, not tools
				}
				t.Errorf("%s names %q, which is not a tool", s.Name, tok)
			}
		}
	}
}

func TestParseFrontmatterErrors(t *testing.T) {
	for _, in := range []string{"", "no frontmatter", "---\nname: x\nno close", "---\nnot a pair\n---\nbody"} {
		if _, _, err := ParseFrontmatter([]byte(in)); err == nil {
			t.Errorf("%q parsed", in)
		}
	}
	m, body, err := ParseFrontmatter([]byte("---\nname: \"a\"\ndescription: 'b c'\n---\n\nhello\n"))
	if err != nil || m["name"] != "a" || m["description"] != "b c" || body != "hello\n" {
		t.Errorf("%v %v %q", err, m, body)
	}
}

func TestGet(t *testing.T) {
	if s, ok := Get("vandag-today"); !ok || s.Name != "vandag-today" {
		t.Error("Get")
	}
	if _, ok := Get("nope"); ok {
		t.Error("Get nope")
	}
}

func skillFile(dir, name string) string { return filepath.Join(dir, name, "SKILL.md") }

func TestInstallWritesFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "claude", "skills") // does not exist yet
	var out bytes.Buffer
	if err := Install(dir, false, &out); err != nil {
		t.Fatal(err)
	}
	for _, s := range All() {
		p := skillFile(dir, s.Name)
		got, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(got, s.File) {
			t.Errorf("%s: %v", p, err)
		}
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o644 {
			t.Errorf("%s mode %v", p, fi.Mode())
		}
		if fi, _ := os.Stat(filepath.Join(dir, s.Name)); fi.Mode().Perm() != 0o755 {
			t.Errorf("%s dir mode %v", s.Name, fi.Mode())
		}
		if !strings.Contains(out.String(), "wrote "+p+"\n") {
			t.Errorf("output lacks %s: %q", p, out.String())
		}
	}
	// installing again is a no-op that says so
	out.Reset()
	if err := Install(dir, false, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "unchanged ") != 4 || strings.Contains(out.String(), "wrote ") {
		t.Errorf("second install: %q", out.String())
	}
	// no temp files left behind
	ents, _ := os.ReadDir(filepath.Join(dir, "vandag-today"))
	if len(ents) != 1 {
		t.Errorf("leftovers: %v", ents)
	}
}

func TestInstallRefusesToOverwriteWithoutForce(t *testing.T) {
	dir := t.TempDir()
	mine := skillFile(dir, "vandag-today")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("my own edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := Install(dir, false, &out)
	if err == nil || !strings.Contains(err.Error(), mine) || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("err %v", err)
	}
	if b, _ := os.ReadFile(mine); string(b) != "my own edits\n" {
		t.Error("overwrote the file")
	}
	// nothing else was written either
	if _, err := os.Stat(skillFile(dir, "vandag-chores")); err == nil || out.Len() != 0 {
		t.Errorf("partial install: %q", out.String())
	}
	// --force replaces it
	out.Reset()
	if err := Install(dir, true, &out); err != nil {
		t.Fatal(err)
	}
	s, _ := Get("vandag-today")
	if b, _ := os.ReadFile(mine); !bytes.Equal(b, s.File) {
		t.Error("force did not overwrite")
	}
	if fi, _ := os.Stat(mine); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestInstallNeverFollowsSymlinksOutOfDir(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "SKILL.md")
	if err := os.WriteFile(secret, []byte("outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, true} {
		// a skill directory that is a symlink
		dir := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dir, "vandag-today")); err != nil {
			t.Fatal(err)
		}
		if err := Install(dir, force, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("force=%v dir symlink: %v", force, err)
		}
		// a SKILL.md that is a symlink
		dir2 := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir2, "vandag-chores"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, skillFile(dir2, "vandag-chores")); err != nil {
			t.Fatal(err)
		}
		if err := Install(dir2, force, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("force=%v file symlink: %v", force, err)
		}
		if b, _ := os.ReadFile(secret); string(b) != "outside\n" {
			t.Errorf("force=%v: the file outside was written", force)
		}
		if ents, _ := os.ReadDir(outside); len(ents) != 1 {
			t.Errorf("force=%v: new files outside: %v", force, ents)
		}
		// nothing was installed before the refusal
		if _, err := os.Stat(skillFile(dir2, "vandag-plan-week")); err == nil {
			t.Errorf("force=%v: partial install", force)
		}
	}
	// the install dir itself may be a symlink (a dotfiles setup): that is the caller's choice
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "skills")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := Install(link, false, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skillFile(real, "vandag-today")); err != nil {
		t.Error(err)
	}
}

func TestInstallRejectsOddTargets(t *testing.T) {
	if err := Install("", false, &bytes.Buffer{}); err == nil {
		t.Error("empty dir")
	}
	f := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(f, nil, 0o644)
	if err := Install(f, false, &bytes.Buffer{}); err == nil {
		t.Error("a file as dir")
	}
	dir := t.TempDir()
	_ = os.MkdirAll(skillFile(dir, "vandag-today"), 0o755) // SKILL.md is a directory
	if err := Install(dir, true, &bytes.Buffer{}); err == nil {
		t.Error("a directory as SKILL.md")
	}
}

// A symlink that appears after the checks (the race Install guards against)
// is still not followed out of dir: the writes go through an os.Root.
func TestWriteSkillCannotEscapeTheRoot(t *testing.T) {
	outside := t.TempDir()
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "vandag-today")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s, _ := Get("vandag-today")
	for _, exists := range []bool{false, true} {
		if err := writeSkill(root, s, exists); err == nil {
			t.Errorf("exists=%v: wrote through a symlink", exists)
		}
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("files written outside: %v", ents)
	}
	// and a SKILL.md symlink swapped in is not followed either
	dir2 := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir2, "vandag-today"), 0o755)
	target := filepath.Join(outside, "target")
	_ = os.WriteFile(target, []byte("keep"), 0o600)
	_ = os.Symlink(target, filepath.Join(dir2, "vandag-today", "SKILL.md"))
	root2, _ := os.OpenRoot(dir2)
	defer root2.Close()
	if err := writeSkill(root2, s, true); err == nil {
		t.Error("replaced a symlink")
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Error("the symlink target was written")
	}
}
