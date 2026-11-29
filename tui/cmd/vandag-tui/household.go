package main

// Several households per account (docs/tui-design.md §11.9): which household a
// context works on, the files that belong to it, and the `household`
// subcommand.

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
	"regexp"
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
// no household, so the files written before several households existed are
// still the ones it reads; server and household otherwise. The separator
// cannot be part of a normalised server URL.
func scopeKey(server, household string) string {
	if household == "" {
		return server
	}
	return server + "\x01" + household
}

func exists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// adoptLegacy hands the files kept before several households existed to the
// household they were kept for, once (§11.9.5). That household is the one the
// old cache is of (the cache holds its id), which is not always the one this
// context picked: the cache and the seen stamp are copied to its keyed scope
// and the queue file moved there, so changes queued under the old key are
// replayed against the household they were made in, never another. It returns a
// notice when queued changes could not be given to this context's household:
// they belong to another household (and wait in its files), or the old cache is
// gone so nobody can say which household they belong to (they stay where they
// are). Best effort: it never fails the start, and never deletes a queue. Not
// used with explicit file paths (tests, overrides).
func (d tuiDeps) adoptLegacy(base, user, household string) (notice string) {
	if household == "" || user == "" || d.cachePath != "" || d.queuePath != "" {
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
				if owner != household {
					return fmt.Sprintf("%s queued from before are waiting for household %s (%s): open its context to send them",
						changes(n), domain.SanitizeText(snap.Household.Name), owner)
				}
				return ""
			}
		}
	}
	if n > 0 && exists(lq) {
		if owner == "" {
			return fmt.Sprintf("%s queued from before could not be matched to a household: they are kept; open a context with no household (vandag-tui context add NAME --server URL) to send them, or logout --force to drop them", changes(n))
		}
		return fmt.Sprintf("%s queued from before are kept under the old key (household %s already has its own queue): open a context with no household to send them", changes(n), owner)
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
// household ("" = the only membership there is; several is not resolved).
func resolveMe(members []domain.Member, userID domain.UserID, household string) (domain.Member, bool) {
	if userID == "" {
		return domain.Member{}, false // members without a login have User == ""
	}
	var found []domain.Member
	for _, m := range members {
		if m.User == userID && (household == "" || m.Household == household) {
			found = append(found, m)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return domain.Member{}, false
}

// householdOptions are the households the user has a member in, with names.
func householdOptions(ctx context.Context, client *pbapi.Client, userID domain.UserID) ([]ui.HouseholdOption, error) {
	members, err := client.ListMembers(ctx) // every household the account is in
	if err != nil {
		return nil, &ui.UserError{Msg: "could not load household members", Err: err}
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
		return nil, &ui.UserError{Msg: "could not load households", Err: err}
	}
	for _, h := range hs {
		names[h.ID] = h.Name
	}
	opts := make([]ui.HouseholdOption, 0, len(mine))
	for _, m := range mine {
		name := domain.SanitizeText(names[m.Household])
		if name == "" {
			name = m.Household
		}
		opts = append(opts, ui.HouseholdOption{ID: m.Household, Name: name, Member: m})
	}
	sort.SliceStable(opts, func(i, j int) bool { return opts[i].Name < opts[j].Name })
	return opts, nil
}

// identify resolves the household member behind the signed-in user of record
// (§11.9.6), and that user's email. With household it is the member in that
// household; without, the account's only one, or a *ui.ChoiceError when there
// are several.
func identify(ctx context.Context, client *pbapi.Client, record json.RawMessage, household string) (domain.Member, string, error) {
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
		return domain.Member{}, "", &ui.UserError{Msg: "could not load household members", Err: err}
	}
	if me, ok := resolveMe(members, user.ID, household); ok {
		return me, email, nil
	}
	if household != "" { // a context for a household this account is not in
		opts, _ := householdOptions(ctx, client, user.ID)
		msg := fmt.Sprintf("this account is not a member of household %s", household)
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
	opts, err := householdOptions(ctx, client, user.ID)
	if err != nil {
		return domain.Member{}, "", err
	}
	return domain.Member{}, "", &ui.ChoiceError{Options: opts, Email: email}
}

func describeOptions(opts []ui.HouseholdOption) string {
	parts := make([]string, len(opts))
	for i, o := range opts {
		parts[i] = fmt.Sprintf("%s (%s)", domain.SanitizeText(o.Name), domain.SanitizeText(o.ID))
	}
	return strings.Join(parts, ", ")
}

// chooseAdvice is the one-line error of a command that cannot ask: MCP, and
// the household commands.
func chooseAdvice(ce *ui.ChoiceError) string {
	return ce.Error() + "; choose one: vandag-tui context add NAME --server URL --household ID (or open vandag-tui and pick one)"
}

// ---- the `household` subcommand -------------------------------------------

func householdUsage(w io.Writer) {
	fmt.Fprint(w, `usage: vandag-tui household list [--context NAME | --server URL]
       vandag-tui household create NAME --member-name N [--timezone TZ]
                                        [--context NAME | --server URL] [--add-context CTX]

list shows the households your account is a member of (* marks the context's).
create makes a household with you as its first member and prints the command
that adds a context for it; --add-context CTX adds that context itself.
`)
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// contextNameFor suggests a context name for a household name.
func contextNameFor(f contexts.File, household string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(household), "-"), "-")
	if len(s) > 28 {
		s = strings.Trim(s[:28], "-")
	}
	if s == "" {
		s = "household"
	}
	return f.FreeName(s)
}

// householdCmd is `vandag-tui household ...`.
func (d tuiDeps) householdCmd(args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "household:", domain.SanitizeText(err.Error()))
		return exitCode(err)
	}
	if len(args) == 0 {
		householdUsage(stderr)
		return fail(usagef("household needs a command: list or create"))
	}
	switch args[0] {
	case "list", "create":
		return d.householdRun(args[0], args[1:], stdout, stderr, fail)
	case "help", "-h", "--help":
		householdUsage(stdout)
		return 0
	}
	householdUsage(stderr)
	return fail(usagef("unknown household command %q", domain.SanitizeText(args[0])))
}

