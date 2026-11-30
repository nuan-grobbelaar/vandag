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
	"sync/atomic"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/browser"
	"vandag/tui/internal/cache"
	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/keysfile"
	"vandag/tui/internal/localstore"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/serverstate"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/ui/demo"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/screens"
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
	fmt.Fprint(w, `usage: vandag-tui [--context NAME | --server URL]
       vandag-tui --demo
       vandag-tui <command> [flags]

With no command, opens the day planner on one context: a named place your tasks
live in (a space on a server, or a file on this machine). It comes from --server URL (a one-off
server, $VANDAG_SERVER) or --context NAME ($VANDAG_CONTEXT), else the current
context (vandag-tui context), else the last server signed in to. Without a
stored sign-in it opens on a sign-in screen (approve a code in your browser).
--demo opens it on built-in sample data, with no server or sign-in.
Inside, press , for the account screen: switch context or sign out.

commands:
  context [use NAME | add NAME --server URL [--space ID] | add NAME --local | rm NAME]
                       list and change contexts (rm never signs out); a local
                       context keeps tasks in a file, with no server at all
  space list | create NAME --member-name N
                       the spaces your account is in; make another one
  import --from LOCALCTX [--into SERVERCTX] [--dry-run]
                       copy a local context's tasks into a server space
                       (ids kept, so a rerun is harmless; the file is kept)
  login [--context NAME] [--server URL]
                       sign in with a code approved in your browser; with
                       both flags, create or update that context
  logout [--context NAME] [--force]
                       sign out on this machine and delete its cached data;
                       refuses while changes are queued unless --force
  mcp [--context NAME | --server URL] [--read-only]
                       serve MCP over stdio, so Claude Code can read and
                       change your tasks (claude mcp add vandag -- vandag-tui mcp)
  skills list|print|install
                       the Claude Code skills that go with it
  keys [init [--force] | path]
                       list every key with what it is bound to, and what in
                       keys.json was ignored; init writes a starter keys.json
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
		store, err := authstore.New()
		if err != nil {
			fmt.Fprintln(stderr, "login:", domain.SanitizeText(err.Error()))
			return 1
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return tuiDeps{store: store, open: browser.Open}.loginCmd(ctx, args[1:], stdout, stderr)
	case "logout":
		store, err := authstore.New()
		if err != nil {
			fmt.Fprintln(stderr, "logout:", domain.SanitizeText(err.Error()))
			return 1
		}
		return tuiDeps{store: store}.logoutCmd(args[1:], stdout, stderr)
	case "context":
		return tuiDeps{}.contextCmd(args[1:], stdout, stderr)
	case "space", "household": // `household` is v0.3.0's name: works, not in the usage
		return spaceEntry(args[0], args[1:], func() (tuiDeps, error) {
			store, err := authstore.New()
			return tuiDeps{store: store, newClient: pbapi.New}, err
		}, stdout, stderr)
	case "import":
		store, err := authstore.New()
		if err != nil {
			fmt.Fprintln(stderr, "import:", domain.SanitizeText(err.Error()))
			return 1
		}
		return tuiDeps{store: store, newClient: pbapi.New}.importCmd(args[1:], stdout, stderr)
	case "mcp":
		return runMCP(args[1:], os.Stdin, stdout, stderr)
	case "skills":
		return runSkills(args[1:], stdout, stderr)
	case "keys":
		return tuiDeps{}.keysCmd(args[1:], stdout, stderr)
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
	// contextsPath is the contexts file; "" means
	// os.UserConfigDir()/vandag/contexts.json.
	contextsPath string
	// localDir is where local contexts keep their tasks files (<name>.json);
	// "" means os.UserConfigDir()/vandag/local.
	localDir string
	// keysPath is the key bindings file; "" means
	// os.UserConfigDir()/vandag/keys.json.
	keysPath string
	// keysNotice is what loading the keys file has to say, shown once on the
	// first screen of the run.
	keysNotice string
	// keys is the checked key bindings (the zero value is the defaults).
	keys keymap.Config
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

// offlineFiles opens the write queue and the read cache of (scope, user), the
// scope being scopeKey(server, space) (§11.9.5). A queue file that was
// corrupt is set aside and said so in cfg.Notice; one that cannot be used at
// all leaves the queue in memory for this run.
func (d tuiDeps) offlineFiles(cfg *ui.Config, scope, user string) {
	if qpath := d.queueFile(scope, user); qpath != "" {
		q, err := writequeue.Open(qpath)
		cfg.Queue = q
		if err != nil {
			cfg.Notice = "offline queue: " + err.Error()
		}
	}
	if cpath := d.cacheFile(scope, user); cpath != "" {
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
func (d tuiDeps) offlineStart(base, space string, client *pbapi.Client) (ui.Config, domain.HouseholdID, bool) {
	creds, err := d.store.Load(base)
	if err != nil {
		return ui.Config{}, "", false
	}
	user := jwtUserID(creds.Token)
	if user == "" {
		return ui.Config{}, "", false
	}
	adopted := d.adoptLegacy(base, user, space)
	var cfg ui.Config
	d.offlineFiles(&cfg, scopeKey(base, space), user)
	if cfg.Notice == "" {
		cfg.Notice = adopted
	}
	c, ok := cfg.Cache.(*cache.Store)
	if !ok {
		return ui.Config{}, "", false
	}
	snap, err := c.Load()
	if err != nil || snap.Me == "" || snap.Household.ID == "" || (space != "" && snap.Household.ID != space) {
		return ui.Config{}, "", false
	}
	client.SetToken(creds.Token) // not refreshed: the server could not be asked
	cfg.Me = snap.Me
	scoped := pbapi.NewScoped(client, snap.Household.ID)
	cfg.Load = ui.APILoader(scoped, snap.Household.ID)
	cfg.Write = ui.APIWriter{C: scoped}
	cfg.Account.Space = space
	return cfg, snap.Household.ID, true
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
		fmt.Fprintln(stderr, "vandag-tui:", domain.SanitizeText(err.Error()))
		return 1
	}
	return runTUIWith(args, stderr, tuiDeps{store: store, newClient: pbapi.New, start: defaultStart, open: browser.Open})
}

// runTUIWith loads the stored token, refreshes it, works out which member
// this login is, and starts the program. When the person switches context or
// signs out on the Account screen the program ends and this starts over on the
// context they chose, through the same start-up (§11.4).
func runTUIWith(args []string, stderr io.Writer, d tuiDeps) int {
	fs := flag.NewFlagSet("vandag-tui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", os.Getenv("VANDAG_SERVER"), "PocketBase server URL (or $VANDAG_SERVER)")
	name := fs.String("context", os.Getenv("VANDAG_CONTEXT"), "context to open (or $VANDAG_CONTEXT)")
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
		keys := keysfile.Load(d.keysFile())
		cfg := ui.Config{Me: demo.Me, Load: store.Load, Write: store, Keys: keys.Config, Notice: keys.Notice(),
			Realtime: func() <-chan pbapi.Event { return store.Events(dctx, demo.EventDelay) }}
		if err := d.start(cfg); err != nil {
			fmt.Fprintln(stderr, "vandag-tui:", domain.SanitizeText(err.Error()))
			return 1
		}
		return 0
	}
	req := requestFrom(fs, *server, *name)
	keys := keysfile.Load(d.keysFile())
	d.keys, d.keysNotice = keys.Config, keys.Notice()
	for {
		code, again := d.session(req, stderr)
		d.keysNotice = "" // said once, on the first screen of the run
		if again == nil {
			return code
		}
		req = *again
	}
}

// switchRequest is what the Account screen asked for when the program ended.
type switchRequest struct {
	set    bool
	signIn bool   // the next run asks for a sign-in code at once if it lands on Connect (§11.12.6)
	name   string // the context to open; "" = the same one again
	notice string // what a sign-out could not clean up, for the screen that follows
}

// session is one run of the program on the context req names. again is set
// when the person switched context or signed out: the request for the next run.
func (d tuiDeps) session(req ctxRequest, stderr io.Writer) (code int, again *ctxRequest) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop() // also ends this run's stream and refresher before the next one starts

	// Which context: §11.2. An explicit server or context that is not usable
	// is an error; a remembered server that is not just prefills the Connect
	// screen.
	t, err := d.resolveContext(req)
	if err != nil {
		fmt.Fprintln(stderr, "vandag-tui:", domain.SanitizeText(err.Error()))
		return exitCode(err), nil
	}
	var cfg ui.Config
	var cn *connector
	if t.Local != nil {
		if cfg, err = d.localConfig(t); err != nil {
			fmt.Fprintln(stderr, "vandag-tui:", domain.SanitizeText(err.Error()))
			return 1, nil
		}
	} else {
		cn = &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, ctxName: t.Name, space: t.Space, server: t.Base}
		var ok bool
		if cfg, ok = d.startConfig(ctx, cn, t.Prefill, t.Base); !ok {
			return 1, nil
		}
	}
	cfg = withNotice(cfg, req.Notice)
	cfg.Keys = d.keys
	cfg = withKeysNotice(cfg, d.keysNotice)
	if req.AutoSignIn && cfg.ConnectFirst && cfg.Connect != nil {
		cfg.Connect.AutoStart = true // a server context was picked on Connect: ask for the code at once
	}
	if cn != nil && cfg.Connect != nil {
		cfg.Connect.Target = cn.target
		cfg.Connect.Begin = cn.begin
	}
	if d.now != nil {
		cfg.Now = d.now
	}
	sw := &switchRequest{}
	cfg.Contexts = d.contextConfig(t, sw, cn)
	if t.Local != nil {
		cfg.Contexts.LocalFile = t.Local.Path
	}
	if err := d.start(cfg); err != nil {
		fmt.Fprintln(stderr, "vandag-tui:", domain.SanitizeText(err.Error()))
		return 1, nil
	}
	if !sw.set {
		return 0, nil
	}
	next := ctxRequest{Context: sw.name, ContextSrc: "--context"}
	ran := t.Name // the context the run ended on: a sign-in on Connect may have made another
	if cn != nil {
		// The connector's name is only a candidate: it counts when the file has
		// it (a sign-in that never wrote its context must not be reopened).
		if n := cn.name(); n != "" && n != ran {
			if f, err := d.contextStore().Load(); err == nil {
				if _, ok := f.Get(n); ok {
					ran = n
				}
			}
		}
	}
	switch {
	case sw.name != "":
	case ran != "":
		next.Context = ran
	default:
		next = ctxRequest{Server: t.Base, ServerSrc: "--server"}
	}
	next.Notice = sw.notice
	next.AutoSignIn = sw.signIn
	return 0, &next
}

func contextRows(f contexts.File) []screens.ContextRow {
	var rows []screens.ContextRow
	for _, n := range f.Names() {
		c := f.Contexts[n]
		rows = append(rows, screens.ContextRow{Name: n, Kind: c.Kind, Server: c.Server, Space: c.Space})
	}
	return rows
}

// withNotice adds notice to the screen cfg opens on: the Connect screen's
// notice, or else the one-line message at the foot of Today.
func withNotice(cfg ui.Config, notice string) ui.Config {
	if notice == "" {
		return cfg
	}
	notice = domain.SanitizeText(notice)
	switch {
	case cfg.ConnectFirst && cfg.Connect != nil && cfg.Connect.Notice != "":
		cfg.Connect.Notice += "; " + notice
	case cfg.ConnectFirst && cfg.Connect != nil:
		cfg.Connect.Notice = notice
	case cfg.Notice == "":
		cfg.Notice = notice
	}
	return cfg
}

// withKeysNotice adds what the keys file had to say to the first screen: the
// Connect screen's notice or the line at the foot of Today, after any notice
// that is already there.
func withKeysNotice(cfg ui.Config, notice string) ui.Config {
	if notice == "" {
		return cfg
	}
	join := func(s string) string {
		if s == "" {
			return notice
		}
		return s + "; " + notice
	}
	if cfg.ConnectFirst && cfg.Connect != nil {
		cfg.Connect.Notice = join(cfg.Connect.Notice)
	} else {
		cfg.Notice = join(cfg.Notice)
	}
	return cfg
}

// contextConfig is the Account screen's view of the contexts and its side
// effects (switching writes `current`; signing out is `logout --force`).
func (d tuiDeps) contextConfig(t target, sw *switchRequest, cn *connector) *ui.ContextConfig {
	store := d.contextStore()
	cc := &ui.ContextConfig{Name: t.Name, All: contextRows(t.File)}
	cc.Shared = func(server string) []string {
		f, err := store.Load()
		if err != nil {
			return nil
		}
		return f.OnServer(server, t.Name)
	}
	cc.Use = func(name string) error {
		return store.Update(func(f *contexts.File) error { return f.Use(name) })
	}
	cc.SignOut = func(server string) error {
		res, err := d.signOutLocal(server, true)
		if err != nil && res.SignedOut { // signed out; some cached data stayed behind
			sw.notice = err.Error() // shown on the Connect screen that follows, not on a stderr nobody sees
			return nil
		}
		return err
	}
	cc.Rows = func() []screens.ContextRow { // the file as it is now: a sign-in on another server updates the context
		f, err := store.Load()
		if err != nil {
			return cc.All
		}
		return contextRows(f)
	}
	cc.Switch = func(name string) { sw.set, sw.name = true, name }
	cc.SwitchSignIn = func(name string) { sw.set, sw.name, sw.signIn = true, name, true }
	cc.New = d.newContextConfig(store, cn)
	return cc
}

// newContextConfig is the New screen's side effects (§11.12.7). The two
// writers are single contexts-file updates (so: the file lock, the derived
// `default` kept, and a name taken since the form was checked is refused) that
// also make the new context current. cn is nil for a local run: it has no
// signed-in client, so the server kinds are not offered.
func (d tuiDeps) newContextConfig(store contexts.Store, cn *connector) *ui.NewContextConfig {
	nc := &ui.NewContextConfig{Zone: localstore.LocalZone()}
	nc.AddLocal = func(name, member, zone string) error {
		return store.Update(func(f *contexts.File) error {
			if err := f.AddLocal(name, member, zone); err != nil {
				return err
			}
			return f.Use(name)
		})
	}
	nc.AddServer = func(name, server, space string) error {
		return store.Update(func(f *contexts.File) error {
			if err := f.Add(name, server); err != nil {
				return err
			}
			if err := f.SetSpace(name, space); err != nil {
				return err
			}
			return f.Use(name)
		})
	}
	if cn == nil {
		nc.AddServer = nil
		return nc
	}
	nc.ListSpaces = func(ctx context.Context, server string) ([]ui.SpaceOption, error) {
		client := cn.sessionClient(server)
		user := jwtUserID(client.CurrentToken())
		if user == "" {
			return nil, errors.New("not signed in")
		}
		return spaceOptions(ctx, client, user)
	}
	nc.CreateSpace = func(ctx context.Context, server string, in pbapi.NewSpace) (ui.SpaceOption, error) {
		res, err := cn.sessionClient(server).CreateSpace(ctx, in)
		if err != nil {
			return ui.SpaceOption{}, spaceCreateError(err)
		}
		return ui.SpaceOption{ID: res.Space.ID, Name: domain.SanitizeText(res.Space.Name), Member: res.Member}, nil
	}
	return nc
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
	me, email, err := connect(ctx, base, d.store, client, cn.space)
	var cfg ui.Config
	var user string
	var hh domain.HouseholdID
	var choice *ui.ChoiceError
	switch {
	case err == nil:
		hh = me.Household
		scoped := pbapi.NewScoped(client, me.Household)
		cfg = ui.Config{Me: me.ID, Email: email, Load: ui.APILoader(scoped, me.Household), Write: ui.APIWriter{C: scoped}}
		adopted := d.adoptLegacy(base, me.User, cn.space)
		d.offlineFiles(&cfg, scopeKey(base, cn.space), me.User)
		if cfg.Notice == "" {
			cfg.Notice = adopted
		}
		user = me.User
	case errors.As(err, &choice):
		// Signed in, in several spaces and none chosen: the Connect screen
		// opens on the space picker (§11.9.6).
		cfg := connectFirst("")
		cn.attachPick(choice, base)
		cfg.Connect.Choice = choice
		return cfg, true
	case errors.Is(err, errNoToken):
		return connectFirst(""), true
	case errors.Is(err, errSignedOut):
		return connectFirst("signed out — your sign-in expired; sign in again"), true
	case pbapi.IsNetworkFailure(err):
		off, ohh, ok := d.offlineStart(base, cn.space, client)
		if !ok {
			cfg := connectFirst("offline — cannot reach " + base + "; check the connection, then continue to try again")
			// A stored sign-in exists: enter retries it, a device code only follows if it is gone.
			cfg.Connect.Restore, cfg.Connect.RestoreBase = cn.restore, base
			return cfg, true
		}
		cfg, hh = off, ohh
		if creds, lerr := d.store.Load(base); lerr == nil {
			user = jwtUserID(creds.Token)
		}
	default:
		return connectFirst(domain.SanitizeText(err.Error())), true
	}
	// Live updates: the stream starts after the first load (see ui.Config) and
	// stops with the program (ctx is cancelled when it returns) or when
	// another account takes over (Stop).
	lv := d.live(ctx, base, client, hh)
	cfg.Realtime, cfg.Refresh, cfg.TokenOK, cfg.Renew, cfg.Stop = lv.realtime, lv.refresh, lv.valid, lv.renew, lv.stop
	cfg.Account = ui.Identity{Server: base, User: user, Space: cn.space}
	if path := d.seenFile(); path != "" && user != "" {
		cfg.Seen = seenstore.New(path, scopeKey(base, cn.space), user) // per server, space and user, apart from the sign-in file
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
// resolves the member linked to the login in space (or the only one it has
// when space is empty; several is a *ui.ChoiceError), and the email it is for (shown on
// the Account screen; "" when the server did not say). errNoToken: nothing stored.
// errSignedOut: the server rejected the token (it is deleted, §5.1). A network
// failure is returned as is (pbapi.IsNetworkFailure). Anything else is a
// message for the Connect screen.
func connect(ctx context.Context, base string, store authstore.Store, client *pbapi.Client, space string) (domain.Member, string, error) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	record, err := refreshSignIn(rctx, base, store, client)
	if err != nil {
		return domain.Member{}, "", err
	}
	return identify(rctx, client, record, space)
}

// refreshSignIn restores the saved sign-in for base onto client, refreshes the
// token and saves the new one. It returns the user's auth record. Its errors
// are connect's (errNoToken, errSignedOut, a network failure as is).
func refreshSignIn(ctx context.Context, base string, store authstore.Store, client *pbapi.Client) (json.RawMessage, error) {
	creds, err := store.Load(base)
	if err != nil {
		if errors.Is(err, authstore.ErrNotFound) {
			return nil, errNoToken
		}
		return nil, fmt.Errorf("could not read the saved sign-in: %w", err)
	}
	client.SetToken(creds.Token)

	res, err := client.Refresh(ctx)
	if err != nil {
		if errors.Is(err, pbapi.ErrUnauthorized) {
			// §5.1: a rejected token is dead; drop it so it is not tried again.
			_ = store.Delete(base)
			return nil, errSignedOut
		}
		return nil, fmt.Errorf("could not reach %s: %w", base, err)
	}
	client.SetToken(res.Token)
	_ = store.Save(authstore.Creds{Server: base, Token: res.Token}) // best effort: keeps the session alive
	return res.Record, nil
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
	// stopped is set by halt when the session ends: force then never saves.
	// force holds mu from the request to the Save, so halt, which takes mu,
	// returns only when no refresh is half-way to saving a token.
	stopped atomic.Bool
}

// halt ends the refresher: a refresh in flight finishes (and does not save its
// token if it had not saved it yet), and none saves after halt returns. A
// sign-out calls it before it deletes the token, so the token cannot come back.
func (r *refresher) halt() {
	r.stopped.Store(true)
	r.mu.Lock()
	r.mu.Unlock() //nolint:staticcheck // waiting for an in-flight force is the point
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
	if !r.client.SwapToken(tok, res.Token) || r.stopped.Load() {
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
