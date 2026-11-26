// Command vandag-tui is the terminal client for the vandag family planner.
// With no subcommand it runs the terminal UI; `login` signs in headlessly.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/browser"
	"vandag/tui/internal/cache"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/ui/demo"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/writequeue"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func usage(w io.Writer) {
	fmt.Fprint(w, `usage: vandag-tui [--server URL]
       vandag-tui --demo
       vandag-tui <command> [flags]

With no command, opens the day planner. The server comes from --server or
the VANDAG_SERVER environment variable. --demo opens it on built-in sample
data, with no server or sign-in.

commands:
  login --server URL   sign in with a code approved in your browser
  help                 show this message
`)
}

// run dispatches the subcommand and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") && args[0] != "-h" && args[0] != "--help" {
		return runTUI(args, stderr)
	}
	switch args[0] {
	case "login":
		fs := flag.NewFlagSet("login", flag.ContinueOnError)
		fs.SetOutput(stderr)
		server := fs.String("server", "", "PocketBase server URL, e.g. https://vandag.example.com")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *server == "" {
			fmt.Fprintln(stderr, "login: --server is required")
			return 2
		}
		store, err := authstore.New()
		if err != nil {
			fmt.Fprintln(stderr, "login:", err)
			return 1
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := login(ctx, *server, stdout, loginDeps{store: store, open: browser.Open}); err != nil {
			fmt.Fprintln(stderr, "login:", err)
			return 1
		}
		return 0
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		usage(stderr)
		return 2
	}
}

// loginDeps are the side effects login needs, injectable for tests.
type loginDeps struct {
	store authstore.Store
	open  func(url string) (bool, error)
}

// login runs the device-code flow against server. It never writes the token
// to out.
func login(ctx context.Context, server string, out io.Writer, d loginDeps) error {
	base, err := normalizeServer(server)
	if err != nil {
		return err
	}
	client := pbapi.New(base)

	start, err := client.StartDeviceAuth(ctx, "")
	if err != nil {
		return fmt.Errorf("could not start sign-in: %w", err)
	}

	fmt.Fprintf(out, "To sign in, open:\n  %s\nand enter this code:\n  %s\n\n",
		start.VerificationURI, start.UserCode)
	if opened, err := d.open(start.VerificationURIComplete); err == nil && opened {
		fmt.Fprintln(out, "Opened the approval page in your browser.")
	} else {
		fmt.Fprintf(out, "Open this link on any device to skip typing the code:\n  %s\n", start.VerificationURIComplete)
	}
	fmt.Fprintln(out, "Waiting for approval (Ctrl-C to cancel)...")

	res, err := client.PollDeviceToken(ctx, start)
	if err != nil {
		return pollMessage(err)
	}

	var rec struct {
		Email string `json:"email"`
	}
	_ = json.Unmarshal(res.Record, &rec) // the record is optional for display

	if err := d.store.Save(authstore.Creds{Server: base, Token: res.Token}); err != nil {
		return fmt.Errorf("could not save sign-in: %w", err)
	}
	if rec.Email != "" {
		fmt.Fprintf(out, "Signed in as %s\n", rec.Email)
	} else {
		fmt.Fprintln(out, "Signed in.")
	}
	return nil
}

func pollMessage(err error) error {
	switch {
	case errors.Is(err, pbapi.ErrDenied):
		return errors.New("sign-in was denied")
	case errors.Is(err, pbapi.ErrExpired):
		return errors.New("the code expired; run login again")
	case errors.Is(err, pbapi.ErrInvalidGrant):
		return errors.New("the code was not recognised; run login again")
	case errors.Is(err, context.Canceled):
		return errors.New("cancelled")
	default:
		return err
	}
}

