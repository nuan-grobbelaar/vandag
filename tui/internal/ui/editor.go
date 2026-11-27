package ui

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"vandag/tui/internal/domain"
)

// editorNotes turns what $EDITOR left in the temp file into form text: line
// endings normalised (CRLF and lone CR become LF), control sequences
// stripped, trailing newlines trimmed.
func editorNotes(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	return strings.TrimRight(domain.SanitizeText(raw), "\n")
}

// splitWords splits an $EDITOR setting into words the way a shell would for
// the simple cases, without running one: spaces separate words, single and
// double quotes group, and a backslash escapes the next character (outside
// single quotes).
func splitWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			switch {
			case r == '"':
				quote = 0
			case r == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\'):
				i++
				cur.WriteRune(rs[i])
			default:
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == '\\' && i+1 < len(rs) && runtime.GOOS != "windows": // a Windows path keeps its backslashes
			i++
			cur.WriteRune(rs[i])
			inWord = true
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// SweepStaleNotes removes leftover notes temp files (vandag-notes-*.md) in
// dir that are older than maxAge and owned by the current user, so a crash
// while $EDITOR was open does not leave notes lying around in plain text.
// Best effort: every error is ignored. Call it once at startup with
// os.TempDir().
func SweepStaleNotes(dir string, now time.Time, maxAge time.Duration) {
	files, _ := filepath.Glob(filepath.Join(dir, "vandag-notes-*.md"))
	for _, f := range files {
		st, err := os.Lstat(f)
		if err != nil || !st.Mode().IsRegular() || now.Sub(st.ModTime()) < maxAge || !ownedByMe(st) {
			continue
		}
		_ = os.Remove(f)
	}
}
