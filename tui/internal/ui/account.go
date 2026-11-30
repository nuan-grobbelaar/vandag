package ui

// The Account screen's side of the root model (§11.4): `,` opens it, `s`
// switches context and `o` signs out. Both end the program: main loops back
// through start-up on the context the model asks for (Config.Contexts.Switch),
// so a switch or a sign-out never has to patch a running session.

import (
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/ui/keymap"
	"vandag/tui/internal/ui/screens"
)

// Messages of the Account screen.
type (
	// switchContextMsg: current has been written; end the program on name.
	// signIn asks the next run to start its sign-in at once if it lands on
	// Connect (the Connect screen's list, §11.12.6).
	switchContextMsg struct {
		name   string
		signIn bool
	}
	// signedOutMsg is the outcome of Contexts.SignOut.
	signedOutMsg struct{ err error }
)

// accountKeys is the footer's keymap for the step the screen is on.
func (m Model) accountKeys() keymap.Map {
	c := m.cfg.Contexts
	canSwitch := c != nil && c.Use != nil && c.Switch != nil
	canSignOut := c != nil && c.SignOut != nil && c.Switch != nil && m.account.Server != ""
	return m.keys.For(m.acct.Context()).WithAccount(canSwitch, canSignOut)
}

// headerContext is the context name the list screens' header shows: only when
// the file has more than one, so a single-context setup looks as it always did.
func (m Model) headerContext() string {
	if c := m.cfg.Contexts; c != nil && len(c.All) > 1 {
		return c.Name
	}
	return ""
}

// accountStatus is the Status row.
func (m Model) accountStatus() string {
	switch {
	case m.localFile() != "":
		return "Local"
	case m.offline || m.rtAuth || m.syncBlocked:
		return "Offline"
	case m.rtDown:
		return "Reconnecting"
	}
	return "Live"
}

// localFile is the tasks file when the running context is local, else "".
func (m Model) localFile() string {
	if c := m.cfg.Contexts; c != nil {
		return c.LocalFile
	}
	return ""
}

func (m Model) accountProps() screens.AccountProps {
	p := screens.AccountProps{
		Keys: m.keys, Theme: m.cfg.Theme, Server: m.account.Server, Space: m.household.Name, Members: len(m.members),
		Status: m.accountStatus(), Pending: m.queue.Len(), Who: m.email,
		Width: m.width, Height: m.height, Footer: m.footerFor(m.keysNow()),
		File: m.localFile(), Zone: m.household.Timezone, ZoneFallback: m.zoneFallback,
	}
	if p.Who == "" {
		for _, mb := range m.members {
			if mb.ID == m.me {
				p.Who = mb.Name
			}
		}
	}
	if !m.syncedAt.IsZero() {
		p.Synced = m.syncedAt.In(m.location()).Format("15:04")
	}
	if c := m.cfg.Contexts; c != nil {
		p.Context, p.Contexts = c.Name, c.All
		p.CanNew = c.New != nil
		if c.Rows != nil && m.acct.Picking() {
			p.Contexts = c.Rows()
		}
		if c.Shared != nil && m.account.Server != "" {
			p.Shared = c.Shared(m.account.Server)
		}
	}
	return p
}

// updateAccount handles a key on the Account screen.
func (m Model) updateAccount(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	km := m.accountKeys()
	if !m.acct.Picking() && !m.acct.Confirming() && key.Matches(msg, m.keys.Account) {
		return m.pop().sync(), nil // `,` again closes it, like ? on Help
	}
	var in screens.AccountIntent
	m.acct, in = m.acct.Update(msg, km)
	switch {
	case in.Back:
		m = m.pop()
	case in.Pick != "":
		return m.pickContext(in.Pick)
	case in.New:
		return m.openNew()
	case in.SignOut:
		return m.signOutNow()
	}
	return m.sync(), nil
}

// pickContext writes `current` and ends the program on name.
func (m Model) pickContext(name string) (tea.Model, tea.Cmd) {
	c := m.cfg.Contexts
	if c == nil || c.Use == nil {
		return m.sync(), nil
	}
	if err := c.Use(name); err != nil {
		m.acct = m.acct.SetMessage("could not switch: " + domain.SanitizeText(err.Error()))
		return m.sync(), nil
	}
	return m.sync(), func() tea.Msg { return switchContextMsg{name: name} }
}

// signOutNow is `y` on the sign-out question. The session is quiesced first,
// in the command so that waiting for a drain or a refresh in flight never
// blocks the UI: the stream and the token refresher stop (a refresh must not
// save the token again after it is gone), the queue is closed after a running
// drain finishes and the cache stops writing (a drain or a load still out must
// not bring the files back that sign-out deletes). Then SignOut runs.
func (m Model) signOutNow() (tea.Model, tea.Cmd) {
	c, server := m.cfg.Contexts, m.account.Server
	if c == nil || c.SignOut == nil || server == "" {
		return m.sync(), nil
	}
	m.syncBlocked = true
	m = m.stopDrain()
	stop, q, cache := m.stop, m.queue, m.cfg.Cache
	m.stop = nil
	return m.sync(), func() tea.Msg {
		if stop != nil {
			stop()
		}
		q.Close()
		if cl, ok := cache.(interface{ Close() }); ok {
			cl.Close()
		}
		return signedOutMsg{err: c.SignOut(server)}
	}
}

// onAccount handles the answers of the two actions.
func (m Model) onAccount(msg tea.Msg) (tea.Model, tea.Cmd) {
	c := m.cfg.Contexts
	switch msg := msg.(type) {
	case switchContextMsg:
		switch {
		case c != nil && msg.signIn && c.SwitchSignIn != nil:
			c.SwitchSignIn(msg.name)
		case c != nil && c.Switch != nil:
			c.Switch(msg.name)
		}
		return m, tea.Quit
	case signedOutMsg:
		if msg.err != nil {
			// Not signed out: leave the question (a second `y` would run it again
			// on a session that has stopped) and say so. A restart is the safe way on.
			m.acct = m.acct.CloseConfirm().SetMessage("could not sign out: " + domain.SanitizeText(msg.err.Error()) + " (restart vandag-tui)")
			return m.sync(), nil
		}
		if c != nil && c.Switch != nil {
			c.Switch("") // the same context again: start-up finds no token and shows Connect
		}
		return m, tea.Quit
	}
	return m, nil
}
