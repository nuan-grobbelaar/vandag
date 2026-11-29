package main

// Contexts at the command line (§11): choosing the context an entry point
// works on (§11.2, shared by the TUI, `mcp`, `login` and `logout`) and the
// `context` subcommand (§11.3).

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/serverstate"
)

// usageError is a mistake in how a command was called: exit code 2. Every
// other error is a one-line failure: exit code 1.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &usageError{fmt.Sprintf(format, a...)} }

// exitCode is the process exit code for err.
func exitCode(err error) int {
	if _, ok := err.(*usageError); ok {
		return 2
	}
	return 1
}

// contextStore is the contexts file, with serverstate behind it for the
// derived `default`.
func (d tuiDeps) contextStore() contexts.Store {
	path := d.contextsPath
	if path == "" {
		path, _ = contexts.DefaultPath() // no config dir: no file, as for serverstate
	}
	return contexts.Store{Path: path, StatePath: d.stateFile()}
}

// ctxRequest is what the command line and environment said about the context.
// Empty strings are unset; *Src name where a value came from, for messages.
type ctxRequest struct {
	Server, ServerSrc   string
	Context, ContextSrc string
	// Notice is shown on the screen the program opens on: what a sign-out in
	// the run before could not clean up. Not part of resolution.
	Notice string
}

// requestFrom reads --server and --context off fs (their defaults are the
// environment variables) and says which of the two sources each came from.
func requestFrom(fs *flag.FlagSet, server, name string) ctxRequest {
	r := ctxRequest{Server: strings.TrimSpace(server), ServerSrc: "VANDAG_SERVER",
		Context: strings.TrimSpace(name), ContextSrc: "VANDAG_CONTEXT"}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "server":
			r.ServerSrc = "--server"
		case "context":
			r.ContextSrc = "--context"
		}
	})
	return r
}

// envRequest is a request made of the environment alone.
func envRequest() ctxRequest {
	return ctxRequest{Server: strings.TrimSpace(os.Getenv("VANDAG_SERVER")), ServerSrc: "VANDAG_SERVER",
		Context: strings.TrimSpace(os.Getenv("VANDAG_CONTEXT")), ContextSrc: "VANDAG_CONTEXT"}
}

func sourceLabel(src string) string {
	if strings.HasPrefix(src, "--") {
		return src
	}
	return "$" + src
}

// target is the resolved context.
type target struct {
	Name string // the context's name; "" for an ad-hoc server or none at all
	// Base is the normalised server, "" when there is none usable. Prefill is
	// what the Connect screen's field starts with (the remembered server when
	// the context is unusable or there is none).
	Base, Prefill string
	// File is the contexts file as read (empty when it could not be, for an
	// ad-hoc session, which never depends on it).
	File contexts.File
}

// resolveContext is §11.2, first match wins: --server or $VANDAG_SERVER (an
// ad-hoc context, never written to the file), then --context or
// $VANDAG_CONTEXT, then `current`, then nothing (Connect with the remembered
// server in the field). A flag beats the other one's environment variable; two
// flags, or the two variables alone, are a usage error.
func (d tuiDeps) resolveContext(r ctxRequest) (target, error) {
	// A flag beats the environment: --context ignores $VANDAG_SERVER and
	// --server ignores $VANDAG_CONTEXT. A conflict is only two flags, or the
	// two variables with no flag to say which one is meant.
	serverFlag := r.Server != "" && strings.HasPrefix(r.ServerSrc, "--")
	contextFlag := r.Context != "" && strings.HasPrefix(r.ContextSrc, "--")
	switch {
	case serverFlag && contextFlag, r.Server != "" && r.Context != "" && !serverFlag && !contextFlag:
		return target{}, usagef("%s and %s cannot be combined: name a context or a server, not both",
			sourceLabel(r.ServerSrc), sourceLabel(r.ContextSrc))
	case serverFlag:
		r.Context = ""
	case contextFlag:
		r.Server = ""
	}
	store := d.contextStore()
	if r.Server != "" {
		base, err := normalizeFrom(r.ServerSrc, r.Server)
		if err != nil {
			return target{}, &usageError{err.Error()}
		}
		t := target{Base: base, Prefill: base}
		if f, err := store.Load(); err == nil { // only for the account screen's list
			t.File = f
		}
		return t, nil
	}
	f, err := store.Load()
	if err != nil {
		return target{}, err
	}
	t := target{File: f}
	if r.Context != "" {
		c, err := f.Lookup(r.Context)
		if err != nil {
			return target{}, err
		}
		t.Name = r.Context
		return t.open(c, true)
	}
	if name, c, ok := f.CurrentContext(); ok {
		t.Name = name
		return t.open(c, false)
	}
	if p := d.stateFile(); p != "" {
		t.Prefill = serverstate.Store{Path: p}.Load()
	}
	return t, nil
}

