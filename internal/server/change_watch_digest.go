package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/workspace"
)

const changeWindow = 30 * time.Second

func changeEvents(before, next workspace.ChangeObservation) []string {
	var events []string
	pushed := before.Head != next.Head
	if pushed {
		events = append(events, "New commit "+next.Head)
	}
	for _, name := range next.Failed {
		if pushed || !slices.Contains(before.Failed, name) {
			events = append(events, fmt.Sprintf("Check failed: %q", name))
		}
	}
	if next.Checks == "success" && (pushed || before.Checks != "success") {
		events = append(events, "Checks passed on "+next.Head)
	} else if !pushed && next.Checks == "failure" && before.Pending && !next.Pending && len(events) == 0 {
		events = append(events, "Checks settled with failures on "+next.Head)
	}
	for _, key := range slices.Sorted(maps.Keys(next.Activity)) {
		if old, ok := before.Activity[key]; !ok {
			events = append(events, "New "+key)
		} else if old != next.Activity[key] {
			events = append(events, "Updated "+key)
		}
	}
	return events
}

func (o *changeOwner) add(events []string, state string) {
	if len(events) == 0 && state == "open" {
		return
	}
	if o.ID == "" {
		o.ID = "change-" + newMessageID()
	}
	for _, event := range events {
		if len(o.Text)+len(event) > 3500 {
			if !strings.HasSuffix(o.Text, "More changes omitted.") {
				o.Text += "\nMore changes omitted."
			}
			break
		}
		o.Text += "\n" + event
	}
	// Reserve room for the terminal event even if the activity list overflowed.
	if state != "open" {
		o.Text += "\nChange request " + state + "."
	}
}

// Persist the observation and all recipients together before queue handoff.
// The same ID and bytes can then be retried after either side of a crash.
func (s *Server) PollChangeWatches(ctx context.Context, now time.Time) error {
	w := &s.changeWatches
	w.poll.Lock()
	defer w.poll.Unlock()
	var snapshot changeGroups
	if err := s.updateWatches(func(groups changeGroups) (bool, error) {
		snapshot = groups
		return false, nil
	}); err != nil {
		return err
	}
	var problem error
	for target, g := range snapshot {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !g.Due.IsZero() && !now.Before(g.Due) {
			if err := s.flushChange(ctx, target, now); err != nil {
				problem = errors.Join(problem, err)
				continue
			}
		}
		if g.Baseline.State != "open" {
			continue
		}
		var cwd string
		for id, o := range g.Owners {
			if s.watchAllowed(ctx, id, o, target, g.Number) {
				cwd = o.Sender.Cwd
				break
			}
		}
		if cwd == "" {
			problem = errors.Join(problem, s.flushChange(ctx, target, now))
			continue
		}
		next, err := workspace.ObserveChange(ctx, cwd, target, g.Number)
		if err != nil {
			problem = errors.Join(problem, errChangeUnavailable)
			continue
		}
		for key, revision := range g.Baseline.Activity {
			if _, ok := next.Activity[key]; !ok {
				next.Activity[key] = revision
			}
		}
		if reflect.DeepEqual(next, g.Baseline) {
			continue
		}
		events := changeEvents(g.Baseline, next)
		var schedule time.Time
		err = s.updateWatches(func(groups changeGroups) (bool, error) {
			current := groups[target]
			if current == nil || current.Generation != g.Generation {
				return false, nil
			}
			// A timer may have handed off the previous window while the forge read was in flight.
			// Never change the bytes of a due digest awaiting a receipt.
			if !current.Due.IsZero() && !time.Now().Before(current.Due) {
				return false, nil
			}
			current.Baseline = next
			if (len(events) > 0 || next.State != "open") && current.Due.IsZero() {
				current.Due = now.Add(changeWindow)
				schedule = current.Due
			}
			for _, owner := range current.Owners {
				owner.add(events, next.State)
			}
			return true, nil
		})
		if err == nil && !schedule.IsZero() {
			s.scheduleChangeFlush(target, schedule)
		}
		problem = errors.Join(problem, err)
	}
	return problem
}

func (s *Server) watchAllowed(ctx context.Context, id string, o *changeOwner, target string, number int) bool {
	rec, err := s.store.GetAgent(id)
	if err != nil || !s.queueSenderAllowed(o.Sender, rec) {
		return false
	}
	actual, err := changeTarget(ctx, rec.Cwd, number)
	return err == nil && actual == target
}

func (s *Server) flushChange(ctx context.Context, target string, now time.Time) error {
	var failed error
	err := s.updateWatches(func(groups changeGroups) (bool, error) {
		group := groups[target]
		if group == nil {
			return false, nil
		}
		changed := false
		for id, owner := range group.Owners {
			if !s.watchAllowed(ctx, id, owner, target, group.Number) {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				delete(group.Owners, id)
				changed = true
				continue
			}
			if owner.ID == "" || now.Before(group.Due) {
				continue
			}
			sender, err := json.Marshal(owner.Sender)
			if err != nil {
				return false, err
			}
			content, err := json.Marshal(queueContent{Text: sdk.FormatSystemNotificationPrompt("Change request update for " + target + owner.Text)})
			if err != nil {
				return false, err
			}
			if _, err = s.store.AdmitQueuedPrompt(ctx, id, owner.ID, owner.Sender.AccountID, content, sender); err != nil {
				failed = err
				continue
			}
			s.wakeAgentQueue(id)
			if group.Baseline.State != "open" {
				delete(group.Owners, id)
			} else {
				owner.ID, owner.Text = "", ""
			}
			changed = true
		}
		if len(group.Owners) == 0 {
			delete(groups, target)
		} else if failed == nil && !group.Due.IsZero() && !now.Before(group.Due) {
			changed = true
			group.Due = time.Time{}
		}
		return changed, nil
	})
	return errors.Join(failed, err)
}

// Only the controlling daemon observes forges. Offline commands opening a
// Server must never poll or wake a provider. Close cancels and joins the job.
func (s *Server) startChangeWatches() {
	s.startBackgroundTask(func() {
		ctx := s.backgroundContext()
		if err := s.updateWatches(func(groups changeGroups) (bool, error) {
			for target, g := range groups {
				if g.Due.After(time.Now()) {
					s.scheduleChangeFlush(target, g.Due)
				}
			}
			return false, nil
		}); err != nil {
			slog.Warn("Cannot recover pending change watches", "error", err)
		}
		for ctx.Err() == nil {
			if err := s.PollChangeWatches(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Warn("Change watch poll failed; will retry", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
		}
	})
}

func (s *Server) scheduleChangeFlush(target string, due time.Time) {
	s.afterBackground(time.Until(due), func() {
		ctx := s.backgroundContext()
		if err := s.flushChange(ctx, target, time.Now()); err != nil && ctx.Err() == nil {
			slog.Warn("Change watch delivery pending", "error", err)
		}
	})
}
