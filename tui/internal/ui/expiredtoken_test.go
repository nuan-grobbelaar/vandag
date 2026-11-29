package ui

// An expired token is anonymous to PocketBase: a replay with one gets 404 on
// an update or delete and 403 on a create, which must never be read as
// "deleted" / "refused". These tests drive the offline drain with a token that
// is (or turns) expired.

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
	"vandag/tui/internal/writequeue"
)

type tokenFake struct {
	validCalls atomic.Int32
	renews     atomic.Int32
	renewAt    atomic.Int32 // the server's call count when renew ran
	renewed    atomic.Bool
	valid      func(call int, renewed bool) bool
	renewErr   error
}

// newTokModel is a loaded model with one change queued offline, and a token
// whose validity the test controls.
func newTokModel(t *testing.T, tf *tokenFake, withConnect bool) (*off8, Model, int) {
	t.Helper()
	d := fixture()
	o := &off8{fw: &fakeWriter{tasks: append([]domain.Task(nil), d.Tasks...)}, queue: writequeue.NewMemory()}
	cfg := o.config()
	cfg.TokenOK = func() bool { return tf.valid(int(tf.validCalls.Add(1)), tf.renewed.Load()) }
	cfg.Renew = func(context.Context) error {
		tf.renews.Add(1)
		tf.renewAt.Store(int32(o.fw.n()))
		if tf.renewErr == nil {
			tf.renewed.Store(true)
		}
		return tf.renewErr
	}
	if withConnect {
		cfg.Connect = newCfake().conn(srvURL, "")
		cfg.Account = Identity{Server: srvURL, User: "u1"}
	}
	var cur tea.Model = New(cfg)
	cur, _ = cur.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cur, _ = cur.Update(tasksLoadedMsg(d))
	m := cur.(Model)
	o.fw.err = errNet
	m = keys(m, "space") // Standup, queued
	if o.queue.Len() != 1 {
		t.Fatalf("setup: queue %d", o.queue.Len())
	}
	o.fw.err = nil
	tf.validCalls.Store(0)
	return o, m, o.fw.n()
}

func TestExpiredTokenIsRefreshedBeforeTheDrain(t *testing.T) {
	tf := &tokenFake{valid: func(_ int, renewed bool) bool { return renewed }}
	o, m, n0 := newTokModel(t, tf, true)
	m = tick(m)
	if tf.renews.Load() != 1 || int(tf.renewAt.Load()) != n0 {
		t.Fatalf("renews %d, server calls at renew %d (want %d: before any replay)", tf.renews.Load(), tf.renewAt.Load(), n0)
	}
	if o.fw.n() != n0+1 || o.queue.Len() != 0 || m.screen == ScreenConnect {
		t.Fatalf("calls %d queue %d screen %v", o.fw.n(), o.queue.Len(), m.screen)
	}
}

func TestRefreshRefusedBeforeTheDrainGoesToConnectWithTheQueueKept(t *testing.T) {
	tf := &tokenFake{valid: func(int, bool) bool { return false }, renewErr: pbapi.ErrUnauthorized}
	o, m, n0 := newTokModel(t, tf, true)
	m = tick(m)
	if m.screen != ScreenConnect || o.queue.Len() != 1 || o.fw.n() != n0 {
		t.Fatalf("screen %v queue %d calls %d->%d", m.screen, o.queue.Len(), n0, o.fw.n())
	}
	if v := view(m); !strings.Contains(v, "signed out — sign in again; 1 queued change is kept") {
		t.Fatalf("\n%s", v)
	}
	// without a Connector the hint stays and nothing is sent
	_, m2, n2 := newTokModel(t, &tokenFake{valid: func(int, bool) bool { return false }, renewErr: pbapi.ErrUnauthorized}, false)
	if m2 = tick(m2); !m2.syncBlocked || !strings.Contains(statusLine(m2), "sign-in expired") {
		t.Fatal("legacy hint missing")
	}
	_ = n2
}

// valid at the start of the drain, expired by the time the 404 comes.
func turnsExpired(call int, _ bool) bool { return call == 1 }

