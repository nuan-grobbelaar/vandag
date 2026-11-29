package main

// The wiring of the Connect screen (§5.1): the real device-code calls, the
// token store and the per-account session, behind ui.Connector so the screen
// never touches the network or the disk itself.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"vandag/tui/internal/authstore"
	"vandag/tui/internal/contexts"
	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/serverstate"
	"vandag/tui/internal/ui"
)

// connector builds the ui.Connector for one run of the program.
type connector struct {
	d   tuiDeps
	ctx context.Context // the program's: sessions and their streams end with it

	// ctxName is the running context ("" for an ad-hoc --server session): a
	// sign-in to another server typed on the Connect screen moves it there.
	ctxName string
	// space is the running context's space (§11.9; "" = not chosen):
	// a pick on the Connect screen sets it.
	space string
	// server is the server space belongs to ("" = whichever the first
	// sign-in is on): a sign-in on another one starts without a space.
	server string
	// explicit says ctxName was named on the Connect screen (§11.12.6): the
	// sign-in makes it, or moves it, and makes it current. orig is the run's own
	// context, which Target("") goes back to.
	explicit bool
	orig     struct{ ctxName, space, server string }
	haveOrig bool

	mu      sync.Mutex
	clients map[string]*pbapi.Client // one signed-in client per server
}

// target is Connector.Target: the context the next sign-in is for, as the
// Connect screen's name field says (§11.12.6). "" goes back to the run's own.
func (c *connector) target(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.haveOrig {
		c.orig.ctxName, c.orig.space, c.orig.server, c.haveOrig = c.ctxName, c.space, c.server, true
	}
	if name == "" {
		c.ctxName, c.space, c.server, c.explicit = c.orig.ctxName, c.orig.space, c.orig.server, false
		return
	}
	c.ctxName, c.explicit, c.space, c.server = name, true, "", ""
	if f, err := c.d.contextStore().Load(); err == nil {
		if cur, ok := f.Get(name); ok && cur.Kind == contexts.KindServer {
			c.server, c.space = cur.Server, cur.Space // its own space stays with its own server
		}
	}
}

// name is the context the run is on now ("" for an ad-hoc session).
func (c *connector) name() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctxName
}

func (c *connector) isExplicit() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.explicit
}

// attempt is what a sign-in attempt was started for: the context named on the
// Connect screen (or the run's own) as it was when the attempt began. The
// attempt's goroutines read this snapshot, never the live fields, so an attempt
// that was cancelled cannot write under a name chosen for the next one.
type attempt struct {
	name          string
	explicit      bool
	space, server string
}

// spaceOn is the space the attempt's context works on for a sign-in on base:
// the space of another server is none.
func (a attempt) spaceOn(base string) string {
	if a.server != "" && a.server != base {
		return ""
	}
	return a.space
}

type attemptKey struct{}

// begin is Connector.Begin: ctx, carrying a snapshot of Target's state.
func (c *connector) begin(ctx context.Context) context.Context {
	c.mu.Lock()
	a := attempt{c.ctxName, c.explicit, c.space, c.server}
	c.mu.Unlock()
	return context.WithValue(ctx, attemptKey{}, a)
}

// at is the attempt ctx belongs to; a ctx without one (a start-up choice, a
// test) reads the live state.
func (c *connector) at(ctx context.Context) attempt {
	if a, ok := ctx.Value(attemptKey{}).(attempt); ok {
		return a
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return attempt{c.ctxName, c.explicit, c.space, c.server}
}

// commit is the one write a sign-in makes to the contexts file, after it has
// worked (and, for an account in several spaces, after the space was chosen:
// space is then that choice). An attempt without a context writes nothing.
//
//   - A context named on the Connect screen (explicit) is added, or moved to
//     base, given the space, and made current: in one update, so nothing is
//     left behind when any part fails (a context with no space, say).
//   - The run's own named context follows base when it was on another server
//     (§11.7; not for a derived `default`, which follows serverstate) and keeps
//     the chosen space.
func (c *connector) commit(a attempt, base, space string) (string, error) {
	if a.name == "" {
		return "", nil
	}
	store := c.d.contextStore()
	if a.explicit {
		used := a.name
		err := store.Update(func(f *contexts.File) error {
			cur, ok := f.Get(a.name)
			if !ok { // this server and space already have a context: open it, make no second one
				if same, dup := f.DuplicateOf(a.name, base, space); dup {
					used = same
					return f.Use(same)
				}
			}
			switch {
			case !ok:
				if err := f.Add(a.name, base); err != nil {
					return err
				}
			case cur.Kind != contexts.KindServer:
				return fmt.Errorf("context %q is local", a.name)
			case cur.Server != base:
				if err := f.Set(a.name, base); err != nil {
					return err
				}
			}
			if space != "" {
				if err := f.SetSpace(a.name, space); err != nil {
					return err
				}
			}
			return f.Use(a.name)
		})
		if err != nil {
			return a.name, err
		}
		return used, nil
	}
	if space == "" {
		f, err := store.Load()
		if err != nil || f.Derived {
			return a.name, err
		}
		if cur, ok := f.Get(a.name); !ok || cur.Server == base {
			return a.name, nil
		}
		return a.name, store.Update(func(f *contexts.File) error { return f.Set(a.name, base) })
	}
	return a.name, store.Update(func(f *contexts.File) error {
		if cur, ok := f.Get(a.name); ok && cur.Kind == contexts.KindServer && cur.Server != base {
			if err := f.Set(a.name, base); err != nil {
				return err
			}
		}
		return f.SetSpace(a.name, space)
	})
}

// settle commits the attempt's context and points the attempt (and so the
// session) at the context that was actually used: when the server and space
// already had one, that context is opened instead of making a second one,
// and the session says so. A failed write becomes the session's notice.
func (c *connector) settle(a *attempt, s *ui.Session, base, space string) {
	used, err := c.commit(*a, base, space)
	if err != nil {
		if s.Notice == "" {
			what := "could not update context " + a.name
			if space != "" {
				what = "could not remember the space"
			}
			s.Notice = what + ": " + domain.SanitizeText(err.Error())
		}
		return
	}
	if used != "" && used != a.name {
		if s.Notice == "" {
			s.Notice = "this server already has context " + used + ": using it instead of making " + a.name
		}
		c.renamed(a.name, used)
		a.name = used
	}
}

// renamed moves the run from context from to context to, when the run is
// still on from (a newer attempt may have moved it on already).
func (c *connector) renamed(from, to string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctxName == from {
		c.ctxName = to
	}
}

// sessionClient is the authenticated client of base. Every session on that
// server shares it, so a stream that is still running picks up a new token
// (SetToken) when the same account signs in again.
func (c *connector) sessionClient(base string) *pbapi.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	cl, ok := c.clients[base]
	if !ok {
		cl = c.d.newClient(base)
		c.clients[base] = cl
	}
	return cl
}

