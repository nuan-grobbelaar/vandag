package main

// Creating spaces and contexts from the TUI (docs/tui-design.md §11.12) at the
// program level: the writers behind the New screen on a real contexts file in a
// temp directory, the space calls through the connector against a fake server,
// the context a sign-in on Connect makes, and the restarts. No real config,
// keychain or network.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"vandag/tui/internal/contexts"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/serverstate"
	"vandag/tui/internal/ui"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAddLocalWritesTheContextAndNoTasksFile(t *testing.T) {
	d := localDeps(t)
	// the first write after a derived `default` keeps it
	if err := (serverstate.Store{Path: d.statePath}).Save("https://pb.example.com"); err != nil {
		t.Fatal(err)
	}
	nc := d.newContextConfig(d.contextStore(), nil)
	if nc.AddServer != nil || nc.ListSpaces != nil || nc.CreateSpace != nil {
		t.Fatal("a local run has no signed-in client: no server kinds")
	}
	if err := nc.AddLocal("work", "Sam", "Europe/London"); err != nil {
		t.Fatal(err)
	}
	f, err := d.contextStore().Load()
	if err != nil {
		t.Fatal(err)
	}
	w := f.Contexts["work"]
	if f.Derived || f.Current != "work" || w.Kind != contexts.KindLocal || w.Name != "Sam" || w.Timezone != "Europe/London" ||
		f.Contexts["default"].Server != "https://pb.example.com" {
		t.Fatalf("file: %+v", f)
	}
	if _, err := os.Stat(d.localDir); !os.IsNotExist(err) {
		t.Fatal("the tasks directory was created by adding the context")
	}
	// opening it does not create the file either; the first task does (§11.8)
	cfg, code, stderr := startOnly(t, []string{"--context", "work"}, d)
	if code != 0 || cfg.Contexts.LocalFile != localFile(d, "work") {
		t.Fatalf("start: %d %q", code, stderr)
	}
	if _, err := cfg.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(localFile(d, "work")); !os.IsNotExist(err) {
		t.Fatal("loading created the tasks file")
	}
	if _, err := cfg.Write.CreateTask(context.Background(), map[string]any{"title": "First"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(localFile(d, "work")); err != nil {
		t.Fatalf("the first task did not create the file: %v", err)
	}
}

func TestAddLocalRefusalsWriteNothing(t *testing.T) {
	d := localDeps(t)
	nc := d.newContextConfig(d.contextStore(), nil)
	if err := nc.AddLocal("Bad Name", "", ""); err == nil || !strings.Contains(err.Error(), "invalid context name") {
		t.Fatalf("bad name: %v", err)
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatal("a refused name created the file")
	}
	if err := nc.AddLocal("work", "", ""); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, d.contextsPath)
	if err := nc.AddLocal("work", "Other", ""); err == nil || !strings.Contains(err.Error(), `context "work" already exists`) {
		t.Fatalf("taken: %v", err)
	}
	if readFile(t, d.contextsPath) != before {
		t.Fatal("a refused add changed the file")
	}
	// the file as it was: no name, no zone
	if strings.Contains(before, `"name"`) || strings.Contains(before, `"timezone"`) {
		t.Fatalf("blank fields were written:\n%s", before)
	}
}

func TestAddServerWritesSpaceAndMakesItCurrent(t *testing.T) {
	d := ctxDeps(t)
	d.writeCtx(t, twoContexts)
	cn := &connector{d: d, ctx: context.Background(), clients: map[string]*pbapi.Client{}}
	nc := d.newContextConfig(d.contextStore(), cn)
	if err := nc.AddServer("kids", "https://pb.example.com", hhB); err != nil {
		t.Fatal(err)
	}
	f, _ := d.contextStore().Load()
	if c := f.Contexts["kids"]; c.Kind != contexts.KindServer || c.Server != "https://pb.example.com" || c.Space != hhB || f.Current != "kids" {
		t.Fatalf("file: %+v current %q", f.Contexts["kids"], f.Current)
	}
	if f.Contexts["home"].Server != "https://pb.example.com" || f.Contexts["work"].Server != "https://work.example.com" {
		t.Fatal("the other contexts changed")
	}
	before := readFile(t, d.contextsPath)
	for name, args := range map[string][3]string{
		"taken name":   {"home", "https://pb.example.com", hhB},
		"bad space id": {"other", "https://pb.example.com", "nope"},
		"bad name":     {"UPPER", "https://pb.example.com", hhB},
	} {
		if err := nc.AddServer(args[0], args[1], args[2]); err == nil {
			t.Errorf("%s accepted", name)
		}
		if readFile(t, d.contextsPath) != before {
			t.Errorf("%s changed the file", name)
		}
	}
}

func TestAdHocServerSavesANamedContext(t *testing.T) {
	d := ctxDeps(t)
	cn := &connector{d: d, ctx: context.Background(), clients: map[string]*pbapi.Client{}}
	nc := d.newContextConfig(d.contextStore(), cn)
	if err := nc.AddServer("home", "https://pb.example.com", hhA); err != nil {
		t.Fatal(err)
	}
	f, _ := d.contextStore().Load()
	if f.Current != "home" || f.Contexts["home"].Space != hhA || len(f.Contexts) != 1 {
		t.Fatalf("%+v", f)
	}
}

// ---- spaces through the connector ----------------------------------------------------

func signedInConnector(t *testing.T, a *hhAPI) (tuiDeps, *connector) {
	t.Helper()
	d := hhDeps(t, a)
	cn := &connector{d: d, ctx: context.Background(), clients: map[string]*pbapi.Client{}}
	cn.sessionClient(a.srv.URL).SetToken(fakeJWT("u1"))
	return d, cn
}

func TestListAndCreateSpaceUseTheSessionsClient(t *testing.T) {
	a := newHHAPI(t)
	d, cn := signedInConnector(t, a)
	nc := d.newContextConfig(d.contextStore(), cn)
	ctx := context.Background()
	opts, err := nc.ListSpaces(ctx, a.srv.URL)
	if err != nil || len(opts) != 2 || opts[0].Name != "Home" || opts[0].ID != hhA || opts[1].Name != "Work" {
		t.Fatalf("list: %+v %v", opts, err)
	}
	got, err := nc.CreateSpace(ctx, a.srv.URL, pbapi.NewSpace{Name: "Cabin", Timezone: "Europe/Oslo", MemberName: "Alex"})
	if err != nil || !pbapi.ValidHouseholdID(got.ID) || got.Name != "Cabin" || got.Member.Name != "Alex" {
		t.Fatalf("create: %+v %v", got, err)
	}
	if len(a.newHousehold) != 1 || a.newHousehold[0]["timezone"] != "Europe/Oslo" || a.newHousehold[0]["member_name"] != "Alex" {
		t.Fatalf("body %v", a.newHousehold)
	}
	// the server's refusal is worded as on the command line
	a.createStatus = 400
	if _, err = nc.CreateSpace(ctx, a.srv.URL, pbapi.NewSpace{Name: "x", Timezone: "UTC", MemberName: "A"}); err == nil ||
		err.Error() != "the server refused it: name must be 1 to 64 characters" {
		t.Fatalf("refusal: %v", err)
	}
	// and a server that cannot be reached
	a.srv.Close()
	if _, err = nc.CreateSpace(ctx, a.srv.URL, pbapi.NewSpace{Name: "x", Timezone: "UTC", MemberName: "A"}); err == nil ||
		!strings.HasPrefix(err.Error(), "could not create the space:") {
		t.Fatalf("network: %v", err)
	}
	// no sign-in, no listing
	cn2 := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}}
	if _, err := d.newContextConfig(d.contextStore(), cn2).ListSpaces(ctx, "https://other.example.com"); err == nil {
		t.Fatal("listed without a sign-in")
	}
}

