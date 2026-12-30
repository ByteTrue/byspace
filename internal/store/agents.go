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
	ToolExecution    string                         `json:"toolExecution,omitempty"`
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
	SettledTurn        string                  `json:"settledTurn,omitempty"`
	SettledReason      string                  `json:"settledReason,omitempty"`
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
	Metadata           map[string]any          `json:"metadata,omitempty"`
	RestartAttempt     string                  `json:"restartAttempt,omitempty"`
	LastStatus         string                  `json:"lastStatus"`
	LastModeID         *string                 `json:"lastModeId,omitempty"`
	Config             *AgentConfig            `json:"config,omitempty"`
	CapabilitySnapshot *sdk.CapabilitySnapshot `json:"capabilitySnapshot,omitempty"`
	RuntimeInfo        *AgentRuntimeInfo       `json:"runtimeInfo,omitempty"`
	Usage              any                     `json:"lastUsage,omitempty"`
	Persistence        *AgentPersistenceHandle `json:"persistence,omitempty"`
	ProviderHistory    *ProviderHistory        `json:"providerHistory,omitempty"`
	Rewind             *RewindAttempt          `json:"rewind,omitempty"`
	RewindReceipts     []string                `json:"rewindReceipts,omitempty"`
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

func validAgentID(id string) bool {
	if id == "" || id == "." || id == ".." || strings.TrimSpace(id) != id {
		return false
	}
	if strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return false
	}
	return filepath.Base(id) == id && !filepath.IsAbs(id)
}

func (s *AgentStore) agentRecordPath(cwd, agentID string) string {
	return filepath.Join(s.agentsBaseDir(), ProjectDirNameFromCwd(cwd), agentID+".json")
}

// agentRecordPathsLocked lists every stored path whose filename names agentID, including legacy
// top-level records and stale copies left in a previous cwd directory.
func (s *AgentStore) agentRecordPathsLocked(agentID string) ([]string, error) {
	if !validAgentID(agentID) {
		return nil, fmt.Errorf("invalid agent id: %q", agentID)
	}
	base := s.agentsBaseDir()
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	targetName := agentID + ".json"
	var paths []string
	for _, entry := range entries {
		full := filepath.Join(base, entry.Name())
		if !entry.IsDir() {
			if entry.Name() == targetName {
				paths = append(paths, full)
			}
			continue
		}
		subEntries, err := os.ReadDir(full)
		if err != nil {
			return nil, err
		}
		for _, sub := range subEntries {
			if sub.Name() == targetName {
				paths = append(paths, filepath.Join(full, targetName))
			}
		}
	}
	return paths, nil
}

// ListAgents scans $BYSPACE_HOME/agents/**/*.json and returns all stored agent records.
func (s *AgentStore) ListAgents() ([]AgentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listAgentsLocked()
}

