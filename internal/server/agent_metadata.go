package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
)

func (s *Server) handleAgentMetadataUpdate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.AgentMetadataUpdateRequest
	err := json.Unmarshal(raw, &req)
	var metadata map[string]any
	if err == nil {
		metadata, err = s.commands().patchAgentMetadata(ctx, req.AgentId, req.Patch, s.scopeCheckerForRequest(ctx, sink))
	}
	var failure any
	if err != nil {
		failure = err.Error()
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.metadata.update.response", map[string]any{
		"requestId": req.RequestId, "agentId": req.AgentId, "accepted": err == nil, "metadata": metadata, "error": failure,
	})
}

func (c *commandPort) patchAgentMetadata(ctx context.Context, id string, patch map[string]any, checker *scopeChecker) (map[string]any, error) {
	if patch == nil {
		return nil, errors.New("Agent metadata patch must be an object")
	}
	for key := range patch {
		if strings.TrimSpace(key) == "" || key == "__proto__" || key == "constructor" || key == "prototype" {
			return nil, errors.New("Invalid Agent metadata key")
		}
	}
	s := c.s
	defer s.beginLifecycleMutation(id)()
	rec, changed, err := s.store.UpdateAgent(id, func(rec *store.AgentRecord) bool {
		// A lifecycle or store wait can outlast the dispatch grant.
		if ctx.Err() != nil || !s.requestAccessCurrent(ctx) {
			return false
		}
		if isClientHiddenAgent(*rec) || (checker != nil && !checker.allowsAgentRecord(*rec)) {
			return false
		}
		if rec.Metadata == nil {
			rec.Metadata = make(map[string]any)
		}
		for k, v := range patch {
			if v == nil {
				delete(rec.Metadata, k)
			} else {
				rec.Metadata[k] = v
			}
		}
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		return true
	})
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, errors.New("Agent not found")
	}
	s.mu.Lock()
	if mp := s.agents[id]; mp != nil {
		// Project only the committed fields. A provider callback may already
		// have advanced the turn or permission state on this runtime.
		live := mp.mutateRecord(func(current *store.AgentRecord) {
			current.Metadata = rec.Metadata
			current.UpdatedAt = laterRFC3339(current.UpdatedAt, rec.UpdatedAt)
		})
		rec = &live
	}
	s.mu.Unlock()
	s.broadcastAgentUpdate(*rec)
	return rec.Metadata, nil
}
