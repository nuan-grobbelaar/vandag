package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"vandag/tui/internal/domain"
	"vandag/tui/internal/pbapi"
)

// EventDelay is how long --demo waits before Kimberly "adds" a task.
const EventDelay = 30 * time.Second

// Events is the demo's stand-in for the realtime stream: no network. After
// delay it makes Kimberly add a task for Me (stored, so a later reload keeps
// it) and announces it as a create event, so the ● N NEW badge lights up live.
// The goroutine ends, and the channel closes, when ctx is done or after the
// one event.
func (s *Store) Events(ctx context.Context, delay time.Duration) <-chan pbapi.Event {
	ch := make(chan pbapi.Event, 1)
	go func() {
		defer close(ch)
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		s.mu.Lock()
		d := s.ensure()
		s.seq++
		now := s.now()
		t := domain.Task{
			ID: fmt.Sprintf("demo%04d", s.seq), Household: d.Household.ID,
			Title: "Pick up dry cleaning", Assignee: []string{string(Me)}, CreatedBy: "m2",
			Status: domain.StatusOpen, Due: pb(now), AllDay: true, Created: pb(now), Updated: pb(now),
		}
		d.Tasks = append(d.Tasks, t)
		s.mu.Unlock()
		rec, err := json.Marshal(t)
		if err != nil {
			return
		}
		select {
		case ch <- pbapi.Event{Kind: pbapi.EventRecord, Collection: pbapi.CollectionTasks, Action: "create", Record: rec}:
		case <-ctx.Done():
		}
	}()
	return ch
}