func (d tuiDeps) householdRun(verb string, args []string, stdout, stderr io.Writer, fail func(error) int) int {
	name, rest := "", args
	if verb == "create" {
		name, rest = splitName(args)
	}
	fs := flag.NewFlagSet("household "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", os.Getenv("VANDAG_SERVER"), "the server (an ad-hoc context; or $VANDAG_SERVER)")
	ctxName := fs.String("context", os.Getenv("VANDAG_CONTEXT"), "the context whose account to use (or $VANDAG_CONTEXT)")
	var memberName, zone, addCtx *string
	if verb == "create" {
		memberName = fs.String("member-name", "", "your name in the new household (required)")
		zone = fs.String("timezone", "", "IANA time zone (default this machine's)")
		addCtx = fs.String("add-context", "", "also add a context with this name for the new household")
	}
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	if verb == "create" && name == "" && fs.NArg() == 1 {
		name = fs.Arg(0)
	} else if fs.NArg() > 0 {
		return fail(usagef("unexpected argument %q", domain.SanitizeText(fs.Arg(0))))
	}
	var input pbapi.NewHousehold
	if verb == "create" {
		var err error
		if input, err = householdInput(name, *memberName, *zone); err != nil {
			householdUsage(stderr)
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
		return fail(fmt.Errorf("context %q is local: it has no households", t.Name))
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
		return d.householdList(ctx, client, user.ID, t, stdout, fail)
	}
	return d.householdCreate(ctx, client, input, t, *addCtx, stdout, stderr, fail)
}

// householdInput checks the arguments of `household create`, as the server
// will (and the time zone as only Go can).
func householdInput(name, member, zone string) (pbapi.NewHousehold, error) {
	printable := func(s string) bool {
		n := utf8.RuneCountInString(s)
		return n >= 1 && n <= 64 && domain.SanitizeText(s) == s && !strings.ContainsAny(s, "\n\t")
	}
	name, member = strings.TrimSpace(name), strings.TrimSpace(member)
	switch {
	case name == "":
		return pbapi.NewHousehold{}, usagef("create needs a household NAME")
	case !printable(name):
		return pbapi.NewHousehold{}, usagef("the household name must be 1 to 64 printable characters")
	case member == "":
		return pbapi.NewHousehold{}, usagef("create needs --member-name N (your name in the household)")
	case !printable(member):
		return pbapi.NewHousehold{}, usagef("--member-name must be 1 to 64 printable characters")
	}
	if zone == "" {
		zone = localstore.LocalZone()
	}
	if !localstore.ValidZone(zone) {
		return pbapi.NewHousehold{}, usagef("--timezone %q is not a time zone (use an IANA name such as Europe/London)", domain.SanitizeText(zone))
	}
	return pbapi.NewHousehold{Name: name, Timezone: zone, MemberName: member}, nil
}

func (d tuiDeps) householdList(ctx context.Context, client *pbapi.Client, userID string, t target, stdout io.Writer, fail func(error) int) int {
	opts, err := householdOptions(ctx, client, userID)
	if err != nil {
		return fail(err)
	}
	if len(opts) == 0 {
		fmt.Fprintln(stdout, "No households: this account has no member profile yet. Make one with: vandag-tui household create NAME --member-name N")
		return 0
	}
	for _, o := range opts {
		mark := " "
		if o.ID == t.Household {
			mark = "*"
		}
		fmt.Fprintf(stdout, "%s %s  %s  (you are %s)\n", mark, o.ID, domain.SanitizeText(o.Name), domain.SanitizeText(o.Member.Name))
	}
	if t.Household == "" && len(opts) > 1 {
		fmt.Fprintln(stdout, "\nThis context has no household chosen: open vandag-tui and pick one, or add a context with --household ID.")
	}
	return 0
}

func (d tuiDeps) householdCreate(ctx context.Context, client *pbapi.Client, in pbapi.NewHousehold, t target, addCtx string, stdout, stderr io.Writer, fail func(error) int) int {
	res, err := client.CreateHousehold(ctx, in)
	if err != nil {
		var ae *pbapi.APIError
		if errors.As(err, &ae) && ae.Message != "" && (ae.Status == 400 || ae.Status == 403) {
			return fail(fmt.Errorf("the server refused it: %s", ae.Message))
		}
		return fail(fmt.Errorf("could not create the household: %w", err))
	}
	id := res.Household.ID
	if !pbapi.ValidHouseholdID(id) {
		return fail(errors.New("the server answered with an unusable household id"))
	}
	fmt.Fprintf(stdout, "Created household %q (%s) with you in it as %q.\n", domain.SanitizeText(res.Household.Name), id, domain.SanitizeText(res.Member.Name))
	store := d.contextStore()
	f, _ := store.Load()
	suggest := addCtx
	if suggest == "" {
		suggest = contextNameFor(f, in.Name)
	}
	cmdline := fmt.Sprintf("vandag-tui context add %s --server %s --household %s", suggest, t.Base, id)
	if addCtx == "" {
		fmt.Fprintf(stdout, "To work on it, add a context:\n  %s\n", cmdline)
		return 0
	}
	err = store.Update(func(f *contexts.File) error {
		if err := f.Add(addCtx, t.Base); err != nil {
			return err
		}
		return f.SetHousehold(addCtx, id)
	})
	if err != nil {
		fmt.Fprintf(stderr, "household: the household was created but the context was not added: %s\nAdd it yourself:\n  %s\n", domain.SanitizeText(err.Error()), cmdline)
		return 1
	}
	fmt.Fprintf(stdout, "Added context %s. Switch to it with: vandag-tui context use %s\n", addCtx, addCtx)
	return 0
}