// connector returns the screen's callbacks. server prefills the field and
// notice shows under it.
func (c *connector) connector(server, notice string) *ui.Connector {
	d := c.d
	return &ui.Connector{
		Server: server,
		Notice: notice,
		Normalize: func(raw string) (string, error) {
			if strings.TrimSpace(raw) == "" {
				return "", errors.New("enter the address of your vandag server")
			}
			base, err := parseServer(raw)
			if err != nil {
				return "", fmt.Errorf("server address %w", err)
			}
			return base, nil
		},
		// The device calls use a client of their own: no token goes to
		// /device/start or /device/token, and an old dead one is not sent.
		Start: func(ctx context.Context, base string) (*pbapi.DeviceStart, error) {
			return d.newClient(base).StartDeviceAuth(ctx, "")
		},
		Poll: func(ctx context.Context, base string, s *pbapi.DeviceStart) (*pbapi.AuthResult, error) {
			return d.newClient(base).PollDeviceToken(ctx, s)
		},
		Open: func(u string) (bool, error) {
			if d.open == nil {
				return false, nil
			}
			return d.open(u)
		},
		Finish: c.finish,
		Remember: func(base string) {
			if p := d.stateFile(); p != "" {
				_ = serverstate.Store{Path: p}.Save(base) // a convenience: never worth an error
			}
		},
	}
}

// finish is a successful approval: put the token on the client, work out
// which member this login is, save the token, and build the session. It never
// returns the token, nor puts it in an error. Nothing is kept (the token
// included) for a sign-in that failed to resolve or was cancelled: ctx is
// checked before the token is saved and before the contexts file is written.
func (c *connector) finish(ctx context.Context, base string, res *pbapi.AuthResult, cur ui.Identity) (ui.Session, error) {
	a := c.at(ctx)
	client := c.sessionClient(base)
	// The token is on the client first (the member lookup needs it), then in
	// the store once the login is known to be usable: a refresh of the previous
	// account's token that is still out can then no longer win either.
	client.SetToken(res.Token)

	fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	me, email, err := identify(fctx, client, res.Record, a.spaceOn(base))
	var ce *ui.ChoiceError
	choice := errors.As(err, &ce)
	if err != nil && !choice {
		return ui.Session{}, err
	}
	if err := ctx.Err(); err != nil {
		return ui.Session{}, err
	}
	saveErr := c.d.store.Save(authstore.Creds{Server: base, Token: res.Token})
	if choice {
		c.attachPick(ce, base)
		return ui.Session{}, err
	}
	s := c.d.buildSession(c.ctx, base, a.spaceOn(base), client, me, cur)
	if err := ctx.Err(); err != nil {
		if s.Stop != nil {
			s.Stop()
		}
		return ui.Session{}, err
	}
	s.Email = email
	c.movedTo(base)
	c.settle(&a, &s, base, "")
	if saveErr != nil && s.Notice == "" {
		s.Notice = "could not keep you signed in: " + domain.SanitizeText(saveErr.Error())
	}
	s.Context = a.name
	return s, nil
}

// hh is the space the running context works on ("" = not chosen yet).
func (c *connector) hh() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.space
}

// hhOn is hh for a sign-in on base: the space of another server is none.
func (c *connector) hhOn(base string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.server != "" && c.server != base {
		return ""
	}
	return c.space
}