// open fills in the server of context c. A local context cannot be opened yet.
// A server address that is not usable is an error when the context was asked
// for by name; for `current` it only prefills the Connect screen, as a
// remembered server always did.
func (t target) open(c contexts.Context, strict bool) (target, error) {
	if c.Kind != contexts.KindServer {
		return target{}, fmt.Errorf("context %q: %w (pick another with --context NAME or: vandag-tui context use NAME)", t.Name, contexts.ErrLocalUnsupported)
	}
	base, err := parseServer(c.Server)
	switch {
	case err == nil:
		t.Base, t.Prefill = base, base
	case strict:
		return target{}, fmt.Errorf("context %q: server address %w", t.Name, err)
	default:
		t.Prefill = c.Server
	}
	return t, nil
}

// ---- the `context` subcommand ----------------------------------------------

func contextUsage(w io.Writer) {
	fmt.Fprint(w, `usage: vandag-tui context                      list contexts (* marks the current one)
       vandag-tui context use NAME             make NAME the current context
       vandag-tui context add NAME --server URL
       vandag-tui context rm NAME              (never signs out)
`)
}

// splitName takes a leading NAME off args so that flags may follow it
// (`context add work --server URL`): the flag package stops at the first
// non-flag argument.
func splitName(args []string) (name string, rest []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}

// contextCmd is `vandag-tui context ...`.
func (d tuiDeps) contextCmd(args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "context:", err)
		return exitCode(err)
	}
	if len(args) == 0 {
		return d.contextList(stdout, fail)
	}
	switch args[0] {
	case "use", "add", "rm":
		return d.contextChange(args[0], args[1:], stdout, stderr, fail)
	case "help", "-h", "--help":
		contextUsage(stdout)
		return 0
	}
	contextUsage(stderr)
	return fail(usagef("unknown context command %q", domain.SanitizeText(args[0])))
}

func (d tuiDeps) contextList(stdout io.Writer, fail func(error) int) int {
	f, err := d.contextStore().Load()
	if err != nil {
		return fail(err)
	}
	if len(f.Contexts) == 0 {
		fmt.Fprintln(stdout, "No contexts yet. Add one with: vandag-tui context add NAME --server URL")
		return 0
	}
	for _, name := range f.Names() {
		c := f.Contexts[name]
		mark := " "
		if name == f.Current {
			mark = "*"
		}
		line := fmt.Sprintf("%s %-32s %s", mark, name, c.Kind)
		if c.Server != "" {
			line += "  " + domain.SanitizeText(c.Server)
		}
		fmt.Fprintln(stdout, line)
	}
	if f.Derived {
		fmt.Fprintln(stdout, "\n(default comes from the last server you signed in to; it is saved to the file when you add, use or remove a context)")
	}
	return 0
}

func (d tuiDeps) contextChange(verb string, args []string, stdout, stderr io.Writer, fail func(error) int) int {
	name, rest := splitName(args)
	fs := flag.NewFlagSet("context "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var server *string
	if verb == "add" {
		server = fs.String("server", "", "PocketBase server URL")
	}
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	if name == "" && fs.NArg() == 1 {
		name = fs.Arg(0)
	} else if fs.NArg() > 0 {
		return fail(usagef("unexpected argument %q", domain.SanitizeText(fs.Arg(0))))
	}
	if name == "" {
		contextUsage(stderr)
		return fail(usagef("%s needs a context NAME", verb))
	}
	store := d.contextStore()
	switch verb {
	case "use":
		if err := store.Update(func(f *contexts.File) error { return f.Use(name) }); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Current context: %s\n", name)
	case "add":
		if err := contexts.ValidName(name); err != nil {
			return fail(usagef("%v", err))
		}
		if *server == "" {
			return fail(usagef("add needs --server URL"))
		}
		base, err := normalizeServer(*server)
		if err != nil {
			return fail(usagef("%v", err))
		}
		if err := store.Update(func(f *contexts.File) error { return f.Add(name, base) }); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Added context %s (%s). Switch to it with: vandag-tui context use %s\n", name, base, name)
	case "rm":
		var c contexts.Context
		err := store.Update(func(f *contexts.File) error {
			var err error
			if c, err = f.Lookup(name); err != nil {
				return err
			}
			return f.Remove(name)
		})
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Removed context %s.", name)
		if c.Server != "" {
			fmt.Fprintf(stdout, " Sign-ins are kept per server, so %s is still signed in (vandag-tui logout --server %s).", domain.SanitizeText(c.Server), domain.SanitizeText(c.Server))
		}
		fmt.Fprintln(stdout)
	}
	return 0
}
