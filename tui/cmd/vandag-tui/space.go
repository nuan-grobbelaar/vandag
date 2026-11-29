package main

// Several spaces per account (docs/tui-design.md §11.9): which space a
// context works on, the files that belong to it, and the `space`
// subcommand (`household` is its deprecated alias, see main.go).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"

	"vandag/tui/internal/cache"
	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/localstore"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/ui"
	"vandag/tui/internal/writequeue"
)

// scopeKey is what the cache, the write queue and the seen store hash where
// they used to hash the server (§11.9.5): the server alone for a context with
// no space, so the files written before several spaces existed are
// still the ones it reads; server and space otherwise. The separator
// cannot be part of a normalised server URL.
func scopeKey(server, space string) string {
	if space == "" {
		return server
	}
	return server + "\x01" + space
}

func exists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// adoptLegacy hands the files kept before several spaces existed to the
// space they were kept for, once (§11.9.5). That space is the one the
// old cache is of (the cache holds its id), which is not always the one this
// context picked: the cache and the seen stamp are copied to its keyed scope
// and the queue file moved there, so changes queued under the old key are
// replayed against the space they were made in, never another. It returns a
// notice when queued changes could not be given to this context's space:
// they belong to another space (and wait in its files), or the old cache is
// gone so nobody can say which space they belong to (they stay where they
// are). Best effort: it never fails the start, and never deletes a queue. Not
// used with explicit file paths (tests, overrides).
func (d tuiDeps) adoptLegacy(base, user, space string) (notice string) {
	if space == "" || user == "" || d.cachePath != "" || d.queuePath != "" {
		return ""
	}
	lq, lc := d.queueFile(base, user), d.cacheFile(base, user)
	n := writequeue.Peek(lq)
	owner := ""
	var snap cache.Snapshot
	if lc != "" {
		if sn, err := cache.New(lc).Load(); err == nil {
			snap, owner = sn, sn.Household.ID
		}
	}
	if owner != "" {
		scope := scopeKey(base, owner)
		if kc := d.cacheFile(scope, user); kc != "" && !exists(kc) {
			if err := cache.New(kc).Save(snap); err == nil {
				if path := d.seenFile(); path != "" {
					old, keyed := seenstore.New(path, base, user), seenstore.New(path, scope, user)
					if ms, _ := old.LastSeen(); ms > 0 {
						if cur, _ := keyed.LastSeen(); cur == 0 {
							_ = keyed.SetLastSeen(ms)
						}
					}
				}
			}
		}
		if kq := d.queueFile(scope, user); n > 0 && !exists(kq) {
			if os.MkdirAll(filepath.Dir(kq), 0o700) == nil && os.Rename(lq, kq) == nil {
				_ = os.Rename(lq+".lock", kq+".lock")
				if owner != space {
					return fmt.Sprintf("%s queued from before are waiting for space %s (%s): open its context to send them",
						changes(n), domain.SanitizeText(snap.Household.Name), owner)
				}
				return ""
			}
		}
	}
	if n > 0 && exists(lq) {
		if owner == "" {
			return fmt.Sprintf("%s queued from before could not be matched to a space: they are kept; open a context with no space (vandag-tui context add NAME --server URL) to send them, or logout --force to drop them", changes(n))
		}
		return fmt.Sprintf("%s queued from before are kept under the old key (space %s already has its own queue): open a context with no space to send them", changes(n), owner)
	}
	return ""
}

func changes(n int) string {
	if n == 1 {
		return "1 change"
	}
	return fmt.Sprintf("%d changes", n)
}