// movedTo records that the context now works on base: a space chosen
// before belonged to the old server.
func (c *connector) movedTo(base string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.server != base {
		c.server, c.space = base, ""
	}
}

// attachPickErr gives a space choice (§11.9.6) its way forward.
func (c *connector) attachPickErr(err error, base string) {
	var ce *ui.ChoiceError
	if errors.As(err, &ce) {
		c.attachPick(ce, base)
	}
}

// attachPick sets what choosing one of ce's spaces does: remember it in
// the context (an ad-hoc session has none: the choice then lasts for the run),
// and build the session on it.
func (c *connector) attachPick(ce *ui.ChoiceError, base string) {
	ce.Pick = func(ctx context.Context, opt ui.SpaceOption, cur ui.Identity) (ui.Session, error) {
		a := c.at(ctx)
		if err := ctx.Err(); err != nil {
			return ui.Session{}, err
		}
		c.movedTo(base)
		c.mu.Lock()
		c.space = opt.ID
		c.mu.Unlock()
		client := c.sessionClient(base)
		s := c.d.buildSession(c.ctx, base, opt.ID, client, opt.Member, cur)
		s.Email = ce.Email
		// One write: the context (made or moved, for a server typed on the
		// Connect screen) and its space together.
		c.settle(&a, &s, base, opt.ID)
		s.Context = a.name
		return s, nil
	}
}

// liveParts is what belongs to a session's client: the stream, the token
// refresher the UI's tick calls, and the two things the offline drain asks of
// it (is the token usable, renew it now).
type liveParts struct {
	realtime func() <-chan pbapi.Event
	refresh  func(context.Context) error
	valid    func() bool
	renew    func(context.Context) error
	stop     func()
}

// live wires it up. The stream ends when the program does, or on stop. Only
// the events of space reach the UI (§11.9.6).
func (d tuiDeps) live(ctx context.Context, base string, client *pbapi.Client, space domain.HouseholdID) liveParts {
	sctx, cancel := context.WithCancel(ctx)
	rf := &refresher{base: base, client: client, store: d.store, now: d.clock()}
	return liveParts{
		realtime: func() <-chan pbapi.Event {
			return pbapi.OnlyHousehold(client.NewDataRealtime().WithRefresh(rf.force).Run(sctx), space)
		},
		refresh: rf.maybe, valid: rf.valid, renew: rf.force,
		stop: func() { cancel(); rf.halt() },
	}
}

// buildSession is everything the UI needs for me on base. keySpace is the
// context's space (§11.9.5; "" = the files kept before several spaces
// existed). The queue, cache and seen stores are opened only when the account
// differs from cur, the one already running (that one keeps its own).
func (d tuiDeps) buildSession(ctx context.Context, base, keySpace string, client *pbapi.Client, me domain.Member, cur ui.Identity) ui.Session {
	id := ui.Identity{Server: base, User: me.User, Space: keySpace}
	scoped := pbapi.NewScoped(client, me.Household)
	s := ui.Session{Identity: id, Me: me.ID,
		Load: ui.APILoader(scoped, me.Household), Write: ui.APIWriter{C: scoped}}
	lv := d.live(ctx, base, client, me.Household)
	s.Realtime, s.Refresh, s.TokenOK, s.Renew, s.Stop = lv.realtime, lv.refresh, lv.valid, lv.renew, lv.stop
	if cur == id {
		return s
	}
	scope := scopeKey(base, keySpace)
	adopted := d.adoptLegacy(base, me.User, keySpace)
	var cfg ui.Config
	d.offlineFiles(&cfg, scope, me.User)
	s.Queue, s.Cache, s.Notice = cfg.Queue, cfg.Cache, cfg.Notice
	if s.Notice == "" {
		s.Notice = adopted
	}
	if path := d.seenFile(); path != "" && me.User != "" {
		s.Seen = seenstore.New(path, scope, me.User)
	}
	return s
}

// restore is Connector.Restore: the stored sign-in of base, refreshed and
// resolved as at start. No usable token is ui.ErrSignedOut.
func (c *connector) restore(ctx context.Context, base string, cur ui.Identity) (ui.Session, error) {
	a := c.at(ctx)
	me, email, err := connect(ctx, base, c.d.store, c.sessionClient(base), a.spaceOn(base))
	switch {
	case errors.Is(err, errNoToken), errors.Is(err, errSignedOut):
		return ui.Session{}, ui.ErrSignedOut
	case err != nil:
		c.attachPickErr(err, base)
		return ui.Session{}, err
	}
	if err := ctx.Err(); err != nil {
		return ui.Session{}, err
	}
	s := c.d.buildSession(c.ctx, base, a.spaceOn(base), c.sessionClient(base), me, cur)
	if err := ctx.Err(); err != nil {
		if s.Stop != nil {
			s.Stop()
		}
		return ui.Session{}, err
	}
	s.Email = email
	if a.explicit { // the stored sign-in of a context named on Connect: make it, and current
		c.movedTo(base)
		c.settle(&a, &s, base, "")
	}
	s.Context = a.name
	return s, nil
}
