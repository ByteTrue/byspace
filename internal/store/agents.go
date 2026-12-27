package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/home"
)

// AgentStore owns persisted agent records, inputs, delivery receipts, Chief inbox state and
// archive coordination.
type AgentStore struct {
	*storeCore
	store *Store
}

// AgentRuntimeInfo mirrors runtimeInfo in StoredAgentRecord.
type AgentRuntimeInfo struct {
	Provider         string         `json:"provider"`
	SessionID        *string        `json:"sessionId"`
	Model            *string        `json:"model,omitempty"`
	ThinkingOptionID *string        `json:"thinkingOptionId,omitempty"`
	ModeID           *string        `json:"modeId,omitempty"`
	Extra            map[string]any `json:"extra,omitempty"`
}

// AgentPersistenceHandle mirrors persistence in StoredAgentRecord.
type AgentPersistenceHandle struct {
	Provider     string         `json:"provider"`
	SessionID    string         `json:"sessionId"`
	NativeHandle any            `json:"nativeHandle,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

// AgentConfig mirrors SerializableAgentConfig in StoredAgentRecord.
type AgentConfig struct {
	ModeID           *string                        `json:"modeId,omitempty"`
	Model            *string                        `json:"model,omitempty"`
	ThinkingOptionID *string                        `json:"thinkingOptionId,omitempty"`
	FeatureValues    map[string]any                 `json:"featureValues,omitempty"`
	ProviderOptions  map[string]any                 `json:"providerOptions,omitempty"`
	SystemPrompt     *string                        `json:"systemPrompt,omitempty"`
	MCPServers       map[string]sdk.MCPServerConfig `json:"mcpServers,omitempty"`
	// Env is the per-agent environment the wire has always carried. It rides on top of the daemon's
	// own, with the BySpace identity variables applied last so an agent cannot rename itself.
	Env map[string]string `json:"env,omitempty"`
}

const ParentAgentIDLabel = "byspace.parent-agent-id"
const OpenAgentTabLabelPrefix = "byspace.open-agent-tab."

func (r *AgentRecord) Detach() {
	r.ParentAgentID = nil
	r.ChiefReviewKey = nil
	r.ChiefAdoptionID = ""
	delete(r.Labels, agentlabels.ChiefFollowAgentIDLabel)
	for label := range r.Labels {
		if label == ParentAgentIDLabel || strings.HasPrefix(label, OpenAgentTabLabelPrefix) {
			delete(r.Labels, label)
		}
	}
}

// AgentRecord is the persisted agent shape documented in docs/data-model.md.
type AgentRecord struct {
	ID                 string                  `json:"id"`
	Provider           string                  `json:"provider"`
	Cwd                string                  `json:"cwd"`
	WorkspaceID        string                  `json:"workspaceId,omitempty"`
	ParentAgentID      *string                 `json:"parentAgentId,omitempty"`
	ChiefReviewKey     *string                 `json:"chiefReviewKey,omitempty"` // empty means Web only
	ChiefAdoptionID    string                  `json:"chiefAdoptionId,omitempty"`
	CreatedAt          string                  `json:"createdAt"`
	UpdatedAt          string                  `json:"updatedAt"`
	LastActivityAt     string                  `json:"lastActivityAt,omitempty"`
	LastUserMessageAt  *string                 `json:"lastUserMessageAt,omitempty"`
	Title              *string                 `json:"title"`
	ManualTitleSet     bool                    `json:"manualTitleSet,omitempty"`
	AutoTitleApplied   bool                    `json:"autoTitleApplied,omitempty"`
	Labels             map[string]string       `json:"labels"`
	LastStatus         string                  `json:"lastStatus"`
	LastModeID         *string                 `json:"lastModeId,omitempty"`
	Config             *AgentConfig            `json:"config,omitempty"`
	CapabilitySnapshot *sdk.CapabilitySnapshot `json:"capabilitySnapshot,omitempty"`
	RuntimeInfo        *AgentRuntimeInfo       `json:"runtimeInfo,omitempty"`
	Usage              any                     `json:"lastUsage,omitempty"`
	Persistence        *AgentPersistenceHandle `json:"persistence,omitempty"`
	ProviderHistory    *ProviderHistory        `json:"providerHistory,omitempty"`
	LastError          *string                 `json:"lastError,omitempty"`
	RequiresAttention  bool                    `json:"requiresAttention,omitempty"`
	AttentionReason    *string                 `json:"attentionReason,omitempty"`
	AttentionTimestamp *string                 `json:"attentionTimestamp,omitempty"`
	Internal           bool                    `json:"internal,omitempty"`
	ArchivedAt         *string                 `json:"archivedAt,omitempty"`
	Background         bool                    `json:"background,omitempty"`
}

func (s *AgentStore) agentsBaseDir() string {
	return filepath.Join(s.homeDir, "agents")
}

// ListAgents scans $BYSPACE_HOME/agents/**/*.json and returns all stored agent records.
func (s *AgentStore) ListAgents() ([]AgentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listAgentsLocked()
}

func (s *AgentStore) listAgentsLocked() ([]AgentRecord, error) {
	return s.scanAgentsLocked(agentScan{})
}

// A listing can skip broken records. Targeted writes must surface a read failure
// at their own record. A cascade also needs to know it found every child.
type agentScan struct {
	targetFile string
	strict     bool
}

func (s *AgentStore) scanAgentsLocked(scan agentScan) ([]AgentRecord, error) {
	base := s.agentsBaseDir()
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return []AgentRecord{}, nil
		}
		return nil, err
	}

	var files []string
	for _, entry := range entries {
		full := filepath.Join(base, entry.Name())
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			files = append(files, full)
			continue
		}
		if entry.IsDir() {
			subEntries, err := os.ReadDir(full)
			if err != nil {
				if scan.strict {
					return nil, err
				}
				continue
			}
			for _, sub := range subEntries {
				if sub.Name() == scan.targetFile || (!sub.IsDir() && strings.HasSuffix(sub.Name(), ".json")) {
					files = append(files, filepath.Join(full, sub.Name()))
				}
			}
		}
	}

	out := make([]AgentRecord, 0, len(files))
	for _, f := range files {
		var rec AgentRecord
		readErr := home.ReadJSONFile(f, &rec)
		if readErr != nil || rec.ID == "" {
			if scan.strict || filepath.Base(f) == scan.targetFile {
				if readErr == nil {
					return nil, fmt.Errorf("decode agent record %s: missing agent ID", f)
				}
				return nil, fmt.Errorf("decode agent record %s: %w", f, readErr)
			}
			continue
		}
		if rec.Labels == nil {
			rec.Labels = map[string]string{}
		}
		// Records written before explicit selection used Pi. Normalize only on disk read.
		if strings.TrimSpace(rec.Provider) == "" {
			rec.Provider = "pi"
		}
		if rec.LastStatus == "" {
			rec.LastStatus = "closed"
		}
		out = append(out, rec)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out, nil
}

// GetAgent returns a single persisted agent record by ID, or nil if not found.
func (s *AgentStore) GetAgent(agentID string) (*AgentRecord, error) {
	list, err := s.ListAgents()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == agentID {
			return &list[i], nil
		}
	}
	return nil, nil
}

// UpsertAgent writes an agent record to $BYSPACE_HOME/agents/{project-dir}/{agentId}.json atomically.
func (s *AgentStore) UpsertAgent(record AgentRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if adoption, detached := s.detached[record.ID]; detached {
		record = record.Clone()
		record.Detach()
		if adoption.id != "" {
			record.ChiefReviewKey = adoption.reviewKey
			record.ChiefAdoptionID = adoption.adoptionID
			if record.Labels == nil {
				record.Labels = make(map[string]string)
			}
			record.Labels[agentlabels.ChiefFollowAgentIDLabel] = adoption.id
		}
	}
	return s.upsertAgentLocked(record)
}

func (s *AgentStore) upsertAgentLocked(record AgentRecord) error {
	if record.Labels == nil {
		record.Labels = map[string]string{}
	}
	if record.LastStatus == "" {
		record.LastStatus = "closed"
	}
	dirName := ProjectDirNameFromCwd(record.Cwd)
	target := filepath.Join(s.agentsBaseDir(), dirName, record.ID+".json")
	return home.WriteJSONFile(target, record, 0o600)
}

// UpdateAgent atomically reads, mutates, and persists one agent record under the store mutex.
// When mutate returns false, nothing is written and updated is false.
// Callers must not invoke other Store methods inside mutate because s.mu is held.
func (s *AgentStore) UpdateAgent(agentID string, mutate func(rec *AgentRecord) bool) (*AgentRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.scanAgentsLocked(agentScan{targetFile: agentID + ".json"})
	if err != nil {
		return nil, false, err
	}
	for i := range list {
		if list[i].ID == agentID {
			rec := list[i]
			previousAdoption := rec.ChiefAdoptionID
			wasFollowed := rec.ParentAgentID != nil || rec.Labels[ParentAgentIDLabel] != "" || rec.Labels[agentlabels.ChiefFollowAgentIDLabel] != ""
			if !mutate(&rec) {
				return &rec, false, nil
			}
			if err := s.upsertAgentLocked(rec); err != nil {
				return nil, false, err
			}
			chiefID := rec.Labels[agentlabels.ChiefFollowAgentIDLabel]
			_, detached := s.detached[rec.ID]
			justDetached := wasFollowed && rec.ParentAgentID == nil && rec.Labels[ParentAgentIDLabel] == "" && chiefID == ""
			if detached || justDetached {
				if s.detached == nil {
					s.detached = make(map[string]chiefAdoption)
				}
				s.detached[rec.ID] = chiefAdoption{id: chiefID, reviewKey: cloneStringPtr(rec.ChiefReviewKey), adoptionID: rec.ChiefAdoptionID}
			}
			// A claim or result validated against the previous association must recheck before commit.
			if previousAdoption != rec.ChiefAdoptionID || justDetached {
				s.inboxRevision++
			}
			return &rec, true, nil
		}
	}
	return nil, false, nil
}

// DeleteAgent removes an agent record from $BYSPACE_HOME/agents/**/*.json.
func (s *AgentStore) DeleteAgent(agentID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.inputsPath(agentID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.RemoveAll(s.deliveryDir(agentID)); err != nil {
		return err
	}
	if err := os.Remove(s.deliveryPath(agentID)); err != nil && !os.IsNotExist(err) {
		return err
	}

	base := s.agentsBaseDir()
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			// Windows can report a regular file at agents/ as missing when it is read as a directory.
			if _, statErr := os.Stat(base); os.IsNotExist(statErr) {
				return nil
			}
		}
		return err
	}
	targetName := agentID + ".json"
	for _, entry := range entries {
		full := filepath.Join(base, entry.Name())
		if !entry.IsDir() && entry.Name() == targetName {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		if entry.IsDir() {
			if err := os.Remove(filepath.Join(full, targetName)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// ProjectDirNameFromCwd maps an agent cwd to the directory under agents/ that holds its record.
func ProjectDirNameFromCwd(cwd string) string {
	trimmed := strings.TrimRight(cwd, `/\`)
	if trimmed == "" {
		return "root"
	}
	var parts []string
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '/' || r == '\\' || r == ':'
	}) {
		if seg != "" {
			parts = append(parts, seg)
		}
	}
	if len(parts) == 0 {
		return "root"
	}
	return strings.Join(parts, "-")
}

// UnarchiveAgent clears an agent's archive marker.
//
// Returns the updated record, or nil when the agent is missing or was not archived. Ported from
// unarchiveSnapshot: sending a message to an archived agent brings it back, because the archive is a
// tidy-up rather than a tombstone.
//
// The status is reset to idle: an archived agent was normalized to idle on the way in (see
// BuildArchivedAgentRecord), and leaving a stale "closed" would make the sidebar show a dead agent
// until the first turn completed.
func (s *AgentStore) UnarchiveAgent(agentID string) (*AgentRecord, error) {
	// The public accessors rather than lock-held variants: they take the lock themselves, and a
	// *Locked variant called from here would deadlock on a non-reentrant mutex.
	record, err := s.GetAgent(agentID)
	if err != nil {
		return nil, err
	}
	if record == nil || record.ArchivedAt == nil {
		return nil, nil
	}
	updated := *record
	updated.ArchivedAt = nil
	updated.LastStatus = "idle"
	updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.UpsertAgent(updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// ListByProviderSession finds agents sharing a provider session handle.
//
// Ported from agent-storage's listByProviderSession. A provider session file can back more than one
// agent record — a fork, or a resume that created a second record — and importing a session has to know
// about all of them or it will offer a session that is already in use.
func (s *AgentStore) ListByProviderSession(provider, sessionID string) ([]AgentRecord, error) {
	agents, err := s.ListAgents()
	if err != nil {
		return nil, err
	}
	trimmedProvider := strings.TrimSpace(provider)
	trimmedSession := strings.TrimSpace(sessionID)
	out := make([]AgentRecord, 0, 1)
	for _, agent := range agents {
		if agent.Persistence == nil {
			continue
		}
		if trimmedProvider != "" && agent.Persistence.Provider != trimmedProvider {
			continue
		}
		handle := strings.TrimSpace(agent.Persistence.SessionID)
		if handle == trimmedSession || fmt.Sprint(agent.Persistence.NativeHandle) == trimmedSession {
			out = append(out, agent)
		}
	}
	return out, nil
}

// ListByWorkspace finds the agents in a workspace.
func (s *AgentStore) ListByWorkspace(workspaceID string) ([]AgentRecord, error) {
	agents, err := s.ListAgents()
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(workspaceID)
	out := make([]AgentRecord, 0, 4)
	for _, agent := range agents {
		if agent.WorkspaceID == trimmed {
			out = append(out, agent)
		}
	}
	return out, nil
}
