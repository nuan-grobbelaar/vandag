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
	// household is the running context's household (§11.9; "" = not chosen):
	// a pick on the Connect screen sets it.
	household string
	// server is the server household belongs to ("" = whichever the first
	// sign-in is on): a sign-in on another one starts without a household.
	server string

	mu      sync.Mutex
	clients map[string]*pbapi.Client // one signed-in client per server
}

// followContext points the running named context at base after a sign-in
// there, when it was on another server. With no contexts file (the derived
// `default` follows serverstate, which Remember already updated) and for an
// ad-hoc session nothing is written.
func (c *connector) followContext(base string) error {
	if c.ctxName == "" {
		return nil
	}
	store := c.d.contextStore()
	f, err := store.Load()
	if err != nil || f.Derived {
		return err
	}
	if cur, ok := f.Get(c.ctxName); !ok || cur.Server == base {
		return nil
	}
	return store.Update(func(f *contexts.File) error { return f.Set(c.ctxName, base) })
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

// finish is a successful approval: save the token, put it on the client,
// work out which member this login is, and build the session. It never
// returns the token, nor puts it in an error.
func (c *connector) finish(ctx context.Context, base string, res *pbapi.AuthResult, cur ui.Identity) (ui.Session, error) {
	client := c.sessionClient(base)
	// Token on the client first, then the store: a refresh of the previous
	// account's token that is still out can then no longer win either.
	client.SetToken(res.Token)
	saveErr := c.d.store.Save(authstore.Creds{Server: base, Token: res.Token})

	fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	me, email, err := identify(fctx, client, res.Record, c.hhOn(base))
	if err != nil {
		c.attachPickErr(err, base)
		return ui.Session{}, err
	}
	s := c.d.buildSession(c.ctx, base, c.hhOn(base), client, me, cur)
	s.Email = email
	c.movedTo(base)
	if err := c.followContext(base); err != nil && s.Notice == "" {
		s.Notice = "could not update context " + c.ctxName + ": " + domain.SanitizeText(err.Error())
	}
	if saveErr != nil && s.Notice == "" {
		s.Notice = "could not keep you signed in: " + domain.SanitizeText(saveErr.Error())
	}
	return s, nil
}

// hh is the household the running context works on ("" = not chosen yet).
func (c *connector) hh() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.household
}

// hhOn is hh for a sign-in on base: the household of another server is none.
func (c *connector) hhOn(base string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.server != "" && c.server != base {
		return ""
	}
	return c.household
}

// movedTo records that the context now works on base: a household chosen
// before belonged to the old server.
func (c *connector) movedTo(base string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.server != base {
		c.server, c.household = base, ""
	}
}

// attachPickErr gives a household choice (§11.9.6) its way forward.
func (c *connector) attachPickErr(err error, base string) {
	var ce *ui.ChoiceError
	if errors.As(err, &ce) {
		c.attachPick(ce, base)
	}
}

// attachPick sets what choosing one of ce's households does: remember it in
// the context (an ad-hoc session has none: the choice then lasts for the run),
// and build the session on it.
func (c *connector) attachPick(ce *ui.ChoiceError, base string) {
	ce.Pick = func(ctx context.Context, opt ui.HouseholdOption, cur ui.Identity) (ui.Session, error) {
		c.movedTo(base)
		c.mu.Lock()
		c.household = opt.ID
		c.mu.Unlock()
		client := c.sessionClient(base)
		s := c.d.buildSession(c.ctx, base, opt.ID, client, opt.Member, cur)
		s.Email = ce.Email
		err := c.followContext(base) // a sign-in on a server typed on the Connect screen
		if err == nil {
			err = c.saveHousehold(opt.ID)
		}
		if err != nil && s.Notice == "" {
			s.Notice = "could not remember the household: " + domain.SanitizeText(err.Error())
		}
		return s, nil
	}
}

// saveHousehold writes the chosen household into the running context.
func (c *connector) saveHousehold(id string) error {
	if c.ctxName == "" {
		return nil
	}
	return c.d.contextStore().Update(func(f *contexts.File) error { return f.SetHousehold(c.ctxName, id) })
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
// the events of household reach the UI (§11.9.6).
func (d tuiDeps) live(ctx context.Context, base string, client *pbapi.Client, household domain.HouseholdID) liveParts {
	sctx, cancel := context.WithCancel(ctx)
	rf := &refresher{base: base, client: client, store: d.store, now: d.clock()}
	return liveParts{
		realtime: func() <-chan pbapi.Event {
			return pbapi.OnlyHousehold(client.NewDataRealtime().WithRefresh(rf.force).Run(sctx), household)
		},
		refresh: rf.maybe, valid: rf.valid, renew: rf.force,
		stop: func() { cancel(); rf.halt() },
	}
}

// buildSession is everything the UI needs for me on base. keyHousehold is the
// context's household (§11.9.5; "" = the files kept before several households
// existed). The queue, cache and seen stores are opened only when the account
// differs from cur, the one already running (that one keeps its own).
func (d tuiDeps) buildSession(ctx context.Context, base, keyHousehold string, client *pbapi.Client, me domain.Member, cur ui.Identity) ui.Session {
	id := ui.Identity{Server: base, User: me.User, Household: keyHousehold}
	scoped := pbapi.NewScoped(client, me.Household)
	s := ui.Session{Identity: id, Me: me.ID,
		Load: ui.APILoader(scoped, me.Household), Write: ui.APIWriter{C: scoped}}
	lv := d.live(ctx, base, client, me.Household)
	s.Realtime, s.Refresh, s.TokenOK, s.Renew, s.Stop = lv.realtime, lv.refresh, lv.valid, lv.renew, lv.stop
	if cur == id {
		return s
	}
	scope := scopeKey(base, keyHousehold)
	adopted := d.adoptLegacy(base, me.User, keyHousehold)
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
	me, email, err := connect(ctx, base, c.d.store, c.sessionClient(base), c.hhOn(base))
	switch {
	case errors.Is(err, errNoToken), errors.Is(err, errSignedOut):
		return ui.Session{}, ui.ErrSignedOut
	case err != nil:
		c.attachPickErr(err, base)
		return ui.Session{}, err
	}
	s := c.d.buildSession(c.ctx, base, c.hhOn(base), c.sessionClient(base), me, cur)
	s.Email = email
	return s, nil
}
