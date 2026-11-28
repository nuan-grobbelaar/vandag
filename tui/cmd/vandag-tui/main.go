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
	"runtime/debug"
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
	"vandag/tui/internal/serverstate"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/ui/demo"
	"vandag/tui/internal/ui/style"
	"vandag/tui/internal/writequeue"
)

// version is set at build time with -ldflags "-X main.version=v0.1.0" (the
// Homebrew formula does this). A plain go build or go install falls back to
// the module version from the build info, or "dev".
var version = ""

func versionString() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func usage(w io.Writer) {
	fmt.Fprint(w, `usage: vandag-tui [--server URL]
       vandag-tui --demo
       vandag-tui <command> [flags]

With no command, opens the day planner. The server comes from --server, the
VANDAG_SERVER environment variable, or the last one signed in to. Without a
stored sign-in it opens on a sign-in screen (approve a code in your browser).
--demo opens it on built-in sample data, with no server or sign-in.

commands:
  login --server URL   sign in with a code approved in your browser
  mcp [--server URL] [--read-only]
                       serve MCP over stdio, so Claude Code can read and
                       change your tasks (claude mcp add vandag -- vandag-tui mcp)
  skills list|print|install
                       the Claude Code skills that go with it
  version              print the version (also --version)
  help                 show this message
`)
}

// run dispatches the subcommand and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "version" || args[0] == "--version") {
		fmt.Fprintln(stdout, "vandag-tui", versionString())
		return 0
	}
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
	case "mcp":
		return runMCP(args[1:], os.Stdin, stdout, stderr)
	case "skills":
		return runSkills(args[1:], stdout, stderr)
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

	// The client has already refused control characters; sanitising again is
	// defence in depth for what goes to the terminal.
	fmt.Fprintf(out, "To sign in, open:\n  %s\nand enter this code:\n  %s\n\n",
		domain.SanitizeText(start.VerificationURI), domain.SanitizeText(start.UserCode))
	if opened, err := d.open(start.VerificationURIComplete); err == nil && opened {
		fmt.Fprintln(out, "Opened the approval page in your browser.")
	} else {
		fmt.Fprintf(out, "Open this link on any device to skip typing the code:\n  %s\n", domain.SanitizeText(start.VerificationURIComplete))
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
// trailing slash. Its errors name the --server flag.
func normalizeServer(server string) (string, error) { return normalizeFrom("--server", server) }

// normalizeFrom is normalizeServer naming where the value came from
// ("--server", "VANDAG_SERVER").
func normalizeFrom(source, server string) (string, error) {
	base, err := parseServer(server)
	if err != nil {
		return "", fmt.Errorf("%s %w", source, err)
	}
	return base, nil
}

// parseServer is the check itself; its errors read after a noun ("--server
// must ...", "server address must ...").
func parseServer(server string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(server))
	if err != nil {
		return "", fmt.Errorf("is not a valid URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("must be an http:// or https:// URL")
	}
	if u.User != nil { // credentials in the URL would end up in the field and the state file
		return "", errors.New("must not contain a username or password")
	}
	// Plain http would send the auth token in cleartext; only allow it for
	// a server on this machine (local dev).
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return "", errors.New("must use https:// (plain http:// is only allowed for localhost)")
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
	// statePath is the file that remembers the last server; "" means
	// os.UserConfigDir()/vandag/state.json.
	statePath string
	// open opens a URL in a browser for the Connect screen; nil opens
	// nothing (so a test can never start a real browser). runTUI sets
	// browser.Open.
	open func(url string) (bool, error)
	// now is the clock; nil = time.Now.
	now func() time.Time
}

func (d tuiDeps) clock() func() time.Time {
	if d.now != nil {
		return d.now
	}
	return time.Now
}

// stateFile is where the last server is kept ("" when there is nowhere).
func (d tuiDeps) stateFile() string {
	if d.statePath != "" {
		return d.statePath
	}
	p, err := serverstate.DefaultPath()
	if err != nil {
		return ""
	}
	return p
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
// show; the caller then opens the Connect screen with an offline notice.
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
	client.SetToken(creds.Token) // not refreshed: the server could not be asked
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
	return runTUIWith(args, stderr, tuiDeps{store: store, newClient: pbapi.New, start: defaultStart, open: browser.Open})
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Which server: --server, else $VANDAG_SERVER, else the last one used.
	// An explicit one that is not usable is an error; a remembered one that
	// is not just prefills the Connect screen.
	prefill, base, err := d.resolveServer(fs, *server)
	if err != nil {
		fmt.Fprintln(stderr, "vandag-tui:", err)
		return 2
	}

	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}}
	cfg, ok := d.startConfig(ctx, cn, prefill, base)
	if !ok {
		return 1
	}
	if d.now != nil {
		cfg.Now = d.now
	}
	if err := d.start(cfg); err != nil {
		fmt.Fprintln(stderr, "vandag-tui:", err)
		return 1
	}
	return 0
}

// resolveServer works out which server a command uses: the --server flag (set
// on fs) or $VANDAG_SERVER, else the last one signed in to. An explicit one
// that is not usable is an error; a remembered one that is not leaves base
// empty (prefill still has it, to show on the Connect screen).
func (d tuiDeps) resolveServer(fs *flag.FlagSet, server string) (prefill, base string, err error) {
	prefill = strings.TrimSpace(server)
	if prefill != "" {
		source := "VANDAG_SERVER"
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "server" {
				source = "--server"
			}
		})
		b, err := normalizeFrom(source, prefill)
		if err != nil {
			return "", "", err
		}
		return b, b, nil
	}
	if p := d.stateFile(); p != "" {
		prefill = serverstate.Store{Path: p}.Load()
		if b, err := parseServer(prefill); err == nil {
			base = b
		}
	}
	return prefill, base, nil
}

