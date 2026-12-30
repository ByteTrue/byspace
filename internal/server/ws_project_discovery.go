package server

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

func (s *Server) handleProjectDiscover(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ProjectDiscoverRequest]("project.discover.request", raw)
	if err != nil {
		return
	}
	session := s.requestSessionContext(ctx, sink)
	send := func(rows []ProjectSuggestion, partial, done bool) bool {
		if ctx.Err() != nil || !s.accessCurrent(session) {
			return false
		}
		return s.sendSessionMsg(ctx, sink, "project.discover.response", map[string]any{
			"requestId": req.RequestId, "suggestions": rows, "partial": partial, "done": done,
		}) == nil
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		send([]ProjectSuggestion{}, true, true)
		return
	}
	active := make([]string, 0, len(projects))
	for _, project := range projects {
		if project.ArchivedAt == nil {
			active = append(active, project.RootPath)
		}
	}
	var allows func(string) bool
	if checker := s.scopeCheckerForRequest(ctx, sink); checker != nil {
		allows = checker.allowsPath
	}
	query := NewProjectDiscovery(time.Now(), s.worktreesBaseDir(), active, allows)
	ids := s.sessionProviderIDs()
	if len(ids) == 0 {
		send([]ProjectSuggestion{}, false, true)
		return
	}

	// Limit concurrent native readers. The request owns and joins all workers.
	type batch struct {
		sessions []sdk.ImportableSession
		failed   bool
	}
	jobs := make(chan string, len(ids))
	results := make(chan batch, len(ids))
	for _, id := range ids {
		jobs <- id
	}
	close(jobs)
	var readers sync.WaitGroup
	scan, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer readers.Wait()
	defer cancel()
	for range min(len(ids), 4) {
		readers.Go(func() {
			for id := range jobs {
				if scan.Err() != nil {
					return
				}
				sessions, err := s.listNativeProviderSessions(scan, id, "", importSessionSearchScanLimit)
				results <- batch{sessions, err != nil}
			}
		})
	}
	rows := []ProjectSuggestion{}
	for remaining := len(ids); remaining > 0; remaining-- {
		select {
		case <-session.revoked:
			return
		case <-scan.Done():
			send(rows, true, true)
			return
		case result := <-results:
			query.partial = query.partial || result.failed
			rows = query.Include(scan, result.sessions)
			if !send(rows, query.partial || scan.Err() != nil, remaining == 1 || scan.Err() != nil) || scan.Err() != nil {
				return
			}
		}
	}
}