func TestContextRowsCarryTheSpace(t *testing.T) {
	d := ctxDeps(t)
	d.writeCtx(t, ctxFile("https://pb.example.com", hhB))
	f, _ := d.contextStore().Load()
	rows := contextRows(f)
	if len(rows) != 1 || rows[0].Space != hhB {
		t.Fatalf("%+v", rows)
	}
}

// ---- a context named on the Connect screen ---------------------------------------------

// authResult is what a device sign-in of u1 gives.
func authResult() *pbapi.AuthResult {
	return &pbapi.AuthResult{Token: fakeJWT("u1"), Record: json.RawMessage(`{"id":"u1","email":"alex@example.com"}`)}
}

func oneSpaceAPI(t *testing.T) *hhAPI {
	t.Helper()
	a := newHHAPI(t)
	a.members = a.members[:2] // u1 is only in space A
	return a
}

func TestANamedSignInMakesTheContextOnlyAfterItWorked(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}} // ad hoc: no context name
	cn.target("fresh")
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatal("naming the context wrote the file before the sign-in")
	}
	s, err := cn.finish(ctx, a.srv.URL, authResult(), ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	f, err := d.contextStore().Load()
	c := f.Contexts["fresh"]
	if err != nil || f.Current != "fresh" || c.Kind != contexts.KindServer || c.Server != a.srv.URL || c.Space != "" || s.Context != "fresh" {
		t.Fatalf("file %+v current %q session context %q err %v", c, f.Current, s.Context, err)
	}
	if cn.name() != "fresh" {
		t.Fatalf("the run is on %q", cn.name())
	}
}

