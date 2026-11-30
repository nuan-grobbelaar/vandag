package ui

// The New screen's side of the root model (§11.12): the account picker's
// "New…" row and the Connect screen's "New local context" open it; it
// makes a context (and, for a new space, the space) and then restarts the
// program on it, the way the picker's choice does. Every side effect is in
// NewContextConfig, so tests use fakes.

import (
	"context"
	"errors"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/screens"
)

// NewContextConfig is the New screen's side effects, injected by main. A nil
// field turns off what needs it: no AddServer, no server kinds; no AddLocal,
// no local kind; no CreateSpace, no new-space kind; no ListSpaces, no existing
// spaces.
type NewContextConfig struct {
	// Zone is this machine's IANA zone: the default of a new space's zone.
	Zone string
	// ListSpaces lists the spaces the account (signed in to server) has a
	// member in, with the account's member in each.
	ListSpaces func(ctx context.Context, server string) ([]SpaceOption, error)
	// CreateSpace makes a space on server with the account as its first member.
	CreateSpace func(ctx context.Context, server string, in pbapi.NewSpace) (SpaceOption, error)
	// AddLocal adds a local context and makes it current, in one write. It
	// fails if name is taken. The tasks file is not created.
	AddLocal func(name, member, zone string) error
	// AddServer adds a server context for space and makes it current, in one
	// write. It fails if name is taken.
	AddServer func(name, server, space string) error
}

// newCallTimeout bounds the calls that go to the server.
const newCallTimeout = 30 * time.Second

// Messages of the New screen. gen says which call: an answer for an older one
// (the screen was left, or the call replaced) is dropped.
type (
	newSpacesMsg struct {
		gen    int64
		server string
		rows   []screens.ContextRow // the file's contexts when the call started
		opts   []SpaceOption
		err    error
	}
	// newDoneMsg is the end of a submit. made is set when a space was created
	// but the context could not be written.
	newDoneMsg struct {
		gen  int64
		name string
		made *screens.SpaceChoice
		err  error
	}
	// connectAutoMsg starts the sign-in of the field's server at once (the next
	// run after a context was picked on Connect, Connector.AutoStart).
	connectAutoMsg struct{}
)

// contextRowsNow is the file's contexts as they are now (else the snapshot).
func (m Model) contextRowsNow() []screens.ContextRow {
	c := m.cfg.Contexts
	if c == nil {
		return nil
	}
	if c.Rows != nil {
		return c.Rows()
	}
	return c.All
}

// newKeys is the footer's keymap for the New screen's step.
func (m Model) newKeys() keymap.Map { return m.keys.For(m.newctx.Context()) }

// memberName is the running member's name ("" when not loaded).
func (m Model) memberName() string {
	for _, mb := range m.members {
		if mb.ID == m.me {
			return mb.Name
		}
	}
	return ""
}

func (m Model) newProps() screens.NewContextProps {
	p := screens.NewContextProps{
		Keys: m.keys, Theme: m.cfg.Theme, Names: m.newNames, Member: domain.SanitizeText(m.memberName()),
		Width: m.width, Height: m.height, Footer: m.footerFor(m.newKeys()),
	}
	nc := m.newConfig()
	if nc == nil {
		return p
	}
	p.Zone = nc.Zone
	if server := m.account.Server; !m.connNew && server != "" && nc.AddServer != nil {
		p.Server, p.CanCreate = server, nc.CreateSpace != nil
		if mk := m.newMade; mk != nil && mk.server == server {
			p.Made = &screens.SpaceChoice{ID: mk.ID, Name: mk.Name}
		}
	}
	return p
}

func (m Model) newConfig() *NewContextConfig {
	if c := m.cfg.Contexts; c != nil {
		return c.New
	}
	return nil
}

// madeSpace is a space this session created on server whose context could not
// be saved. It is kept until the context is saved (the program then restarts)
// and while the session stays on that server: choosing "Space on <server>"
// again resumes it instead of making a second space for one intent.
type madeSpace struct {
	server, ID, Name string
}

func namesOf(rows []screens.ContextRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Name
	}
	return out
}

// uncovered are the spaces of opts that have no context on server yet: a space
// is covered by a server context on that server naming it, or naming none while
// the account is in just one space (§11.12.1).
func uncovered(opts []SpaceOption, rows []screens.ContextRow, server string) []screens.SpaceChoice {
	covered, unset := map[string]bool{}, false
	for _, r := range rows {
		if r.Kind == "server" && r.Server == server {
			if r.Space != "" {
				covered[r.Space] = true
			} else {
				unset = true
			}
		}
	}
	if unset && len(opts) == 1 {
		covered[opts[0].ID] = true
	}
	var out []screens.SpaceChoice
	for _, o := range opts {
		if !covered[o.ID] {
			out = append(out, screens.SpaceChoice{ID: o.ID, Name: domain.SanitizeText(o.Name)})
		}
	}
	return out
}

// openNew is "New…" in the picker: the New screen goes on top of Account.
func (m Model) openNew() (tea.Model, tea.Cmd) {
	nc := m.newConfig()
	if nc == nil {
		return m.sync(), nil
	}
	m.newNames = namesOf(m.contextRowsNow())
	m = m.push(ScreenNewContext, "")
	m.newGen++
	p := m.newProps()
	loading := p.Server != "" && nc.ListSpaces != nil
	m.newctx = screens.OpenNewContext(p, false, loading)
	var cmd tea.Cmd
	if loading {
		cmd = m.listSpacesCmd(m.newGen, p.Server)
	}
	return m.sync(), cmd
}

