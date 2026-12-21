// Package awake prevents the computer from idle-sleeping while agents are actively working,
// within Grace after the last agent work, or continuously when configured (ported from magpie's
// internal/awake).
package awake

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"
)

// Grace is how long after the last active agent turn ended sleep is still held off.
var Grace = 10 * time.Minute

var tick = 5 * time.Second

var hold = takeHold

// Level controls how much sleep inhibition is requested and when it applies.
type Level string

const (
	Off           Level = "off"
	AgentSystem   Level = "system"         // inhibit system idle sleep while agents work, allow display to dim/sleep
	AgentDisplay  Level = "display"        // inhibit system and display idle sleep while agents work
	AlwaysSystem  Level = "always-system"  // always inhibit system idle sleep, allow display to dim/sleep
	AlwaysDisplay Level = "always-display" // always inhibit system and display idle sleep
)

// NormalizeLevel returns a valid Level, defaulting empty/unknown values to AgentSystem.
func NormalizeLevel(raw string) Level {
	switch Level(strings.ToLower(strings.TrimSpace(raw))) {
	case Off:
		return Off
	case AgentDisplay:
		return AgentDisplay
	case AlwaysSystem:
		return AlwaysSystem
	case AlwaysDisplay:
		return AlwaysDisplay
	default:
		return AgentSystem
	}
}

// State describes whether any agent is currently working and when it last worked.
type State struct {
	Busy bool
	Last time.Time
}

func want(st State, now time.Time) bool {
	return st.Busy || (!st.Last.IsZero() && now.Sub(st.Last) < Grace)
}

func (l Level) always() bool {
	return l == AlwaysSystem || l == AlwaysDisplay
}

func (l Level) display() bool {
	return l == AgentDisplay || l == AlwaysDisplay
}

var (
	wakeMu sync.Mutex
	wakeCh = make(chan struct{}, 1)
)

// Notify wakes the Keep loop immediately when the user changes the KeepAwake setting.
func Notify() {
	select {
	case wakeCh <- struct{}{}:
	default:
	}
}

// Keep holds system sleep off according to level() while state() reports active or recent agent work.
func Keep(ctx context.Context, level func() Level, state func() State) {
	var release func()
	held := Off
	letGo := func() {
		if release != nil {
			release()
			release = nil
			held = Off
			log.Println("byspace awake: agents are idle; system sleep released")
		}
	}
	defer letGo()

	failed := false
	ticker := time.NewTicker(tick)
	defer ticker.Stop()

	step := func() {
		l := level()
		shouldHold := l != Off && (l.always() || want(state(), time.Now()))
		if shouldHold {
			if release != nil && held != l {
				release()
				release = nil
				held = Off
			}
			if release == nil {
				r, err := hold(l.display())
				if err != nil {
					if !failed {
						failed = true
						log.Printf("byspace awake: could not inhibit sleep: %v", err)
					}
				} else {
					failed = false
					release = r
					held = l
					log.Printf("byspace awake: holding %s sleep off", l)
				}
			}
		} else {
			failed = false
			letGo()
		}
	}

	step()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wakeCh:
			step()
		case <-ticker.C:
			step()
		}
	}
}