func TestANamedSignInReusesTheContextAlreadyOnThatServer(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	d.writeCtx(t, `{"version":1,"current":"solo","contexts":{
	  "home":{"kind":"server","server":"`+a.srv.URL+`"},
	  "solo":{"kind":"local"}}}`)
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}}
	cn.target("again")
	s, err := cn.finish(ctx, a.srv.URL, authResult(), ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	f, err := d.contextStore().Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, made := f.Contexts["again"]; made || len(f.Contexts) != 2 {
		t.Fatalf("a second context was made for the same server: %+v", f.Contexts)
	}
	if f.Current != "home" || s.Context != "home" || cn.name() != "home" {
		t.Fatalf("current %q session %q run %q, want home", f.Current, s.Context, cn.name())
	}
	if !strings.Contains(s.Notice, "already has context home") {
		t.Fatalf("notice %q", s.Notice)
	}
}

func TestAFailedSignInLeavesNoContextBehind(t *testing.T) {
	a := oneSpaceAPI(t)
	a.members = nil // signed in, but linked to no member
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	cn := &connector{d: d, ctx: context.Background(), clients: map[string]*pbapi.Client{}}
	cn.target("fresh")
	if _, err := cn.finish(context.Background(), a.srv.URL, authResult(), ui.Identity{}); err == nil {
		t.Fatal("expected the no-member error")
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatalf("a failed sign-in wrote the contexts file:\n%s", readFile(t, d.contextsPath))
	}
}

func TestANamedSignInInSeveralSpacesWritesAfterTheChoice(t *testing.T) {
	a := newHHAPI(t) // u1 is in A and B
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}}
	cn.target("fresh")
	_, err := cn.finish(ctx, a.srv.URL, authResult(), ui.Identity{})
	var ce *ui.ChoiceError
	if !errors.As(err, &ce) || len(ce.Options) != 2 {
		t.Fatalf("expected a choice: %v", err)
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatal("written before the space was chosen")
	}
	s, err := ce.Pick(ctx, ce.Options[1], ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	f, _ := d.contextStore().Load()
	if c := f.Contexts["fresh"]; f.Current != "fresh" || c.Server != a.srv.URL || c.Space != hhB || s.Context != "fresh" {
		t.Fatalf("%+v current %q ctx %q", c, f.Current, s.Context)
	}
}