// resolveMe finds the member whose linked user is the signed-in user, in
// space ("" = the only membership there is; several is not resolved).
func resolveMe(members []domain.Member, userID domain.UserID, space string) (domain.Member, bool) {
	if userID == "" {
		return domain.Member{}, false // members without a login have User == ""
	}
	var found []domain.Member
	for _, m := range members {
		if m.User == userID && (space == "" || m.Household == space) {
			found = append(found, m)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return domain.Member{}, false
}

// spaceOptions are the spaces the user has a member in, with names.
func spaceOptions(ctx context.Context, client *pbapi.Client, userID domain.UserID) ([]ui.SpaceOption, error) {
	members, err := client.ListMembers(ctx) // every space the account is in
	if err != nil {
		return nil, &ui.UserError{Msg: "could not load space members", Err: err}
	}
	var mine []domain.Member
	for _, m := range members {
		if m.User == userID && userID != "" && m.Household != "" {
			mine = append(mine, m)
		}
	}
	if len(mine) == 0 {
		return nil, nil
	}
	names := map[string]string{}
	hs, err := client.ListHouseholds(ctx)
	if err != nil {
		return nil, &ui.UserError{Msg: "could not load spaces", Err: err}
	}
	for _, h := range hs {
		names[h.ID] = h.Name
	}
	opts := make([]ui.SpaceOption, 0, len(mine))
	for _, m := range mine {
		name := domain.SanitizeText(names[m.Household])
		if name == "" {
			name = m.Household
		}
		opts = append(opts, ui.SpaceOption{ID: m.Household, Name: name, Member: m})
	}
	sort.SliceStable(opts, func(i, j int) bool { return opts[i].Name < opts[j].Name })
	return opts, nil
}

// identify resolves the space member behind the signed-in user of record
// (§11.9.6), and that user's email. With space it is the member in that
// space; without, the account's only one, or a *ui.ChoiceError when there
// are several.
func identify(ctx context.Context, client *pbapi.Client, record json.RawMessage, space string) (domain.Member, string, error) {
	var user domain.AuthUser
	_ = json.Unmarshal(record, &user)
	if user.ID == "" {
		user.ID = jwtUserID(client.CurrentToken())
	}
	if user.ID == "" {
		return domain.Member{}, "", &ui.UserError{Msg: "the server's sign-in response had no user id"}
	}
	email := domain.SanitizeText(user.Email)
	members, err := client.ListMembers(ctx)
	if err != nil {
		return domain.Member{}, "", &ui.UserError{Msg: "could not load space members", Err: err}
	}
	if me, ok := resolveMe(members, user.ID, space); ok {
		return me, email, nil
	}
	if space != "" { // a context for a space this account is not in
		opts, _ := spaceOptions(ctx, client, user.ID)
		msg := fmt.Sprintf("this account is not a member of space %s", space)
		if len(opts) > 0 {
			msg += "; it is in " + describeOptions(opts)
		}
		return domain.Member{}, "", &ui.UserError{Msg: msg}
	}
	mine := 0
	for _, m := range members {
		if m.User == user.ID {
			mine++
		}
	}
	if mine == 0 {
		return domain.Member{}, "", &ui.NoMemberError{Email: user.Email}
	}
	opts, err := spaceOptions(ctx, client, user.ID)
	if err != nil {
		return domain.Member{}, "", err
	}
	return domain.Member{}, "", &ui.ChoiceError{Options: opts, Email: email}
}

func describeOptions(opts []ui.SpaceOption) string {
	parts := make([]string, len(opts))
	for i, o := range opts {
		parts[i] = fmt.Sprintf("%s (%s)", domain.SanitizeText(o.Name), domain.SanitizeText(o.ID))
	}
	return strings.Join(parts, ", ")
}

// chooseAdvice is the one-line error of a command that cannot ask: MCP, and
// the space commands.
func chooseAdvice(ce *ui.ChoiceError) string {
	return ce.Error() + "; choose one: vandag-tui context add NAME --server URL --space ID (or open vandag-tui and pick one)"
}

// ---- the `space` subcommand -------------------------------------------

func spaceUsage(w io.Writer) {
	fmt.Fprint(w, `usage: vandag-tui space list [--context NAME | --server URL]
       vandag-tui space create NAME --member-name N [--timezone TZ]
                                        [--context NAME | --server URL] [--add-context CTX]

list shows the spaces your account is a member of (* marks the context's).
create makes a space with you as its first member and prints the command
that adds a context for it; --add-context CTX adds that context itself.
`)
}

// contextNameFor suggests a context name for a space name.
func contextNameFor(f contexts.File, space string) string {
	s := contexts.Slug(space)
	if s == "" {
		s = "space"
	}
	return f.FreeName(s)
}

// spaceCmd is `vandag-tui space ...`.
func (d tuiDeps) spaceCmd(args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "space:", domain.SanitizeText(err.Error()))
		return exitCode(err)
	}
	if len(args) == 0 {
		spaceUsage(stderr)
		return fail(usagef("space needs a command: list or create"))
	}
	switch args[0] {
	case "list", "create":
		return d.spaceRun(args[0], args[1:], stdout, stderr, fail)
	case "help", "-h", "--help":
		spaceUsage(stdout)
		return 0
	}
	spaceUsage(stderr)
	return fail(usagef("unknown space command %q", domain.SanitizeText(args[0])))
}