// normalizeServer checks that server is an http(s) origin and strips any
// trailing slash.
func normalizeServer(server string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(server))
	if err != nil {
		return "", fmt.Errorf("invalid --server: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("--server must be an http:// or https:// URL")
	}
	// Plain http would send the auth token in cleartext; only allow it for
	// a server on this machine (local dev).
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return "", errors.New("--server must use https:// (plain http:// is only allowed for localhost)")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// isLoopbackHost reports whether host is localhost, *.localhost, or a
// loopback IP literal (127.0.0.0/8, ::1).
func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// tuiDeps are the side effects of the no-subcommand path, injectable for tests.
type tuiDeps struct {
	store     authstore.Store
	newClient func(base string) *pbapi.Client
	// start runs the interactive program; the default detects the terminal
	// theme and runs bubbletea on the alternate screen.
	start func(cfg ui.Config) error
	// seenPath is the file that remembers when Updates was last left; ""
	// means os.UserConfigDir()/vandag/seen.json.
	seenPath string
	// queuePath and cachePath are the offline write queue and the read cache;
	// "" means the per-server-and-user file in the default directory.
	queuePath, cachePath string
}

// offlineFiles opens the write queue and the read cache of (base, user). A
// queue file that was corrupt is set aside and said so in cfg.Notice; one that
// cannot be used at all leaves the queue in memory for this run.
func (d tuiDeps) offlineFiles(cfg *ui.Config, base, user string) {
	qpath := d.queuePath
	if qpath == "" {
		qpath, _ = writequeue.DefaultPath(base, user)
	}
	if qpath != "" {
		q, err := writequeue.Open(qpath)
		cfg.Queue = q
		if err != nil {
			cfg.Notice = "offline queue: " + err.Error()
		}
	}
	cpath := d.cachePath
	if cpath == "" {
		cpath, _ = cache.DefaultPath(base, user)
	}
	if cpath != "" {
		cfg.Cache = cache.New(cpath)
	}
}

// jwtUserID reads the `id` claim of a PocketBase token without verifying it.
// It is only used to find this user's cache file when the server cannot be
// reached; nothing it returns is trusted for anything else.
func jwtUserID(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	return claims.ID
}

// offlineStart is the start when the server cannot be reached: with a stored
// sign-in and a usable cache from an earlier run the app opens on that data
// (marked OFFLINE) and keeps trying. ok is false when there is nothing to
// show, and the caller reports the connection error as before.
func (d tuiDeps) offlineStart(base string, client *pbapi.Client) (ui.Config, bool) {
	creds, err := d.store.Load(base)
	if err != nil {
		return ui.Config{}, false
	}
	user := jwtUserID(creds.Token)
	if user == "" {
		return ui.Config{}, false
	}
	var cfg ui.Config
	d.offlineFiles(&cfg, base, user)
	c, ok := cfg.Cache.(*cache.Store)
	if !ok {
		return ui.Config{}, false
	}
	snap, err := c.Load()
	if err != nil || snap.Me == "" || snap.Household.ID == "" {
		return ui.Config{}, false
	}
	client.Token = creds.Token // not refreshed: the server could not be asked
	cfg.Me = snap.Me
	cfg.Load = ui.APILoader(client, snap.Household.ID)
	cfg.Write = ui.APIWriter{C: client}
	return cfg, true
}

// seenFile is where lastSeen is kept; "" when there is nowhere to put it
// (then it lives in memory for the run).
func (d tuiDeps) seenFile() string {
	if d.seenPath != "" {
		return d.seenPath
	}
	path, err := seenstore.DefaultPath()
	if err != nil {
		return ""
	}
	return path
}

func defaultStart(cfg ui.Config) error {
	cfg.Theme = style.Detect() // before the program starts: queries the terminal
	_, err := tea.NewProgram(ui.New(cfg), tea.WithAltScreen()).Run()
	return err
}

// runTUI is the no-subcommand path.
func runTUI(args []string, stderr io.Writer) int {
	store, err := authstore.New()
	if err != nil {
		fmt.Fprintln(stderr, "vandag-tui:", err)
		return 1
	}
	return runTUIWith(args, stderr, tuiDeps{store: store, newClient: pbapi.New, start: defaultStart})
}

// runTUIWith loads the stored token, refreshes it, works out which member
// this login is, and starts the program.
func runTUIWith(args []string, stderr io.Writer, d tuiDeps) int {
	fs := flag.NewFlagSet("vandag-tui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", os.Getenv("VANDAG_SERVER"), "PocketBase server URL (or $VANDAG_SERVER)")
	demoMode := fs.Bool("demo", false, "run on built-in sample data (no server, no sign-in)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ui.SweepStaleNotes(os.TempDir(), time.Now(), 24*time.Hour) // a crashed $EDITOR session's notes
	if *demoMode {
		store := demo.NewStore(time.Now)
		dctx, dstop := context.WithCancel(context.Background())
		defer dstop() // ends the demo's event goroutine when the program does
		// No network stream in the demo: a simulated one has Kimberly add a task.
		cfg := ui.Config{Me: demo.Me, Load: store.Load, Write: store,
			Realtime: func() <-chan pbapi.Event { return store.Events(dctx, demo.EventDelay) }}
		if err := d.start(cfg); err != nil {
			fmt.Fprintln(stderr, "vandag-tui:", err)
			return 1
		}
		return 0
	}
	if strings.TrimSpace(*server) == "" {
		fmt.Fprintln(stderr, "vandag-tui: --server (or VANDAG_SERVER) is required")
		return 2
	}
	base, err := normalizeServer(*server)
	if err != nil {
		fmt.Fprintln(stderr, "vandag-tui:", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	newClient := d.newClient(base)
	client, me, err := connect(ctx, base, d.store, newClient)
	var cfg ui.Config
	var user string
	if err != nil {
		off, ok := ui.Config{}, false
		if pbapi.IsNetworkFailure(err) {
			off, ok = d.offlineStart(base, newClient)
		}
		if !ok {
			fmt.Fprintln(stderr, "vandag-tui:", err)
			return 1
		}
		cfg = off
		if creds, lerr := d.store.Load(base); lerr == nil {
			user = jwtUserID(creds.Token)
		}
	} else {
		cfg = ui.Config{Me: me.ID, Load: ui.APILoader(client, me.Household), Write: ui.APIWriter{C: client}}
		d.offlineFiles(&cfg, base, me.User)
		user = me.User
	}
	// Live updates: the stream starts after the first load (see ui.Config) and
	// stops with the program (ctx is cancelled when this function returns).
	rf := &refresher{base: base, client: newClient, store: d.store, now: time.Now}
	cfg.Realtime = func() <-chan pbapi.Event { return newClient.NewDataRealtime().WithRefresh(rf.force).Run(ctx) }
	cfg.Refresh = rf.maybe // the UI's tick keeps a long session's token fresh
	if path := d.seenFile(); path != "" && user != "" {
		cfg.Seen = seenstore.New(path, base, user) // per server and user, apart from the sign-in file
	}
	if err := d.start(cfg); err != nil {
		fmt.Fprintln(stderr, "vandag-tui:", err)
		return 1
	}
	return 0
}

// connect restores the saved sign-in for base, refreshes the token and
// resolves the member linked to the login. Any failure to authenticate tells
// the user to run `login`.
func connect(ctx context.Context, base string, store authstore.Store, client *pbapi.Client) (*pbapi.Client, domain.Member, error) {
	loginHint := fmt.Errorf("not signed in; run: vandag-tui login --server %s", base)
	creds, err := store.Load(base)
	if err != nil {
		if errors.Is(err, authstore.ErrNotFound) {
			return nil, domain.Member{}, loginHint
		}
		return nil, domain.Member{}, fmt.Errorf("%w (run: vandag-tui login --server %s)", err, base)
	}
	client.Token = creds.Token

	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := client.Refresh(rctx)
	if err != nil {
		if errors.Is(err, pbapi.ErrUnauthorized) {
			// §5.1: a rejected token is dead; drop it so the next start asks for login.
			_ = store.Delete(base)
			return nil, domain.Member{}, fmt.Errorf("sign-in expired; run: vandag-tui login --server %s", base)
		}
		return nil, domain.Member{}, fmt.Errorf("could not reach %s: %w (to sign in again run: vandag-tui login --server %s)", base, err, base)
	}
	client.Token = res.Token
	_ = store.Save(authstore.Creds{Server: base, Token: res.Token}) // best effort: keeps the session alive

	var user domain.AuthUser
	if err := json.Unmarshal(res.Record, &user); err != nil || user.ID == "" {
		return nil, domain.Member{}, errors.New("the server's sign-in response had no user id")
	}
	members, err := client.ListMembers(rctx)
	if err != nil {
		return nil, domain.Member{}, fmt.Errorf("could not load household members: %w", err)
	}
	me, ok := resolveMe(members, user.ID)
	if !ok {
		return nil, domain.Member{}, fmt.Errorf("this login (%s) is not linked to a household member; ask an admin to link it", user.Email)
	}
	return client, me, nil
}

// resolveMe finds the member whose linked user is the signed-in user.
func resolveMe(members []domain.Member, userID domain.UserID) (domain.Member, bool) {
	if userID == "" {
		return domain.Member{}, false // members without a login have User == ""
	}
	for _, m := range members {
		if m.User == userID {
			return m, true
		}
	}
	return domain.Member{}, false
}

// refreshWithin is how close to its expiry a token is renewed.
const refreshWithin = time.Hour

// jwtExp reads the `exp` claim of a PocketBase token without verifying it
// (like jwtUserID: it only decides when to ask the server for a new one).
func jwtExp(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(claims.Exp), 0), true
}

// refresher renews the sign-in token of a running session: the client uses the
// new one from its next request on (SetToken) and it is saved to the auth
// store so the next start has it. One refresh at a time.
type refresher struct {
	mu     sync.Mutex
	base   string
	client *pbapi.Client
	store  authstore.Store
	now    func() time.Time
}

// force refreshes now. A rejected token is pbapi.ErrUnauthorized: the sign-in
// really expired.
func (r *refresher) force(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, err := r.client.Refresh(ctx)
	if err != nil {
		return err
	}
	r.client.SetToken(res.Token)
	_ = r.store.Save(authstore.Creds{Server: r.base, Token: res.Token}) // best effort, as at start
	return nil
}

// maybe refreshes when the token expires within refreshWithin (or already has).
// A token whose expiry cannot be read is left alone.
func (r *refresher) maybe(ctx context.Context) error {
	exp, ok := jwtExp(r.client.CurrentToken())
	if !ok || exp.Sub(r.now()) > refreshWithin {
		return nil
	}
	return r.force(ctx)
}