// startConfig decides how the program starts (§5.1): on Today when the stored
// sign-in works, on Today from the cache when the server cannot be reached,
// and on the Connect screen otherwise. It always returns a config.
func (d tuiDeps) startConfig(ctx context.Context, cn *connector, prefill, base string) (ui.Config, bool) {
	connectFirst := func(notice string) ui.Config {
		return ui.Config{ConnectFirst: true, Connect: cn.connector(prefill, notice)}
	}
	if base == "" {
		return connectFirst(""), true
	}
	client := cn.sessionClient(base)
	me, err := connect(ctx, base, d.store, client)
	var cfg ui.Config
	var user string
	switch {
	case err == nil:
		cfg = ui.Config{Me: me.ID, Load: ui.APILoader(client, me.Household), Write: ui.APIWriter{C: client}}
		d.offlineFiles(&cfg, base, me.User)
		user = me.User
	case errors.Is(err, errNoToken):
		return connectFirst(""), true
	case errors.Is(err, errSignedOut):
		return connectFirst("signed out — your sign-in expired; sign in again"), true
	case pbapi.IsNetworkFailure(err):
		off, ok := d.offlineStart(base, client)
		if !ok {
			cfg := connectFirst("offline — cannot reach " + base + "; check the connection, then continue to try again")
			// A stored sign-in exists: enter retries it, a device code only follows if it is gone.
			cfg.Connect.Restore, cfg.Connect.RestoreBase = cn.restore, base
			return cfg, true
		}
		cfg = off
		if creds, lerr := d.store.Load(base); lerr == nil {
			user = jwtUserID(creds.Token)
		}
	default:
		return connectFirst(domain.SanitizeText(err.Error())), true
	}
	// Live updates: the stream starts after the first load (see ui.Config) and
	// stops with the program (ctx is cancelled when it returns) or when
	// another account takes over (Stop).
	lv := d.live(ctx, base, client)
	cfg.Realtime, cfg.Refresh, cfg.TokenOK, cfg.Renew, cfg.Stop = lv.realtime, lv.refresh, lv.valid, lv.renew, lv.stop
	cfg.Account = ui.Identity{Server: base, User: user}
	if path := d.seenFile(); path != "" && user != "" {
		cfg.Seen = seenstore.New(path, base, user) // per server and user, apart from the sign-in file
	}
	cfg.Connect = cn.connector(prefill, "")
	return cfg, true
}

// Sentinels of connect: how a start without a working sign-in ends.
var (
	errNoToken   = errors.New("not signed in")
	errSignedOut = errors.New("sign-in expired")
)

// connect restores the saved sign-in for base, refreshes the token and
// resolves the member linked to the login. errNoToken: nothing stored.
// errSignedOut: the server rejected the token (it is deleted, §5.1). A network
// failure is returned as is (pbapi.IsNetworkFailure). Anything else is a
// message for the Connect screen.
func connect(ctx context.Context, base string, store authstore.Store, client *pbapi.Client) (domain.Member, error) {
	creds, err := store.Load(base)
	if err != nil {
		if errors.Is(err, authstore.ErrNotFound) {
			return domain.Member{}, errNoToken
		}
		return domain.Member{}, fmt.Errorf("could not read the saved sign-in: %w", err)
	}
	client.SetToken(creds.Token)

	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := client.Refresh(rctx)
	if err != nil {
		if errors.Is(err, pbapi.ErrUnauthorized) {
			// §5.1: a rejected token is dead; drop it so it is not tried again.
			_ = store.Delete(base)
			return domain.Member{}, errSignedOut
		}
		return domain.Member{}, fmt.Errorf("could not reach %s: %w", base, err)
	}
	client.SetToken(res.Token)
	_ = store.Save(authstore.Creds{Server: base, Token: res.Token}) // best effort: keeps the session alive
	return identify(rctx, client, res.Record)
}

// identify resolves the household member behind the signed-in user of record.
func identify(ctx context.Context, client *pbapi.Client, record json.RawMessage) (domain.Member, error) {
	var user domain.AuthUser
	_ = json.Unmarshal(record, &user)
	if user.ID == "" {
		user.ID = jwtUserID(client.CurrentToken())
	}
	if user.ID == "" {
		return domain.Member{}, &ui.UserError{Msg: "the server's sign-in response had no user id"}
	}
	members, err := client.ListMembers(ctx)
	if err != nil {
		return domain.Member{}, &ui.UserError{Msg: "could not load household members", Err: err}
	}
	me, ok := resolveMe(members, user.ID)
	if !ok {
		return domain.Member{}, &ui.NoMemberError{Email: user.Email}
	}
	return me, nil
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
	tok := r.client.CurrentToken()
	res, err := r.client.Refresh(ctx)
	if err != nil {
		return err
	}
	// Another account may have signed in on this client while the request was
	// out: the refreshed token then belongs to the old one and must neither
	// replace the client's token nor reach the store.
	if !r.client.SwapToken(tok, res.Token) {
		return nil
	}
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

// valid reports whether the token is good for another minute, judged by its
// unverified `exp` (a token whose expiry cannot be read counts as good: the
// server decides). An expired token is treated by PocketBase as anonymous, so
// the offline queue must not be replayed with one.
func (r *refresher) valid() bool {
	exp, ok := jwtExp(r.client.CurrentToken())
	return !ok || exp.Sub(r.now()) > time.Minute
}
