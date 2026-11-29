package main

// `vandag-tui import`: copy the tasks of a local context into a household on a
// server (docs/tui-design.md §11.10.5). It is a command line tool because the
// browser cannot read the local file. Ids are kept, so a rerun skips what a
// first run already copied.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"vandag/tui/internal/backend"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui"
)

func importUsage(w io.Writer) {
	fmt.Fprint(w, `usage: vandag-tui import --from LOCALCTX [--into SERVERCTX] [--dry-run]

Copies every task of the local context LOCALCTX into the household of the
server context SERVERCTX (default: the current context), keeping their ids, so
running it again skips what is already there. Your local member becomes you in
that household. The local file is never changed or deleted. --dry-run prints
what would happen and sends nothing. Needs a stored sign-in (vandag-tui login).
`)
}

// importCounts is the outcome of one run.
type importCounts struct{ Imported, Skipped, Failed int }

// importCmd is `vandag-tui import ...`.
func (d tuiDeps) importCmd(args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "import:", domain.SanitizeText(err.Error()))
		return exitCode(err)
	}
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "the local context to copy tasks from (required)")
	into := fs.String("into", "", "the server context to copy them into (default: the current context)")
	dry := fs.Bool("dry-run", false, "print what would be done and send nothing")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		return fail(usagef("unexpected argument %q", domain.SanitizeText(fs.Arg(0))))
	}
	if *from == "" {
		importUsage(stderr)
		return fail(usagef("import needs --from LOCALCTX (the local context to copy)"))
	}
	src, err := d.resolveContext(ctxRequest{Context: *from, ContextSrc: "--from"})
	if err != nil {
		return fail(err)
	}
	if src.Local == nil {
		return fail(usagef("--from %q is a server context: import copies a local context into a server household", *from))
	}
	dstReq := envRequest()
	if *into != "" {
		dstReq = ctxRequest{Context: *into, ContextSrc: "--into"}
	}
	dst, err := d.resolveContext(dstReq)
	if err != nil {
		return fail(err)
	}
	if dst.Local != nil {
		return fail(usagef("--into %q is a local context: import copies into a server household, not into a file", dst.Name))
	}
	if dst.Base == "" {
		return fail(usagef("no server context to import into: use --into SERVERCTX"))
	}

	store, err := d.openLocal(src)
	if err != nil {
		return fail(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	tasks, err := store.ListTasks(ctx)
	if err != nil {
		return fail(err)
	}
	localMe := store.Me().ID

	client := d.newClient(dst.Base)
	record, err := refreshSignIn(ctx, dst.Base, d.store, client)
	switch {
	case errors.Is(err, errNoToken), errors.Is(err, errSignedOut):
		login := "vandag-tui login --server " + dst.Base
		if dst.Name != "" {
			login = "vandag-tui login --context " + dst.Name
		}
		return fail(fmt.Errorf("not signed in — run `%s`", login))
	case err != nil:
		return fail(err)
	}
	me, _, err := identify(ctx, client, record, dst.Household)
	var choice *ui.ChoiceError
	if errors.As(err, &choice) {
		return fail(errors.New(chooseAdvice(choice)))
	}
	if err != nil {
		return fail(err)
	}
	scoped := pbapi.NewScoped(client, me.Household)

	hname := me.Household
	if h, err := scoped.GetHousehold(ctx, me.Household); err == nil && h.Name != "" {
		hname = domain.SanitizeText(h.Name) + " (" + me.Household + ")"
	}
	fmt.Fprintf(stdout, "%s %d task%s from local context %q into household %s on %s, as %q.\n",
		map[bool]string{true: "Would copy", false: "Copying"}[*dry], len(tasks), plural(len(tasks)),
		src.Name, hname, dst.Base, domain.SanitizeText(me.Name))

	counts, stopped := importTasks(ctx, scoped, tasks, localMe, me.ID, *dry, stdout, stderr)
	if stopped != nil {
		fmt.Fprintf(stderr, "import: stopped: %s\n", stopped)
	}
	if *dry {
		fmt.Fprintf(stdout, "Dry run: would import %d, skip %d (already there), fail %d. Nothing was sent.\n", counts.Imported, counts.Skipped, counts.Failed)
	} else {
		fmt.Fprintf(stdout, "Imported %d, skipped %d (already there), failed %d. The local file was not changed.\n", counts.Imported, counts.Skipped, counts.Failed)
	}
	if counts.Failed > 0 || stopped != nil {
		return 1
	}
	return 0
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// foreignMember is the first member id of t that is not the local member, "" if
// there is none. A local file has one member by design; any other id (a
// hand-edited file) cannot be mapped, and sent as it is it would be an id from
// nowhere.
func foreignMember(t domain.Task, localMe domain.MemberID) domain.MemberID {
	ids := append(append([]domain.MemberID{}, t.Assignee...), t.Rotation...)
	for _, c := range t.CompletedBy {
		ids = append(ids, c.Member)
	}
	for _, id := range ids {
		if id != localMe {
			return id
		}
	}
	return ""
}

// errNotSignedIn ends an import: the sign-in stopped working part-way.
var errNotSignedIn = errors.New("not signed in any more — run `vandag-tui login` and run the import again (it skips what is already there)")

func unauthorized(err error) bool {
	var ae *pbapi.APIError
	return errors.As(err, &ae) && ae.Status == 401
}

// importPayload is the create body for local task t, with the local member
// replaced by the member of the household. Fields a task does not use are left
// out, so the server applies its own defaults.
func importPayload(t domain.Task, localMe, serverMe domain.MemberID) map[string]any {
	swap := func(id domain.MemberID) domain.MemberID {
		if id == localMe {
			return serverMe
		}
		return id
	}
	swapAll := func(ids []domain.MemberID) []domain.MemberID {
		out := make([]domain.MemberID, len(ids))
		for i, id := range ids {
			out[i] = swap(id)
		}
		return out
	}
	p := map[string]any{
		"id":       t.ID,
		"title":    t.Title,
		"assignee": swapAll(t.Assignee),
		"status":   string(t.Status),
	}
	if t.Status == "" {
		p["status"] = string(domain.StatusOpen)
	}
	str := func(k, v string) {
		if v != "" {
			p[k] = v
		}
	}
	str("notes", t.Notes)
	str("due", t.Due)
	str("type", string(t.Type))
	str("done_at", t.DoneAt)
	str("recurrence", t.Recurrence)
	str("series_id", t.SeriesID)
	str("source", string(t.Source))
	if t.AllDay {
		p["all_day"] = true
	}
	if len(t.Rotation) > 0 {
		p["rotation"] = swapAll(t.Rotation)
	}
	if len(t.CompletedBy) > 0 {
		cb := make([]domain.Completion, len(t.CompletedBy))
		for i, c := range t.CompletedBy {
			cb[i] = domain.Completion{Member: swap(c.Member), DoneAt: c.DoneAt}
		}
		p["completed_by"] = cb
	}
	return p
}

// importTasks copies tasks one by one and counts them. A task with a member
// that is not the local one is refused up front and nothing is sent for it. A
// task the server already has (its id taken, and visible in this household) is
// skipped; any other refusal is a failure that is reported and does not stop the
// rest. A 401 does stop it (the second result says why; the tasks not reached
// are not counted). dry only reads.
func importTasks(ctx context.Context, c backend.Tasks, tasks []domain.Task, localMe, serverMe domain.MemberID, dry bool, stdout, stderr io.Writer) (importCounts, error) {
	var n importCounts
	have := map[string]bool{}
	if dry {
		existing, err := c.ListTasks(ctx)
		if unauthorized(err) {
			return n, errNotSignedIn
		}
		if err == nil {
			for _, t := range existing {
				have[t.ID] = true
			}
		} // another failed read only means a dry run that cannot tell what is already there
	}
	failed := func(t domain.Task, err error) {
		n.Failed++
		fmt.Fprintf(stderr, "failed   %s: %s\n", domain.SanitizeText(t.Title), importReason(err))
	}
	for _, t := range tasks {
		if ctx.Err() != nil {
			failed(t, ctx.Err())
			continue
		}
		if id := foreignMember(t, localMe); id != "" {
			failed(t, fmt.Errorf("assigned to an unknown local member %s; nothing sent", domain.SanitizeText(id)))
			continue
		}
		if dry {
			if have[t.ID] {
				n.Skipped++
				fmt.Fprintf(stdout, "skip     %s (%s)\n", domain.SanitizeText(t.Title), t.ID)
			} else {
				n.Imported++
				fmt.Fprintf(stdout, "import   %s (%s)\n", domain.SanitizeText(t.Title), t.ID)
			}
			continue
		}
		_, err := c.CreateTask(ctx, importPayload(t, localMe, serverMe))
		var ae *pbapi.APIError
		switch {
		case err == nil:
			n.Imported++
			fmt.Fprintf(stdout, "imported %s (%s)\n", domain.SanitizeText(t.Title), t.ID)
		case unauthorized(err):
			return n, errNotSignedIn
		case errors.As(err, &ae) && ae.IDExists():
			// Taken: ours from an earlier run, or someone else's. Only a copy
			// visible in this household counts as imported; "not there" means the
			// id belongs to another household; any other answer is reported as it is.
			_, gerr := c.GetTask(ctx, t.ID)
			var ge *pbapi.APIError
			switch {
			case gerr == nil:
				n.Skipped++
				fmt.Fprintf(stdout, "skipped  %s (%s)\n", domain.SanitizeText(t.Title), t.ID)
			case unauthorized(gerr):
				return n, errNotSignedIn
			case errors.As(gerr, &ge) && ge.Status == 404:
				failed(t, errors.New("its id is taken by a record outside this household"))
			default:
				failed(t, errors.New("its id is taken, and checking whether it is ours failed: "+importReason(gerr)))
			}
		default:
			failed(t, err)
		}
	}
	return n, nil
}

// importReason is a one-line, sanitised reason for a failed create.
func importReason(err error) string {
	var ae *pbapi.APIError
	if errors.As(err, &ae) {
		msg := ae.Message
		if len(ae.Fields) > 0 {
			if b, e := json.Marshal(ae.Fields); e == nil && msg == "" {
				msg = string(b)
			}
		}
		if msg != "" {
			return domain.SanitizeText(fmt.Sprintf("%s (HTTP %d)", msg, ae.Status))
		}
	}
	return domain.SanitizeText(err.Error())
}