func (d tuiDeps) spaceRun(verb string, args []string, stdout, stderr io.Writer, fail func(error) int) int {
	name, rest := "", args
	if verb == "create" {
		name, rest = splitName(args)
	}
	fs := flag.NewFlagSet("space "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", os.Getenv("VANDAG_SERVER"), "the server (an ad-hoc context; or $VANDAG_SERVER)")
	ctxName := fs.String("context", os.Getenv("VANDAG_CONTEXT"), "the context whose account to use (or $VANDAG_CONTEXT)")
	var memberName, zone, addCtx *string
	if verb == "create" {
		memberName = fs.String("member-name", "", "your name in the new space (required)")
		zone = fs.String("timezone", "", "IANA time zone (default this machine's)")
		addCtx = fs.String("add-context", "", "also add a context with this name for the new space")
	}
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	if verb == "create" && name == "" && fs.NArg() == 1 {
		name = fs.Arg(0)
	} else if fs.NArg() > 0 {
		return fail(usagef("unexpected argument %q", domain.SanitizeText(fs.Arg(0))))
	}
	var input pbapi.NewSpace
	if verb == "create" {
		var err error
		if input, err = spaceInput(name, *memberName, *zone); err != nil {
			spaceUsage(stderr)
			return fail(err)
		}
		if *addCtx != "" {
			if err := contexts.ValidName(*addCtx); err != nil {
				return fail(usagef("--add-context: %v", err))
			}
		}
	}
	t, err := d.resolveContext(requestFrom(fs, *server, *ctxName))
	if err != nil {
		return fail(err)
	}
	if t.Local != nil {
		return fail(fmt.Errorf("context %q is local: it has no spaces", t.Name))
	}
	if t.Base == "" {
		return fail(usagef("no context or server: use --context NAME or --server URL"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client := d.newClient(t.Base)
	record, err := refreshSignIn(ctx, t.Base, d.store, client)
	switch {
	case errors.Is(err, errNoToken), errors.Is(err, errSignedOut):
		login := "vandag-tui login --server " + t.Base
		if t.Name != "" {
			login = "vandag-tui login --context " + t.Name
		}
		return fail(fmt.Errorf("not signed in — run `%s`", login))
	case err != nil:
		return fail(err)
	}
	var user domain.AuthUser
	_ = json.Unmarshal(record, &user)
	if user.ID == "" {
		user.ID = jwtUserID(client.CurrentToken())
	}
	if verb == "list" {
		return d.spaceList(ctx, client, user.ID, t, stdout, fail)
	}
	return d.spaceCreate(ctx, client, input, t, *addCtx, stdout, stderr, fail)
}

// spaceInput checks the arguments of `space create`, as the server
// will (and the time zone as only Go can).
func spaceInput(name, member, zone string) (pbapi.NewSpace, error) {
	printable := func(s string) bool {
		n := utf8.RuneCountInString(s)
		return n >= 1 && n <= 64 && domain.SanitizeText(s) == s && !strings.ContainsAny(s, "\n\t")
	}
	name, member = strings.TrimSpace(name), strings.TrimSpace(member)
	switch {
	case name == "":
		return pbapi.NewSpace{}, usagef("create needs a space NAME")
	case !printable(name):
		return pbapi.NewSpace{}, usagef("the space name must be 1 to 64 printable characters")
	case member == "":
		return pbapi.NewSpace{}, usagef("create needs --member-name N (your name in the space)")
	case !printable(member):
		return pbapi.NewSpace{}, usagef("--member-name must be 1 to 64 printable characters")
	}
	if zone == "" {
		zone = localstore.LocalZone()
	}
	if !localstore.ValidZone(zone) {
		return pbapi.NewSpace{}, usagef("--timezone %q is not a time zone (use an IANA name such as Europe/London)", domain.SanitizeText(zone))
	}
	return pbapi.NewSpace{Name: name, Timezone: zone, MemberName: member}, nil
}

func (d tuiDeps) spaceList(ctx context.Context, client *pbapi.Client, userID string, t target, stdout io.Writer, fail func(error) int) int {
	opts, err := spaceOptions(ctx, client, userID)
	if err != nil {
		return fail(err)
	}
	if len(opts) == 0 {
		fmt.Fprintln(stdout, "No spaces: this account has no member profile yet. Make one with: vandag-tui space create NAME --member-name N")
		return 0
	}
	for _, o := range opts {
		mark := " "
		if o.ID == t.Space {
			mark = "*"
		}
		fmt.Fprintf(stdout, "%s %s  %s  (you are %s)\n", mark, o.ID, domain.SanitizeText(o.Name), domain.SanitizeText(o.Member.Name))
	}
	if t.Space == "" && len(opts) > 1 {
		fmt.Fprintln(stdout, "\nThis context has no space chosen: open vandag-tui and pick one, or add a context with --space ID.")
	}
	return 0
}

// spaceCreateError is the one-line error of a failed CreateSpace, for the
// command line and the New screen alike.
func spaceCreateError(err error) error {
	var ae *pbapi.APIError
	if errors.As(err, &ae) && ae.Message != "" && (ae.Status == 400 || ae.Status == 403) {
		return fmt.Errorf("the server refused it: %s", ae.Message)
	}
	return fmt.Errorf("could not create the space: %w", err)
}

func (d tuiDeps) spaceCreate(ctx context.Context, client *pbapi.Client, in pbapi.NewSpace, t target, addCtx string, stdout, stderr io.Writer, fail func(error) int) int {
	res, err := client.CreateSpace(ctx, in)
	if err != nil {
		return fail(spaceCreateError(err))
	}
	id := res.Space.ID
	if !pbapi.ValidHouseholdID(id) {
		return fail(errors.New("the server answered with an unusable space id"))
	}
	fmt.Fprintf(stdout, "Created space %q (%s) with you in it as %q.\n", domain.SanitizeText(res.Space.Name), id, domain.SanitizeText(res.Member.Name))
	store := d.contextStore()
	f, _ := store.Load()
	suggest := addCtx
	if suggest == "" {
		suggest = contextNameFor(f, in.Name)
	}
	cmdline := fmt.Sprintf("vandag-tui context add %s --server %s --space %s", suggest, t.Base, id)
	if addCtx == "" {
		fmt.Fprintf(stdout, "To work on it, add a context:\n  %s\n", cmdline)
		return 0
	}
	err = store.Update(func(f *contexts.File) error {
		if err := f.Add(addCtx, t.Base); err != nil {
			return err
		}
		return f.SetSpace(addCtx, id)
	})
	if err != nil {
		fmt.Fprintf(stderr, "space: the space was created but the context was not added: %s\nAdd it yourself:\n  %s\n", domain.SanitizeText(err.Error()), cmdline)
		return 1
	}
	fmt.Fprintf(stdout, "Added context %s. Switch to it with: vandag-tui context use %s\n", addCtx, addCtx)
	return 0
}

// renamedFlag is the deprecated-alias shim for a flag that was renamed: every
// `--old`, `-old`, `--old=V` in args becomes the new name, and one note on
// stderr says so. The old name is not in any usage text. It stops at a bare
// `--`.
func renamedFlag(args []string, old, now string, stderr io.Writer) []string {
	out := make([]string, len(args))
	noted := false
	for i, a := range args {
		out[i] = a
		if a == "--" {
			copy(out[i:], args[i:])
			break
		}
		trim := strings.TrimLeft(a, "-")
		if len(a)-len(trim) < 1 || len(a)-len(trim) > 2 {
			continue
		}
		name, val, hasVal := strings.Cut(trim, "=")
		if name != old {
			continue
		}
		out[i] = a[:len(a)-len(trim)] + now
		if hasVal {
			out[i] += "=" + val
		}
		if !noted {
			fmt.Fprintf(stderr, "vandag-tui: --%s was renamed to --%s; the old name still works for now\n", old, now)
			noted = true
		}
	}
	return out
}

// spaceEntry is `vandag-tui space ...` and its deprecated alias `household`:
// the alias runs the same code after a one-line note on stderr. mk builds the
// dependencies (the real sign-in store in main, a fake in tests).
func spaceEntry(name string, args []string, mk func() (tuiDeps, error), stdout, stderr io.Writer) int {
	if name == "household" {
		fmt.Fprintln(stderr, "vandag-tui: `household` was renamed to `space`; the old name still works for now")
	}
	d, err := mk()
	if err != nil {
		fmt.Fprintln(stderr, "space:", domain.SanitizeText(err.Error()))
		return 1
	}
	return d.spaceCmd(args, stdout, stderr)
}
