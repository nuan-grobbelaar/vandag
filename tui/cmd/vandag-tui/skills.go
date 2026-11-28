package main

// `vandag-tui skills list|print|install`: the Claude Code skills embedded in
// the binary (internal/skills).

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"vandag/tui/internal/skills"
)

func skillsUsage(w io.Writer) {
	fmt.Fprint(w, `usage: vandag-tui skills list
       vandag-tui skills print <name>
       vandag-tui skills install [--dir DIR] [--force]

Claude Code skills that work with the vandag MCP server (vandag-tui mcp).
install writes DIR/<name>/SKILL.md for each skill; DIR defaults to
~/.claude/skills. It will not overwrite a different file without --force.
`)
}

func runSkills(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		skillsUsage(stderr)
		return 2
	}
	switch args[0] {
	case "list":
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		for _, s := range skills.All() {
			fmt.Fprintf(tw, "%s\t%s\n", s.Name, s.Description)
		}
		_ = tw.Flush()
		return 0
	case "print":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "skills print: give one skill name")
			return 2
		}
		s, ok := skills.Get(args[1])
		if !ok {
			fmt.Fprintf(stderr, "skills print: no skill %q (have: %s)\n", args[1], strings.Join(skills.Names(), ", "))
			return 2
		}
		_, _ = stdout.Write(s.File)
		return 0
	case "install":
		fs := flag.NewFlagSet("skills install", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dir := fs.String("dir", "", "directory to install into (default ~/.claude/skills)")
		force := fs.Bool("force", false, "overwrite files that differ")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, "skills install: unexpected argument %q\n", fs.Arg(0))
			return 2
		}
		target := *dir
		if target == "" {
			d, err := skills.DefaultDir()
			if err != nil {
				fmt.Fprintln(stderr, "skills install:", err)
				return 1
			}
			target = d
		}
		if err := skills.Install(target, *force, stdout); err != nil {
			fmt.Fprintln(stderr, "skills install:", err)
			return 1
		}
		return 0
	case "help", "-h", "--help":
		skillsUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "skills: unknown command %q\n\n", args[0])
		skillsUsage(stderr)
		return 2
	}
}
