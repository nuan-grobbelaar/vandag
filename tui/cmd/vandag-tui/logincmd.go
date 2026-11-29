package main

// `vandag-tui login [--context NAME] [--server URL]` (§11.3): the plain-text
// device sign-in of §9.5, now aware of contexts. The sign-in itself is login
// in main.go; this is which server it signs in to and what the contexts file
// says afterwards.

import (
	"context"
	"flag"
	"fmt"
	"io"

	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
)

// loginPlan is what a `login` command line means.
type loginPlan struct {
	base string
	// name, with record, is the context to create or update and make current
	// once the sign-in worked (--context with --server).
	name   string
	record bool
	// adopt: with only --server, add a `default` context if the file has none
	// on this server.
	adopt bool
}

// planLogin works out the server and the file update from the flags: both
// --context and --server create or update that context; --server alone is
// today's behaviour plus a `default` context when none is on that server;
// --context alone signs in to that context's server; neither falls back to
// the environment and `current`, as every other entry point does.
func (d tuiDeps) planLogin(server, name string, serverSet, nameSet bool) (loginPlan, error) {
	store := d.contextStore()
	switch {
	case serverSet && nameSet:
		if err := contexts.ValidName(name); err != nil {
			return loginPlan{}, usagef("%v", err)
		}
		base, err := normalizeServer(server)
		if err != nil {
			return loginPlan{}, &usageError{err.Error()}
		}
		f, err := store.Load()
		if err != nil {
			return loginPlan{}, err
		}
		if err := f.Set(name, base); err != nil { // refused now, not after the sign-in
			return loginPlan{}, err
		}
		return loginPlan{base: base, name: name, record: true}, nil
	case serverSet:
		base, err := normalizeServer(server)
		if err != nil {
			return loginPlan{}, &usageError{err.Error()}
		}
		return loginPlan{base: base, adopt: true}, nil
	}
	r := envRequest()
	if nameSet {
		r = ctxRequest{Context: name, ContextSrc: "--context"}
	}
	t, err := d.resolveContext(r)
	if err != nil {
		return loginPlan{}, err
	}
	if t.Local != nil {
		return loginPlan{}, localError(t.Name, "sign in to")
	}
	if t.Base == "" {
		if t.Prefill != "" { // a remembered server that is not usable
			_, err := parseServer(t.Prefill)
			return loginPlan{}, fmt.Errorf("the saved server address %w; use --server URL", err)
		}
		return loginPlan{}, usagef("--server or --context is required (there is no current context)")
	}
	return loginPlan{base: t.Base}, nil
}

// record writes what the plan says to the contexts file after a sign-in.
func (d tuiDeps) record(p loginPlan) error {
	store := d.contextStore()
	switch {
	case p.record:
		return store.Update(func(f *contexts.File) error {
			if err := f.Set(p.name, p.base); err != nil {
				return err
			}
			return f.Use(p.name)
		})
	case p.adopt:
		f, err := store.Load()
		if err != nil {
			return err
		}
		if _, ok := f.FirstOnServer(p.base); ok {
			return nil
		}
		return store.Update(func(f *contexts.File) error {
			name := f.FreeName(contexts.DefaultName)
			if err := f.Set(name, p.base); err != nil {
				return err
			}
			return f.Use(name)
		})
	}
	return nil
}

// loginCmd is the `login` subcommand with d's store and browser.
func (d tuiDeps) loginCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", "", "PocketBase server URL, e.g. https://vandag.example.com")
	name := fs.String("context", "", "the context to sign in to (with --server: create or update it)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "login:", domain.SanitizeText(err.Error()))
		return exitCode(err)
	}
	if fs.NArg() > 0 {
		return fail(usagef("unexpected argument %q", domain.SanitizeText(fs.Arg(0))))
	}
	plan, err := d.planLogin(*server, *name, *server != "", *name != "")
	if err != nil {
		return fail(err)
	}
	open := d.open
	if open == nil {
		open = func(string) (bool, error) { return false, nil } // a test, or a caller with no browser
	}
	if err := login(ctx, plan.base, stdout, loginDeps{store: d.store, open: open}); err != nil {
		return fail(err)
	}
	if err := d.record(plan); err != nil {
		return fail(fmt.Errorf("signed in, but the contexts file was not updated: %w", err))
	}
	return 0
}
