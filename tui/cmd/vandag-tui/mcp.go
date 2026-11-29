package main

// `vandag-tui mcp`: the MCP server (internal/mcpserver) over stdio. This file
// is only the wiring: it resolves the server like the TUI does and builds the
// connect function from the TUI's own connect/refresher, so the stored
// sign-in is used and refreshed in exactly the same way.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/mcpserver"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui"
)

// runMCP is the `mcp` subcommand with the real token store and terminal streams.
func runMCP(args []string, stdin io.ReadCloser, stdout, stderr io.Writer) int {
	store, err := authstore.New()
	if err != nil {
		fmt.Fprintln(stderr, "vandag-tui mcp:", domain.SanitizeText(err.Error()))
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runMCPWith(ctx, args, stdin, stdout, stderr, tuiDeps{store: store, newClient: pbapi.New})
}

// runMCPWith serves MCP on stdin/stdout until ctx ends or stdin closes.
// Diagnostics go to stderr; stdout carries the protocol and nothing else.
func runMCPWith(ctx context.Context, args []string, stdin io.ReadCloser, stdout, stderr io.Writer, d tuiDeps) int {
	fs := flag.NewFlagSet("vandag-tui mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", os.Getenv("VANDAG_SERVER"), "PocketBase server URL (or $VANDAG_SERVER)")
	name := fs.String("context", os.Getenv("VANDAG_CONTEXT"), "context to serve (or $VANDAG_CONTEXT)")
	readOnly := fs.Bool("read-only", false, "register only the read tools")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "vandag-tui mcp: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	t, err := d.resolveContext(requestFrom(fs, *server, *name))
	if err != nil {
		fmt.Fprintln(stderr, "vandag-tui mcp:", domain.SanitizeText(err.Error()))
		return exitCode(err)
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	if t.Base == "" && t.Local == nil {
		log.Warn("no server configured: tools will say to sign in (use --context, --server, $VANDAG_SERVER, or sign in with vandag-tui first)")
	}
	svc := mcpserver.New(mcpserver.Config{
		Server:    t.Base,
		Connect:   d.mcpConnectFor(t),
		QueuePath: d.queuePath, CachePath: d.cachePath, SeenPath: d.seenFile(),
		Now:      d.now,
		ReadOnly: *readOnly,
		Version:  versionString(),
		Log:      log,
	})
	if err := svc.Run(ctx, stdin, stdout); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
		fmt.Fprintln(stderr, "vandag-tui mcp:", domain.SanitizeText(err.Error()))
		return 1
	}
	return 0
}

// mcpConnectFor is the connect function for the resolved context: the file for
// a local one (§11.8), else the stored sign-in.
func (d tuiDeps) mcpConnectFor(t target) func(ctx context.Context) (mcpserver.Session, error) {
	if t.Local == nil {
		return d.mcpConnect(t.Base, t.Household)
	}
	return func(context.Context) (mcpserver.Session, error) {
		store, err := d.openLocal(t) // read each time: a file that was bad may be fixed
		if err != nil {
			return mcpserver.Session{}, errors.New(domain.SanitizeText(err.Error()))
		}
		return mcpserver.Session{Client: store, Me: store.Me(), Household: store.HouseholdID(), Local: true, Key: "local/" + t.Name}, nil
	}
}

// mcpConnect is mcpserver.Config.Connect for base and the context's household:
// the stored sign-in, refreshed and resolved to a member by connect, the same
// call the TUI starts with. It never starts a device sign-in. With the server
// unreachable it falls back to the TUI's read cache for identity, so writes can
// still be queued. An account in several households with none chosen is an
// error that says how to choose (§11.9.6).
func (d tuiDeps) mcpConnect(base, household string) func(ctx context.Context) (mcpserver.Session, error) {
	return func(ctx context.Context) (mcpserver.Session, error) {
		if base == "" {
			return mcpserver.Session{}, mcpserver.ErrNotSignedIn
		}
		client := d.newClient(base)
		rf := &refresher{base: base, client: client, store: d.store, now: d.clock()}
		sess := mcpserver.Session{Maybe: rf.maybe, Renew: rf.force, Valid: rf.valid, Scope: scopeKey(base, household)}
		me, _, err := connect(ctx, base, d.store, client, household)
		var choice *ui.ChoiceError
		switch {
		case err == nil:
			_ = d.adoptLegacy(base, me.User, household) // no notice channel here; the queue is kept either way
			sess.Client = pbapi.NewScoped(client, me.Household)
			sess.Me, sess.Household = me, me.Household
			return sess, nil
		case errors.As(err, &choice):
			return mcpserver.Session{}, errors.New(domain.SanitizeText(chooseAdvice(choice)))
		case errors.Is(err, errNoToken), errors.Is(err, errSignedOut):
			return mcpserver.Session{}, mcpserver.ErrNotSignedIn
		case pbapi.IsNetworkFailure(err):
			m, snap, ok := d.mcpOffline(base, household, client)
			if !ok {
				return mcpserver.Session{}, err
			}
			sess.Client = pbapi.NewScoped(client, snap.Household.ID)
			sess.Me, sess.Household, sess.Snapshot, sess.Offline = m, snap.Household.ID, &snap, true
			return sess, nil
		}
		return mcpserver.Session{}, errors.New(domain.SanitizeText(err.Error()))
	}
}

// mcpOffline is the identity and cached household of the last online run (the
// TUI's offlineStart, without the UI).
func (d tuiDeps) mcpOffline(base, household string, client *pbapi.Client) (me domain.Member, snap cache.Snapshot, ok bool) {
	creds, err := d.store.Load(base)
	if err != nil {
		return me, snap, false
	}
	user := jwtUserID(creds.Token)
	if user == "" {
		return me, snap, false
	}
	_ = d.adoptLegacy(base, user, household)
	cpath := d.cachePath
	if cpath == "" {
		cpath, _ = cache.DefaultPath(scopeKey(base, household), user)
	}
	if cpath == "" {
		return me, snap, false
	}
	snap, err = cache.New(cpath).Load()
	if err != nil || snap.Me == "" || snap.Household.ID == "" || (household != "" && snap.Household.ID != household) {
		return me, snap, false
	}
	client.SetToken(creds.Token) // not refreshed: the server could not be asked
	me = domain.Member{ID: snap.Me, User: user, Household: snap.Household.ID}
	for _, m := range snap.Members {
		if m.ID == snap.Me {
			me = m
		}
	}
	return me, snap, true
}