func TestANamedSignInMovesAnExistingServerContext(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	d.writeCtx(t, `{"version":1,"current":"other","contexts":{
	  "other":{"kind":"server","server":"https://other.example.com"},
	  "home":{"kind":"server","server":"https://old.example.com","space":"`+hhB+`"}}}`)
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, ctxName: "other", server: "https://other.example.com"}
	cn.target("home")
	s, err := cn.finish(ctx, a.srv.URL, authResult(), ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	f, _ := d.contextStore().Load()
	if c := f.Contexts["home"]; f.Current != "home" || c.Server != a.srv.URL || c.Space != "" {
		t.Fatalf("%+v current %q", c, f.Current)
	}
	if f.Contexts["other"].Server != "https://other.example.com" {
		t.Fatal("the running context was changed")
	}
}

func TestANamedSignInOnTheSameServerOnlyMakesItCurrent(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	d.writeCtx(t, `{"version":1,"current":"other","contexts":{
	  "other":{"kind":"server","server":"https://other.example.com"},
	  "home":{"kind":"server","server":"`+a.srv.URL+`","space":"`+hhA+`"}}}`)
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, ctxName: "other"}
	cn.target("home")
	s, err := cn.finish(ctx, a.srv.URL, authResult(), ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	f, _ := d.contextStore().Load()
	if c := f.Contexts["home"]; f.Current != "home" || c.Server != a.srv.URL || c.Space != hhA || s.Identity.Space != hhA {
		t.Fatalf("%+v current %q space %q", c, f.Current, s.Identity.Space)
	}
}

func TestANamedSignInOnALocalContextIsRefusedAndWritesNothing(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	body := `{"version":1,"current":"solo","contexts":{"solo":{"kind":"local"}}}`
	d.writeCtx(t, body)
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, ctxName: "solo"}
	cn.target("solo") // the screen refuses this name; the connector holds the line too
	s, err := cn.finish(ctx, a.srv.URL, authResult(), ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if !strings.Contains(s.Notice, `could not update context solo: context "solo" is local`) {
		t.Fatalf("notice %q", s.Notice)
	}
	if got := readFile(t, d.contextsPath); got != body {
		t.Fatalf("the file changed:\n%s", got)
	}
}

func TestTargetWithAnEmptyNameGoesBackToTheRunsOwnContext(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	d.writeCtx(t, `{"version":1,"current":"home","contexts":{"home":{"kind":"server","server":"https://old.example.com"}}}`)
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}, ctxName: "home", server: "https://old.example.com"}
	cn.target("fresh")
	cn.target("")
	if cn.name() != "home" || cn.isExplicit() {
		t.Fatalf("name %q explicit %v", cn.name(), cn.isExplicit())
	}
	s, err := cn.finish(ctx, a.srv.URL, authResult(), ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	f, _ := d.contextStore().Load()
	if _, made := f.Contexts["fresh"]; made || f.Contexts["home"].Server != a.srv.URL || f.Current != "home" {
		t.Fatalf("the old rule (the running context follows): %+v", f)
	}
}

func TestANamedStoredSignInIsRestoredIntoTheNamedContext(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a) // a stored token for the server
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}}
	cn.target("fresh")
	s, err := cn.restore(ctx, a.srv.URL, ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	f, _ := d.contextStore().Load()
	if c := f.Contexts["fresh"]; f.Current != "fresh" || c.Server != a.srv.URL || s.Context != "fresh" {
		t.Fatalf("%+v current %q", c, f.Current)
	}
}

// ---- restarts ----------------------------------------------------------------------------

