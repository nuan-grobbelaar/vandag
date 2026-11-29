package main

// Local contexts at start-up (§11.8): the program opens straight on Today with
// the tasks file as its backend. No token store, no Connect screen, no refresh,
// no queue, no stream.

import (
	"context"
	"time"

	"vandag/tui/internal/localstore"
	"vandag/tui/internal/seenstore"
	"vandag/tui/internal/ui"
)

// localTick is how often a running local session looks at its file for changes
// another process made (the MCP server, say): a stat, so it can be often.
const localTick = 2 * time.Second

// openLocal opens the tasks file of target t. A file that cannot be read is
// an error naming it.
func (d tuiDeps) openLocal(t target) (*localstore.Store, error) {
	o := *t.Local
	o.Now = d.now
	return localstore.Open(o)
}

// localConfig is how the program starts on a local context.
func (d tuiDeps) localConfig(t target) (ui.Config, error) {
	store, err := d.openLocal(t)
	if err != nil {
		return ui.Config{}, err
	}
	me := store.Me()
	load := ui.APILoader(store, store.HouseholdID())
	cfg := ui.Config{
		Me: me.ID,
		Load: func(ctx context.Context) (ui.Data, error) {
			store.MarkSeen() // before reading, so a write during the read shows as a change
			return load(ctx)
		},
		Write:     ui.APIWriter{C: store},
		Changed:   store.Changed,
		TickEvery: localTick,
	}
	if path := d.seenFile(); path != "" {
		cfg.Seen = seenstore.New(path, "local/"+t.Name, me.ID)
	}
	return cfg, nil
}