func TestUpdate404WithAnExpiredTokenKeepsTheEntryAndSignsOut(t *testing.T) {
	for _, status := range []int{404, 403} {
		tf := &tokenFake{valid: turnsExpired}
		o, m, _ := newTokModel(t, tf, true)
		o.fw.err = &pbapi.APIError{Status: status}
		m = tick(m)
		if m.screen != ScreenConnect || o.queue.Len() != 1 || !m.syncBlocked {
			t.Fatalf("%d: screen %v queue %d", status, m.screen, o.queue.Len())
		}
		if v := view(m); !strings.Contains(v, "1 queued change is kept") || strings.Contains(v, "deleted on the server") {
			t.Fatalf("%d:\n%s", status, v)
		}
		if tf.renews.Load() != 0 {
			t.Fatalf("%d: an expired token cannot be refreshed; renews %d", status, tf.renews.Load())
		}
	}
}

func TestUpdate404WithAValidTokenStillDropsAsDeleted(t *testing.T) {
	tf := &tokenFake{valid: func(int, bool) bool { return true }}
	o, m, _ := newTokModel(t, tf, true)
	o.fw.err = &pbapi.APIError{Status: 404}
	m = tick(m)
	if o.queue.Len() != 0 || m.screen == ScreenConnect || !strings.Contains(statusLine(m), "was deleted on the server") {
		t.Fatalf("queue %d screen %v status %q", o.queue.Len(), m.screen, statusLine(m))
	}
	if tf.renews.Load() != 1 {
		t.Fatalf("one refresh confirms the session: %d", tf.renews.Load())
	}
}

func TestA404ThatTheRefreshRefusesIsASignOutNotADeletion(t *testing.T) {
	tf := &tokenFake{valid: func(int, bool) bool { return true }, renewErr: pbapi.ErrUnauthorized} // revoked, exp still in the future
	o, m, _ := newTokModel(t, tf, true)
	o.fw.err = &pbapi.APIError{Status: 404}
	m = tick(m)
	if m.screen != ScreenConnect || o.queue.Len() != 1 {
		t.Fatalf("screen %v queue %d", m.screen, o.queue.Len())
	}
}

func TestDelete404WithAnExpiredTokenIsNotTakenAsAlreadyGone(t *testing.T) {
	tf := &tokenFake{valid: turnsExpired}
	o, m, _ := newTokModel(t, tf, true)
	if _, err := o.queue.Enqueue(writequeue.Entry{Action: writequeue.Delete, RecordID: "a1"}); err != nil {
		t.Fatal(err)
	}
	// the update goes first and succeeds; the delete's 404 is then the expired token's
	o.fw.delErr = &pbapi.APIError{Status: 404}
	tf.valid = func(call int, _ bool) bool { return call <= 1 }
	m = tick(m)
	if m.screen != ScreenConnect || o.queue.Len() != 1 {
		t.Fatalf("screen %v queue %d", m.screen, o.queue.Len())
	}
	if es := o.queue.List(); es[0].Action != writequeue.Delete {
		t.Fatalf("the delete must be the one kept: %+v", es)
	}
}

func TestOnlineDelete404WithABadSessionIsNotTakenAsGone(t *testing.T) {
	for _, c := range []struct {
		name     string
		valid    bool
		renewErr error
		wantBack bool
	}{
		{"expired token", false, nil, true},
		{"refresh refused", true, pbapi.ErrUnauthorized, true},
		{"session good", true, nil, false},
	} {
		fw := &fakeWriter{}
		m := newW5(t, 80, 24, fw, nil)
		m.cfg.TokenOK = func() bool { return c.valid }
		m.cfg.Renew = func(context.Context) error { return c.renewErr }
		m, cmd := do(openTaskScreen(t, m, "a1"), "d", "y")
		fw.delErr = &pbapi.APIError{Status: 404}
		m = settle(m, cmd)
		back := countIn(m, "a1") == 1
		if back != c.wantBack {
			t.Errorf("%s: task back = %v, want %v (status %q)", c.name, back, c.wantBack, m.writeErr)
		}
		if c.wantBack && !strings.Contains(m.writeErr, "could not delete") {
			t.Errorf("%s: error line %q", c.name, m.writeErr)
		}
	}
}
