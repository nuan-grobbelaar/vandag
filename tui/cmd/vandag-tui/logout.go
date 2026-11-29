package main

// `vandag-tui logout` (§11.3) and the sign-out the Account screen shares with
// it: the saved sign-in of one server goes, then this machine's copy of that
// account's data (read cache, seen stamp, write queue). Nothing is revoked on
// the server: the token stays valid there until it expires (§9.6), which is
// why every message says "signed out on this machine".

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/cache"
	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/writequeue"
)

// queuedError is signOutLocal's refusal: changes that never reached the server
// are still queued (n of them), or the queue file cannot be read so it is not
// known what it holds; and force was not given.
type queuedError struct {
	n          int
	unreadable bool
}

func (e *queuedError) Error() string {
	switch {
	case e.unreadable:
		return "the offline queue file cannot be read, so it is not known whether changes are waiting in it"
	case e.n == 1:
		return "1 change is still waiting to be sent"
	}
	return fmt.Sprintf("%d changes are still waiting to be sent", e.n)
}

// advice is the line under the refusal.
func (e *queuedError) advice() string {
	if e.unreadable {
		return "Run again with --force to delete it."
	}
	return "Go online first so they are sent, or run again with --force to delete them."
}

func unsent(n int) string {
	if n == 1 {
		return "1 unsent change"
	}
	return fmt.Sprintf("%d unsent changes", n)
}

// signOutResult is what signOutLocal did.
type signOutResult struct {
	// SignedOut: the saved sign-in is gone (also true with a later error, when
	// part of this machine's copy of the account's data could not be removed).
	SignedOut bool
	// NotSignedIn: there was no saved sign-in; nothing was touched.
	NotSignedIn bool
	// Queued is how many unsent changes the account had.
	Queued int
	// NoAccount: the saved token did not name a user, so the per-user files
	// could not be found.
	NoAccount bool
}

// queueFile and cacheFile are the files of (scope, user), the scope being
// scopeKey(server, household).
func (d tuiDeps) queueFile(scope, user string) string {
	if d.queuePath != "" {
		return d.queuePath
	}
	p, _ := writequeue.DefaultPath(scope, user)
	return p
}

func (d tuiDeps) cacheFile(scope, user string) string {
	if d.cachePath != "" {
		return d.cachePath
	}
	p, _ := cache.DefaultPath(scope, user)
	return p
}

// scopesOn are the file scopes of a server's account: the plain server (the
// files of before several households, or of a context with none chosen) and one
// per household that a context on the server has (§11.9.5). Files of a
// household no context names any more are not found.
func (d tuiDeps) scopesOn(base string) []string {
	scopes := []string{base}
	f, err := d.contextStore().Load()
	if err != nil {
		return scopes
	}
	seen := map[string]bool{}
	for _, n := range f.Names() {
		if c := f.Contexts[n]; c.Kind == contexts.KindServer && c.Server == base && c.Household != "" && !seen[c.Household] {
			seen[c.Household] = true
			scopes = append(scopes, scopeKey(base, c.Household))
		}
	}
	return scopes
}

// signOutLocal signs out of base on this machine. The user id is read from the
// stored token before it is deleted, to find the per-user files. With changes
// queued and force false it does nothing and returns a *queuedError. The write
// queue file is deleted under its lock.
func (d tuiDeps) signOutLocal(base string, force bool) (signOutResult, error) {
	creds, err := d.store.Load(base)
	switch {
	case errors.Is(err, authstore.ErrNotFound):
		return signOutResult{NotSignedIn: true}, nil
	case err != nil:
		return signOutResult{}, fmt.Errorf("could not read the saved sign-in: %w", err)
	}
	user := jwtUserID(creds.Token)
	res := signOutResult{NoAccount: user == ""}
	// The queue first, check and delete in one step under its lock: changes
	// that never reached the server are not thrown away without --force, and
	// nothing else is touched when it refuses.
	scopes := d.scopesOn(base)
	for _, scope := range scopes {
		n, err := writequeue.Discard(d.queueFile(scope, user), force)
		res.Queued += n
		switch {
		case errors.Is(err, writequeue.ErrNotEmpty):
			return res, &queuedError{n: n}
		case errors.Is(err, writequeue.ErrUnreadable):
			return res, &queuedError{unreadable: true}
		case err != nil:
			return res, fmt.Errorf("could not remove the offline queue: %w", err)
		}
		if d.queuePath != "" {
			break // one explicit file: the same for every scope
		}
	}
	if err := d.store.Delete(base); err != nil {
		return res, fmt.Errorf("could not remove the saved sign-in: %w", err)
	}
	res.SignedOut = true
	var errs []error
	for _, scope := range scopes {
		if user != "" || d.cachePath != "" {
			if err := os.Remove(d.cacheFile(scope, user)); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		if user != "" {
			if path := d.seenFile(); path != "" {
				if err := seenstore.New(path, scope, user).Forget(); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return res, fmt.Errorf("signed out, but could not remove everything this machine kept for the account: %w", err)
	}
	return res, nil
}

// logoutCmd is `vandag-tui logout [--context NAME] [--force]`.
func (d tuiDeps) logoutCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("logout", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", os.Getenv("VANDAG_SERVER"), "sign out of this server (an ad-hoc context; or $VANDAG_SERVER)")
	name := fs.String("context", os.Getenv("VANDAG_CONTEXT"), "the context to sign out of (or $VANDAG_CONTEXT)")
	force := fs.Bool("force", false, "also delete changes that were never sent to the server")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "logout:", domain.SanitizeText(err.Error()))
		return exitCode(err)
	}
	if fs.NArg() > 0 {
		return fail(usagef("unexpected argument %q", domain.SanitizeText(fs.Arg(0))))
	}
	t, err := d.resolveContext(requestFrom(fs, *server, *name))
	if err != nil {
		return fail(err)
	}
	if t.Local != nil {
		return fail(localError(t.Name, "sign out of"))
	}
	if t.Base == "" {
		return fail(usagef("no context or server to sign out of: use --context NAME or --server URL"))
	}
	res, err := d.signOutLocal(t.Base, *force)
	var qe *queuedError
	switch {
	case errors.As(err, &qe):
		fmt.Fprintf(stderr, "logout: %s (%s).\n%s\n", qe.Error(), t.Base, qe.advice())
		return 1
	case res.NotSignedIn:
		fmt.Fprintf(stdout, "Not signed in to %s on this machine; nothing to do.\n", t.Base)
		return 0
	}
	if res.SignedOut {
		d.reportSignOut(stdout, t, res)
	}
	if err != nil {
		return fail(err)
	}
	return 0
}

func (d tuiDeps) reportSignOut(out io.Writer, t target, res signOutResult) {
	what := t.Base
	if t.Name != "" {
		what = fmt.Sprintf("%s (%s)", t.Name, t.Base)
	}
	fmt.Fprintf(out, "Signed out of %s on this machine.\n", what)
	if others := t.File.OnServer(t.Base, t.Name); len(others) > 0 {
		fmt.Fprintf(out, "The sign-in is shared per server, so these contexts are signed out too: %s.\n", strings.Join(others, ", "))
	}
	if res.Queued > 0 {
		fmt.Fprintf(out, "Deleted %s.\n", unsent(res.Queued))
	}
	if res.NoAccount {
		fmt.Fprintln(out, "The saved sign-in did not say which account it was, so this machine's cached data for it was not removed.")
	}
}
