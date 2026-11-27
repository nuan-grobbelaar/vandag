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

	mu      sync.Mutex
	clients map[string]*pbapi.Client // one signed-in client per server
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
	me, err := identify(fctx, client, res.Record)
	if err != nil {
		return ui.Session{}, err
	}
	s := c.d.buildSession(c.ctx, base, client, me, cur)
	if saveErr != nil && s.Notice == "" {
		s.Notice = "could not keep you signed in: " + domain.SanitizeText(saveErr.Error())
	}
	return s, nil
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

// live wires it up. The stream ends when the program does, or on stop.
func (d tuiDeps) live(ctx context.Context, base string, client *pbapi.Client) liveParts {
	sctx, cancel := context.WithCancel(ctx)
	rf := &refresher{base: base, client: client, store: d.store, now: d.clock()}
	return liveParts{
		realtime: func() <-chan pbapi.Event { return client.NewDataRealtime().WithRefresh(rf.force).Run(sctx) },
		refresh:  rf.maybe, valid: rf.valid, renew: rf.force, stop: cancel,
	}
}

// buildSession is everything the UI needs for me on base. The queue, cache and
// seen stores are opened only when the account differs from cur, the one
// already running (that one keeps its own).
func (d tuiDeps) buildSession(ctx context.Context, base string, client *pbapi.Client, me domain.Member, cur ui.Identity) ui.Session {
	id := ui.Identity{Server: base, User: me.User}
	s := ui.Session{Identity: id, Me: me.ID,
		Load: ui.APILoader(client, me.Household), Write: ui.APIWriter{C: client}}
	lv := d.live(ctx, base, client)
	s.Realtime, s.Refresh, s.TokenOK, s.Renew, s.Stop = lv.realtime, lv.refresh, lv.valid, lv.renew, lv.stop
	if cur == id {
		return s
	}
	var cfg ui.Config
	d.offlineFiles(&cfg, base, me.User)
	s.Queue, s.Cache, s.Notice = cfg.Queue, cfg.Cache, cfg.Notice
	if path := d.seenFile(); path != "" && me.User != "" {
		s.Seen = seenstore.New(path, base, me.User)
	}
	return s
}

// restore is Connector.Restore: the stored sign-in of base, refreshed and
// resolved as at start. No usable token is ui.ErrSignedOut.
func (c *connector) restore(ctx context.Context, base string, cur ui.Identity) (ui.Session, error) {
	me, err := connect(ctx, base, c.d.store, c.sessionClient(base))
	switch {
	case errors.Is(err, errNoToken), errors.Is(err, errSignedOut):
		return ui.Session{}, ui.ErrSignedOut
	case err != nil:
		return ui.Session{}, err
	}
	return c.d.buildSession(c.ctx, base, c.sessionClient(base), me, cur), nil
}