// openNewLocal is "New local context" on the Connect screen.
func (m Model) openNewLocal() (tea.Model, tea.Cmd) {
	if nc := m.newConfig(); nc == nil || nc.AddLocal == nil {
		return m.sync(), nil
	}
	m.newNames = namesOf(m.contextRowsNow())
	m.newGen++
	m.connNew = true
	m.newctx = screens.OpenNewContext(m.newProps(), true, false)
	return m.sync(), nil
}

func (m Model) listSpacesCmd(gen int64, server string) tea.Cmd {
	nc, rows := m.newConfig(), m.contextRowsNow()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), newCallTimeout)
		defer cancel()
		opts, err := nc.ListSpaces(ctx, server)
		return newSpacesMsg{gen: gen, server: server, rows: rows, opts: opts, err: err}
	}
}

// updateNewContext handles a key on the New screen.
func (m Model) updateNewContext(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	var in screens.NewContextIntent
	var cmd tea.Cmd
	m.newctx, cmd, in = m.newctx.Update(msg, m.newKeys())
	switch {
	case in.Back:
		m.newGen++ // an answer still out is no longer wanted
		if m.connNew {
			m.connNew = false
		} else {
			m = m.pop()
		}
	case in.Submit != nil:
		return m.submitNew(*in.Submit)
	}
	return m.sync(), cmd
}

// submitNew carries a valid form out (§11.12.4). The order is the point:
// the server is asked first (a new space), the file is written last, in one
// update, and the restart comes only when that worked.
func (m Model) submitNew(f screens.NewContextForm) (tea.Model, tea.Cmd) {
	nc := m.newConfig()
	if nc == nil {
		return m.sync(), nil
	}
	server := m.account.Server
	m.newGen++
	gen := m.newGen
	working := "saving…"
	if f.Kind == screens.NewServerSpace && f.MadeID == "" {
		working = "creating the space…"
	}
	m.newctx = m.newctx.BeginWorking(working)
	run := func() tea.Msg {
		done := func(err error) tea.Msg { return newDoneMsg{gen: gen, name: f.Context, err: err} }
		switch f.Kind {
		case screens.NewLocal:
			if nc.AddLocal == nil {
				return done(errors.New("local contexts are not available here"))
			}
			return done(nc.AddLocal(f.Context, f.Member, f.Zone))
		case screens.NewExistingSpace:
			if nc.AddServer == nil || !pbapi.ValidHouseholdID(f.SpaceID) {
				return done(errors.New("this space cannot be added here"))
			}
			return done(nc.AddServer(f.Context, server, f.SpaceID))
		}
		if nc.AddServer == nil || nc.CreateSpace == nil {
			return done(errors.New("a new space cannot be made here"))
		}
		id, name := f.MadeID, f.MadeName
		if id == "" {
			ctx, cancel := context.WithTimeout(context.Background(), newCallTimeout)
			defer cancel()
			made, err := nc.CreateSpace(ctx, server, pbapi.NewSpace{Name: f.Space, Timezone: f.Zone, MemberName: f.Member})
			if err != nil {
				return done(err) // nothing was written
			}
			if !pbapi.ValidHouseholdID(made.ID) {
				return done(errors.New("the server answered with an unusable space id"))
			}
			id, name = made.ID, made.Name
			if name == "" {
				name = f.Space
			}
		}
		if err := nc.AddServer(f.Context, server, id); err != nil {
			return newDoneMsg{gen: gen, name: f.Context, err: err, made: &screens.SpaceChoice{ID: id, Name: name}}
		}
		return done(nil)
	}
	return m.sync(), run
}

// onNewContext handles the answers of the New screen's calls.
func (m Model) onNewContext(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.screen != ScreenNewContext && !m.connNew {
		return m, nil
	}
	switch msg := msg.(type) {
	case newSpacesMsg:
		if msg.gen != m.newGen {
			return m, nil
		}
		if msg.err != nil {
			m.newctx = m.newctx.SetSpaces(nil, domain.SanitizeText(msg.err.Error()))
		} else {
			m.newctx = m.newctx.SetSpaces(uncovered(msg.opts, msg.rows, msg.server), "")
		}
		return m.sync(), nil
	case newDoneMsg:
		if msg.gen != m.newGen {
			return m, nil
		}
		if msg.err != nil {
			text := domain.SanitizeText(msg.err.Error())
			if msg.made != nil {
				m.newMade = &madeSpace{server: m.account.Server, ID: msg.made.ID, Name: msg.made.Name}
				text = fmt.Sprintf("space %q was created but its context was not saved: %s; %s tries again",
					domain.SanitizeText(msg.made.Name), text, m.keys.Label("submit"))
				m.newctx = m.newctx.FailSaved(*msg.made, text)
			} else {
				m.newctx = m.newctx.Fail(text)
			}
			return m.sync(), nil
		}
		name := msg.name
		return m.sync(), func() tea.Msg { return switchContextMsg{name: name} }
	}
	return m, nil
}