// ListAgentsStrict requires a complete, unambiguous inventory for ownership decisions.
func (s *AgentStore) ListAgentsStrict() ([]AgentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.scanAgentsLocked(agentScan{strict: true})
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

func normalizeAgentRecord(record AgentRecord) AgentRecord {
	if record.Labels == nil {
		record.Labels = map[string]string{}
	}
	// Records written before explicit selection used Pi. Normalize only on disk read.
	if strings.TrimSpace(record.Provider) == "" {
		record.Provider = "pi"
	}
	if record.LastStatus == "" {
		record.LastStatus = "closed"
	}
	return record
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
		if !entry.IsDir() {
			if !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			if scan.targetFile != "" && entry.Name() != scan.targetFile {
				continue
			}
			files = append(files, full)
			continue
		}
		subEntries, err := os.ReadDir(full)
		if err != nil {
			if scan.strict {
				return nil, err
			}
			continue
		}
		for _, sub := range subEntries {
			if scan.targetFile != "" {
				if sub.Name() == scan.targetFile {
					files = append(files, filepath.Join(full, sub.Name()))
				}
				continue
			}
			if sub.IsDir() || !strings.HasSuffix(sub.Name(), ".json") {
				continue
			}
			files = append(files, filepath.Join(full, sub.Name()))
		}
	}

	type scannedAgent struct {
		path string
		rec  AgentRecord
	}
	selected := make(map[string]int)
	var records []scannedAgent
	for _, f := range files {
		var rec AgentRecord
		readErr := home.ReadJSONFile(f, &rec)
		expectedID := strings.TrimSuffix(filepath.Base(f), ".json")
		if readErr == nil && rec.ID == "" {
			readErr = fmt.Errorf("missing agent ID")
		} else if readErr == nil && rec.ID != expectedID {
			readErr = fmt.Errorf("stored agent ID %q does not match filename", rec.ID)
		}
		if readErr != nil {
			if scan.strict || filepath.Base(f) == scan.targetFile {
				return nil, fmt.Errorf("decode agent record %s: %w", f, readErr)
			}
			continue
		}
		rec = normalizeAgentRecord(rec)
		if index, exists := selected[rec.ID]; exists {
			if scan.strict {
				return nil, fmt.Errorf("duplicate agent record %s: %s and %s", rec.ID, records[index].path, f)
			}
			old := records[index]
			if preferScannedAgent(base, old.path, old.rec, f, rec) {
				records[index] = scannedAgent{path: f, rec: rec}
			}
			continue
		}
		selected[rec.ID] = len(records)
		records = append(records, scannedAgent{path: f, rec: rec})
	}

	out := make([]AgentRecord, 0, len(records))
	for _, item := range records {
		out = append(out, item.rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out, nil
}

func preferScannedAgent(base, oldPath string, oldRec AgentRecord, newPath string, newRec AgentRecord) bool {
	if newRec.UpdatedAt != oldRec.UpdatedAt {
		return newRec.UpdatedAt > oldRec.UpdatedAt
	}
	oldCanonical := filepath.Join(base, ProjectDirNameFromCwd(oldRec.Cwd), oldRec.ID+".json")
	newCanonical := filepath.Join(base, ProjectDirNameFromCwd(newRec.Cwd), newRec.ID+".json")
	oldIsCanonical := oldPath == oldCanonical
	newIsCanonical := newPath == newCanonical
	if oldIsCanonical != newIsCanonical {
		return newIsCanonical
	}
	return newPath < oldPath
}

// GetAgent returns a single persisted agent record by ID, or nil if not found.
func (s *AgentStore) GetAgent(agentID string) (*AgentRecord, error) {
	if !validAgentID(agentID) {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, err := s.scanAgentsLocked(agentScan{targetFile: agentID + ".json"})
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
	if !validAgentID(record.ID) {
		return fmt.Errorf("invalid agent id: %q", record.ID)
	}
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
	return s.upsertUniqueAgentLocked(record)
}

func (s *AgentStore) upsertUniqueAgentLocked(record AgentRecord) error {
	txn := newFileTxn(s.storeCore)
	if err := s.writeUniqueAgentLocked(txn, record); err != nil {
		return txn.rollback(err)
	}
	return nil
}

func (s *AgentStore) writeUniqueAgentLocked(txn *fileTxn, record AgentRecord) error {
	if !validAgentID(record.ID) {
		return fmt.Errorf("invalid agent id: %q", record.ID)
	}
	record = normalizeAgentRecord(record)
	target := s.agentRecordPath(record.Cwd, record.ID)
	paths, err := s.agentRecordPathsLocked(record.ID)
	if err != nil {
		return err
	}
	if err := txn.writeJSON(target, record, 0o600); err != nil {
		return err
	}
	for _, path := range paths {
		if path == target {
			continue
		}
		if err := txn.remove(path); err != nil {
			return err
		}
	}
	return nil
}

func (s *AgentStore) upsertAgentLocked(record AgentRecord) error {
	if !validAgentID(record.ID) {
		return fmt.Errorf("invalid agent id: %q", record.ID)
	}
	record = normalizeAgentRecord(record)
	return s.writeJSONValue(s.agentRecordPath(record.Cwd, record.ID), record, 0o600)
}

// UpdateAgent atomically reads, mutates, and persists one agent record under the store mutex.
// When mutate returns false, nothing is written and updated is false.
// Callers must not invoke other Store methods inside mutate because s.mu is held.
func (s *AgentStore) UpdateAgent(agentID string, mutate func(rec *AgentRecord) bool) (*AgentRecord, bool, error) {
	if !validAgentID(agentID) {
		return nil, false, fmt.Errorf("invalid agent id: %q", agentID)
	}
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
			if rec.ID != agentID {
				return nil, false, fmt.Errorf("agent id changed from %q to %q", agentID, rec.ID)
			}
			if err := s.upsertUniqueAgentLocked(rec); err != nil {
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
	if !validAgentID(agentID) {
		return fmt.Errorf("invalid agent id: %q", agentID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	paths, err := s.agentRecordPathsLocked(agentID)
	if err != nil {
		return err
	}
	txn := newFileTxn(s.storeCore)
	for _, path := range paths {
		if err := txn.remove(path); err != nil {
			return txn.rollback(err)
		}
	}
	if err := txn.remove(s.inputsPath(agentID)); err != nil {
		return txn.rollback(err)
	}
	if err := txn.remove(s.deliveryPath(agentID)); err != nil {
		return txn.rollback(err)
	}
	if err := txn.removeTree(s.deliveryDir(agentID)); err != nil {
		return txn.rollback(err)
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
	name := strings.Join(parts, "-")
	if name == "." || name == ".." {
		return "root"
	}
	return name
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
	if !validAgentID(agentID) {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.scanAgentsLocked(agentScan{targetFile: agentID + ".json"})
	if err != nil {
		return nil, err
	}
	var record *AgentRecord
	for i := range list {
		if list[i].ID == agentID {
			record = &list[i]
			break
		}
	}
	if record == nil || record.ArchivedAt == nil {
		return nil, nil
	}
	updated := unarchivedAgent(*record)
	if err := s.upsertUniqueAgentLocked(updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

func unarchivedAgent(record AgentRecord) AgentRecord {
	updated := record.Clone()
	updated.ArchivedAt = nil
	updated.LastStatus = "idle"
	updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return updated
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
