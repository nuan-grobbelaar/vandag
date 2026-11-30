package main

// `vandag-tui keys [init [--force] | path]`: the user's key bindings
// (docs/tui-design.md §12). With no argument it lists every action with its
// current keys and what in keys.json was ignored.

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/keysfile"
	"vandag/tui/internal/ui/keymap"
)

func keysUsage(w io.Writer) {
	fmt.Fprint(w, `usage: vandag-tui keys
       vandag-tui keys init [--force]
       vandag-tui keys path

keys lists every action with the keys it has now (* marks one you changed) and
anything in keys.json that was ignored. init writes a starter keys.json with
every action and its default keys; it will not replace an existing file
without --force. path prints where the file is.
`)
}

// keysFile is the keys file ("" when there is nowhere).
func (d tuiDeps) keysFile() string {
	if d.keysPath != "" {
		return d.keysPath
	}
	p, err := keysfile.DefaultPath()
	if err != nil {
		return ""
	}
	return p
}

func (d tuiDeps) keysCmd(args []string, stdout, stderr io.Writer) int {
	path := d.keysFile()
	if len(args) == 0 {
		return keysList(path, stdout)
	}
	switch args[0] {
	case "path":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "keys path: unexpected argument %q\n", args[1])
			return 2
		}
		if path == "" {
			fmt.Fprintln(stderr, "keys path: no config directory on this machine")
			return 1
		}
		fmt.Fprintln(stdout, path)
		return 0
	case "init":
		fs := flag.NewFlagSet("keys init", flag.ContinueOnError)
		fs.SetOutput(stderr)
		force := fs.Bool("force", false, "replace an existing keys.json")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, "keys init: unexpected argument %q\n", fs.Arg(0))
			return 2
		}
		if err := keysfile.Init(path, *force); err != nil {
			fmt.Fprintln(stderr, "keys init:", domain.SanitizeText(err.Error()))
			return 1
		}
		fmt.Fprintln(stdout, "wrote", path)
		return 0
	case "help", "-h", "--help":
		keysUsage(stdout)
		return 0
	}
	fmt.Fprintf(stderr, "keys: unknown argument %q\n\n", args[0])
	keysUsage(stderr)
	return 2
}

// keysList prints the table. Exit 1 when the file as a whole cannot be used
// (the defaults are printed all the same).
func keysList(path string, stdout io.Writer) int {
	res := keysfile.Load(path)
	switch {
	case path == "":
		fmt.Fprintln(stdout, "keys file: none (no config directory); default keys")
	case !res.Exists:
		fmt.Fprintf(stdout, "keys file: %s (not there: default keys; vandag-tui keys init writes one)\n", path)
	default:
		fmt.Fprintf(stdout, "keys file: %s\n", path)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "\nACTION\tKEYS\tDEFAULT\tWHAT IT DOES")
	for _, a := range keymap.Actions() {
		cur := keyList(res.Config.KeysFor(a.Name))
		def, mark := "", " "
		if res.Config.Overridden(a.Name) {
			def, mark = keyList(keymap.Config{}.KeysFor(a.Name)), "*"
		}
		req := ""
		if a.Required {
			req = " (cannot be unbound)"
		}
		fmt.Fprintf(tw, "%s%s\t%s\t%s\t%s%s\n", mark, a.Name, cur, def, a.Desc, req)
	}
	_ = tw.Flush()
	fmt.Fprintln(stdout, "\nctrl+c always quits and cannot be rebound.")
	code := 0
	if res.Err != nil {
		code = 1
		fmt.Fprintf(stdout, "\nproblem: keys.json %s; every key is the default.\n", domain.SanitizeText(res.Err.Error()))
	}
	if len(res.Problems) > 0 {
		fmt.Fprintf(stdout, "\nignored (%d):\n", len(res.Problems))
		for _, p := range res.Problems {
			fmt.Fprintf(stdout, "  %s\n", domain.SanitizeText(p.String()))
		}
	}
	return code
}

func keyList(keys []string) string {
	if len(keys) == 0 {
		return "(none)"
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = keymap.DisplayKey(k)
	}
	return domain.SanitizeText(strings.Join(out, " "))
}