func TestPickingAServerContextOnConnectAsksForTheCodeOnTheNextRun(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	d := ctxDeps(t)
	d.writeCtx(t, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"https://pb.example.com"},
	  "work":{"kind":"server","server":"https://work.example.com"}}}`)
	var runs []ui.Config
	d.start = func(cfg ui.Config) error {
		runs = append(runs, cfg)
		if len(runs) == 1 { // the Connect screen: the person picked "work" in the list
			if err := cfg.Contexts.Use("work"); err != nil {
				t.Fatal(err)
			}
			cfg.Contexts.SwitchSignIn("work")
		}
		return nil
	}
	var errOut strings.Builder
	if code := runTUIWith(nil, &errOut, d); code != 0 {
		t.Fatalf("%d %q", code, errOut.String())
	}
	if len(runs) != 2 {
		t.Fatalf("%d runs", len(runs))
	}
	first, second := runs[0], runs[1]
	if !first.ConnectFirst || first.Connect.AutoStart || first.Connect.Target == nil || first.Contexts.New == nil || first.Contexts.New.AddLocal == nil {
		t.Fatalf("first run: %+v", first.Connect)
	}
	if !second.ConnectFirst || !second.Connect.AutoStart || second.Connect.Server != "https://work.example.com" || second.Contexts.Name != "work" {
		t.Fatalf("second run: connect %+v context %q", second.Connect, second.Contexts.Name)
	}
	f, _ := d.contextStore().Load()
	if f.Current != "work" {
		t.Fatalf("current %q", f.Current)
	}
}

func TestPickingAServerContextWithAStoredSignInOpensItWithoutACode(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.writeCtx(t, `{"version":1,"current":"home","contexts":{
	  "home":{"kind":"server","server":"https://pb.example.com"},
	  "work":{"kind":"server","server":"`+a.srv.URL+`"}}}`)
	var runs []ui.Config
	d.start = func(cfg ui.Config) error {
		runs = append(runs, cfg)
		if len(runs) == 1 {
			cfg.Contexts.SwitchSignIn("work")
		}
		return nil
	}
	var errOut strings.Builder
	if code := runTUIWith([]string{"--context", "home"}, &errOut, d); code != 0 || len(runs) != 2 {
		t.Fatalf("%d %q runs %d", code, errOut.String(), len(runs))
	}
	if second := runs[1]; second.ConnectFirst || second.Me == "" {
		t.Fatalf("a stored sign-in should open Today: %+v", second.Connect)
	}
	runs[1].Stop()
}

func TestAPlainSwitchDoesNotAskForACode(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	d := ctxDeps(t)
	d.writeCtx(t, twoContexts)
	var runs []ui.Config
	d.start = func(cfg ui.Config) error {
		runs = append(runs, cfg)
		if len(runs) == 1 {
			cfg.Contexts.Switch("work")
		}
		return nil
	}
	var errOut strings.Builder
	if code := runTUIWith(nil, &errOut, d); code != 0 || len(runs) != 2 || runs[1].Connect.AutoStart {
		t.Fatalf("%d %q runs %d", code, errOut.String(), len(runs))
	}
}

func TestSigningOutAfterANamedSignInComesBackToThatContext(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	var runs []ui.Config
	d.start = func(cfg ui.Config) error {
		runs = append(runs, cfg)
		if len(runs) == 1 { // an ad-hoc --server run, on Connect: sign in under a new name, then sign out
			cfg.Connect.Target("fresh")
			s, err := cfg.Connect.Finish(context.Background(), a.srv.URL, authResult(), ui.Identity{})
			if err != nil {
				t.Fatal(err)
			}
			s.Stop()
			cfg.Contexts.Switch("") // sign-out: the same context again
		}
		return nil
	}
	var errOut strings.Builder
	if code := runTUIWith([]string{"--server", a.srv.URL}, &errOut, d); code != 0 || len(runs) != 2 {
		t.Fatalf("%d %q runs %d", code, errOut.String(), len(runs))
	}
	if got := runs[1].Contexts.Name; got != "fresh" {
		t.Fatalf("the next run is on %q, not on the context just made", got)
	}
	if runs[1].Stop != nil {
		runs[1].Stop()
	}
}

func TestAFailedSignInSavesNoToken(t *testing.T) {
	a := oneSpaceAPI(t)
	a.members = nil // signed in, linked to no member
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	cn := &connector{d: d, ctx: context.Background(), clients: map[string]*pbapi.Client{}}
	if _, err := cn.finish(context.Background(), a.srv.URL, authResult(), ui.Identity{}); err == nil {
		t.Fatal("expected an error")
	}
	if _, err := d.store.Load(a.srv.URL); err == nil {
		t.Fatal("the token of a sign-in that did not resolve was saved")
	}
}

func TestACancelledSignInWritesNothing(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	ctx, cancel := context.WithCancel(context.Background())
	a.onMembers = cancel // esc arrives while the member is being looked up
	cn := &connector{d: d, ctx: context.Background(), clients: map[string]*pbapi.Client{}}
	cn.target("fresh")
	_, err := cn.finish(cn.begin(ctx), a.srv.URL, authResult(), ui.Identity{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatal("a cancelled sign-in wrote the contexts file")
	}
	if _, err := d.store.Load(a.srv.URL); err == nil {
		t.Fatal("a cancelled sign-in saved the token")
	}
}

func TestAnOldAttemptCannotWriteUnderTheNextName(t *testing.T) {
	a := oneSpaceAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}}
	cn.target("first")
	old := cn.begin(ctx) // attempt one starts...
	cn.target("second")  // ...is cancelled, and the person names the next one
	s, err := cn.finish(old, a.srv.URL, authResult(), ui.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	f, _ := d.contextStore().Load()
	if _, ok := f.Contexts["second"]; ok || f.Current != "first" || s.Context != "first" {
		t.Fatalf("contexts %v current %q session %q", f.Names(), f.Current, s.Context)
	}
}

func TestChoosingASpaceIsOneWriteAndLeavesNoSpacelessContext(t *testing.T) {
	a := newHHAPI(t)
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	ctx := context.Background()
	cn := &connector{d: d, ctx: ctx, clients: map[string]*pbapi.Client{}}
	cn.target("fresh")
	_, err := cn.finish(cn.begin(ctx), a.srv.URL, authResult(), ui.Identity{})
	var ce *ui.ChoiceError
	if !errors.As(err, &ce) {
		t.Fatalf("expected a choice: %v", err)
	}
	bad := ce.Options[0]
	bad.ID = "not-an-id"
	s, perr := ce.Pick(cn.begin(ctx), bad, ui.Identity{})
	if perr != nil {
		t.Fatal(perr)
	}
	defer s.Stop()
	if !strings.Contains(s.Notice, "could not remember the space") {
		t.Fatalf("notice %q", s.Notice)
	}
	if _, err := os.Stat(d.contextsPath); !os.IsNotExist(err) {
		t.Fatalf("a context without its space was left behind:\n%s", readFile(t, d.contextsPath))
	}
}

func TestARestartNeverReopensAContextThatWasNotWritten(t *testing.T) {
	t.Setenv("VANDAG_SERVER", "")
	t.Setenv("VANDAG_CONTEXT", "")
	a := oneSpaceAPI(t)
	a.members = nil // the sign-in under the new name fails
	d := hhDeps(t, a)
	d.store = newMemStore("", "")
	var runs []ui.Config
	d.start = func(cfg ui.Config) error {
		runs = append(runs, cfg)
		if len(runs) == 1 {
			cfg.Connect.Target("fresh")
			if _, err := cfg.Connect.Finish(cfg.Connect.Begin(context.Background()), a.srv.URL, authResult(), ui.Identity{}); err == nil {
				t.Fatal("expected the no-member error")
			}
			cfg.Contexts.Switch("")
		}
		return nil
	}
	var errOut strings.Builder
	if code := runTUIWith([]string{"--server", a.srv.URL}, &errOut, d); code != 0 || len(runs) != 2 {
		t.Fatalf("%d %q runs %d", code, errOut.String(), len(runs))
	}
	if got := runs[1].Contexts.Name; got != "" {
		t.Fatalf("the restart opened %q, which was never written", got)
	}
}
