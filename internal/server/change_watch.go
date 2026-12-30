package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
	"github.com/ByteTrue/byspace/internal/workspace/projectkey"
)

var errChangeUnavailable = errors.New("Change request unavailable")

func (s *Server) handleSetChangeWatch(ctx context.Context, sink frameSink, raw json.RawMessage) {
	const kind = "agent.change_watch.set.request"
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.SetChangeWatchRequest](kind, raw)
	rec := s.queueRequestTarget(ctx, sink, kind, raw, req.AgentId, err)
	if rec == nil {
		return
	}
	err = s.setChangeWatch(ctx, sink, *rec, req.Number, req.Enabled)
	_ = s.sendSessionMsg(ctx, sink, "agent.change_watch.set.response", map[string]any{"requestId": req.RequestId, "agentId": rec.ID, "error": errorText(err)})
}

// Resolve from the Agent's checkout; never take a host, repo or path from the client.
func changeTarget(ctx context.Context, cwd string, number int) (string, error) {
	if cwd == "" || number <= 0 {
		return "", errChangeUnavailable
	}
	origin := workspace.OriginRemoteURL(ctx, cwd)
	repo, ok := projectkey.ParseRemote(origin)
	if !ok || len(repo.Host)+len(repo.Path) > 350 || !strings.Contains(repo.Path, "/") ||
		strings.ContainsAny(repo.Path, "?#%\\") || strings.ContainsAny(repo.Host, "?#@<>\r\n") {
		return "", errChangeUnavailable
	}
	host := repo.Host
	if projectkey.IsGitHubHost(host) {
		host = "github.com"
	}
	if repo.Port != "" && repo.Transport != "ssh" {
		host += ":" + repo.Port
	}
	segment := "pull"
	switch workspace.ForgeForRemote(origin) {
	case "gitlab":
		segment = "-/merge_requests"
	case "gitea":
		segment = "pulls"
	}
	return fmt.Sprintf("https://%s/%s/%s/%d", host, repo.Path, segment, number), nil
}

type changeWatches struct {
	poll     sync.Mutex
	mu       sync.Mutex
	starting sync.Mutex
}

type changeGroup struct {
	Generation string
	Due        time.Time
	Number     int
	Baseline   workspace.ChangeObservation
	Owners     map[string]*changeOwner
}

type changeOwner struct {
	ID, Text string
	Sender   queueSender
}

type changeGroups map[string]*changeGroup

// Load a fresh transaction under the watch lock. Failed writes leave the last
// durable baseline and pending recipients untouched.
func (s *Server) updateWatches(fn func(changeGroups) (bool, error)) error {
	w := &s.changeWatches
	w.mu.Lock()
	defer w.mu.Unlock()
	path := filepath.Join(s.homeDir, "change-watches.json")
	groups := changeGroups{}
	if err := home.ReadJSONFile(path, &groups); err != nil && !os.IsNotExist(err) {
		return errors.New("Cannot read change watches")
	}
	if groups == nil {
		return errors.New("Invalid change watches")
	}
	for _, g := range groups {
		if g == nil || g.Owners == nil || g.Number <= 0 || g.Generation == "" {
			return errors.New("Invalid change watch")
		}
		for _, o := range g.Owners {
			if o == nil {
				return errors.New("Invalid change watch owner")
			}
		}
	}
	changed, err := fn(groups)
	if err != nil {
		return err
	}
	if changed && home.WriteJSONFile(path, groups, 0600) != nil {
		return errors.New("Cannot save change watches")
	}
	return nil
}

func (s *Server) setChangeWatch(ctx context.Context, sink frameSink, rec store.AgentRecord, number int, enabled bool) error {
	target, err := changeTarget(ctx, rec.Cwd, number)
	if err != nil {
		return err
	}
	session := s.requestSessionContext(ctx, sink)
	sender, err := s.queueSender(session, s.clientSessionID(sink), rec)
	if err != nil {
		return err
	}
	_, err = s.commitChangeWatch(ctx, rec, target, number, enabled, sender, func() bool { return s.accessCurrent(session) })
	return err
}

type changeRegistration struct {
	removed, cached bool
	baseline        workspace.ChangeObservation
}

func (s *Server) commitChangeWatch(ctx context.Context, rec store.AgentRecord, target string, number int, enabled bool, sender queueSender, current func() bool) (changeRegistration, error) {
	var result changeRegistration
	// Serialize registration with stop so a slow initial read cannot resurrect a withdrawn watch.
	s.changeWatches.starting.Lock()
	defer s.changeWatches.starting.Unlock()
	if ctx.Err() != nil || !current() {
		return result, errChangeUnavailable
	}
	missing := errors.New("Missing watch baseline")
	var initial *changeGroup
	attach := func(groups changeGroups) (bool, error) {
		group := groups[target]
		if group == nil {
			group = initial
		}
		if group == nil {
			if !enabled {
				return false, nil
			}
			return false, missing
		}
		owner := group.Owners[rec.ID]
		if !current() || ctx.Err() != nil {
			return false, errChangeUnavailable
		}
		if owner != nil && (owner.Sender.AccountID != sender.AccountID || owner.Sender.WatchAgentCreated != sender.WatchAgentCreated) {
			return false, errChangeUnavailable
		}
		if !enabled {
			result.removed = owner != nil
			delete(group.Owners, rec.ID)
			if len(group.Owners) == 0 {
				delete(groups, target)
			}
			return owner != nil, nil
		}
		if !s.queueSenderAllowed(sender, &rec) || group.Baseline.State != "open" {
			return false, errChangeUnavailable
		}
		result.baseline = group.Baseline
		result.cached = group != initial
		if owner != nil {
			return false, nil
		}
		group.Owners[rec.ID] = &changeOwner{Sender: sender}
		groups[target] = group
		return true, nil
	}
	err := s.updateWatches(attach)
	if err != missing {
		return result, err
	}
	baseline, err := workspace.ObserveChange(ctx, rec.Cwd, target, number)
	if err != nil {
		return result, errChangeUnavailable
	}
	if actual, e := changeTarget(ctx, rec.Cwd, number); e != nil || actual != target {
		return result, errChangeUnavailable
	}
	initial = &changeGroup{Generation: newMessageID(), Number: number, Baseline: baseline, Owners: map[string]*changeOwner{}}
	err = s.updateWatches(attach)
	return result, err
}

// Persist narrowing before the connection goes away. A restart cannot consult
// a discarded live session to learn that it lost this workspace.
func (s *Server) restrictChangeWatches(sessionIDs []string, checker *scopeChecker) error {
	return s.updateWatches(func(groups changeGroups) (bool, error) {
		changed := false
		for target, g := range groups {
			for id, o := range g.Owners {
				if slices.Contains(sessionIDs, o.Sender.SessionID) && !checker.allowsAgent(id) {
					delete(g.Owners, id)
					changed = true
				}
			}
			if len(g.Owners) == 0 {
				delete(groups, target)
			}
		}
		return changed, nil
	})
}
