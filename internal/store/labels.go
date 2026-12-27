package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
)

// LabelStore owns the shared label catalog and workspace label assignments.
type LabelStore struct {
	*storeCore
	store                *Store
	writeLabelFile       func(string, []byte, os.FileMode) error
	pendingLabelRollback *labelRollback
}

// LabelDefinition represents a persisted workspace label in $BYSPACE_HOME/projects/labels.json.
type LabelDefinition struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

// ListLabels returns all persisted workspace label definitions.
func (s *LabelStore) ListLabels() ([]LabelDefinition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	catalog, err := s.loadLabelCatalogLocked()
	return catalog.Labels, err
}

// LabelError is a label request the daemon refuses: Code is what the client shows a message for
// (`rpc_error.code`), the same codes as Node's WorkspaceLabelError.
type LabelError struct {
	Code    string
	Message string
}

func (e *LabelError) Error() string { return e.Message }

// NormalizeLabelName collapses whitespace runs and trims, as the protocol's
// normalizeWorkspaceLabelName.
func NormalizeLabelName(name string) string {
	return strings.Join(strings.Fields(name), " ")
}

// LabelKey is a label's identity: names that differ only in case or spacing are the same label
// (the protocol's workspaceLabelKey). Matching by exact name let "Urgent" and "urgent" become two
// labels, and a rename or delete miss the assignments spelled the other way.
func LabelKey(name string) string {
	return strings.ToLower(NormalizeLabelName(name))
}

// Mirrors WORKSPACE_LABEL_COLORS in web/src/protocol/workspace-labels.ts.
func validLabelColor(color string) bool {
	switch color {
	case "violet", "sky", "emerald", "orange", "pink", "indigo", "teal", "red", "amber", "blue":
		return true
	}
	return false
}

func requireLabelName(raw string) (string, error) {
	name := NormalizeLabelName(raw)
	if name == "" {
		return "", &LabelError{Code: "label_name_empty", Message: "Label name cannot be empty"}
	}
	return name, nil
}

// LabelAssignmentResult is what one assignment changed. Workspace is the rewritten record, nil
// when the workspace already had that assignment.
type LabelAssignmentResult struct {
	Revision        LabelRevision
	Label           LabelDefinition
	WorkspaceLabels []string
	CatalogChanged  bool
	Workspace       *WorkspaceRecord
}

// SetWorkspaceLabelAssignment assigns or removes a label on one workspace. Assigning a label the
// catalog does not have creates it (the picker's "create" page commits this way); an existing
// label keeps its catalog name and colour. Ported from Node's WorkspaceLabelService.setAssignment.
func (s *LabelStore) SetWorkspaceLabelAssignment(workspaceID string, lbl LabelDefinition, assigned bool) (LabelAssignmentResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name, err := requireLabelName(lbl.Name)
	if err != nil {
		return LabelAssignmentResult{}, err
	}
	// A pending rollback must finish before we read any assignments.
	catalog, err := s.loadLabelCatalogLocked()
	if err != nil {
		return LabelAssignmentResult{}, err
	}
	workspaces, err := readJSONArray[WorkspaceRecord](s.store.ProjectStore.workspacesPath())
	if err != nil {
		return LabelAssignmentResult{}, err
	}
	index := -1
	for i := range workspaces {
		if workspaces[i].WorkspaceID == workspaceID {
			index = i
			break
		}
	}
	if index == -1 || (workspaces[index].ArchivedAt != nil && *workspaces[index].ArchivedAt != "") {
		return LabelAssignmentResult{}, &LabelError{Code: "workspace_not_found", Message: "Workspace not found"}
	}

	key := LabelKey(name)
	definition := LabelDefinition{Name: name, Color: lbl.Color}
	existing := false
	for _, label := range catalog.Labels {
		if LabelKey(label.Name) == key {
			definition = label
			existing = true
			break
		}
	}
	next, workspaceChanged := updateAssignmentLabels(workspaces[index].Labels, key, definition.Name, assigned)
	result := LabelAssignmentResult{Label: definition, WorkspaceLabels: next}
	if result.WorkspaceLabels == nil {
		result.WorkspaceLabels = []string{}
	}
	var changedCatalog *LabelCatalog
	if !existing && assigned {
		if !validLabelColor(definition.Color) {
			return LabelAssignmentResult{}, &LabelError{Code: "invalid_request", Message: "Invalid label color"}
		}
		catalog.Labels = append(catalog.Labels, definition)
		changedCatalog = &catalog
		result.CatalogChanged = true
	}
	if workspaceChanged {
		if len(next) == 0 {
			next = nil
		}
		workspaces[index].Labels = next
		workspaces[index].UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		result.Workspace = &workspaces[index]
	} else {
		workspaces = nil
	}
	result.Revision, err = s.commitLabelsLocked(changedCatalog, workspaces)
	if err != nil {
		return LabelAssignmentResult{}, err
	}
	return result, nil
}

// updateAssignmentLabels adds or removes the label with `key`; changed is false when the
// workspace already had (or already lacked) it.
func updateAssignmentLabels(current []string, key, displayName string, assigned bool) ([]string, bool) {
	assignedIndex := -1
	for i, label := range current {
		if LabelKey(label) == key {
			assignedIndex = i
			break
		}
	}
	if assigned {
		if assignedIndex != -1 {
			return current, false
		}
		return append(append([]string{}, current...), displayName), true
	}
	if assignedIndex == -1 {
		return current, false
	}
	next := make([]string, 0, len(current)-1)
	next = append(next, current[:assignedIndex]...)
	return append(next, current[assignedIndex+1:]...), true
}

// rewriteLabelAssignments renames (to != "") or removes (to == "") the label with fromKey on every
// workspace that carries it, and returns the rewritten records.
func rewriteLabelAssignments(workspaces []WorkspaceRecord, fromKey, to string) []WorkspaceRecord {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var changed []WorkspaceRecord
	for i := range workspaces {
		labels := workspaces[i].Labels
		has := false
		for _, label := range labels {
			if LabelKey(label) == fromKey {
				has = true
				break
			}
		}
		if !has {
			continue
		}
		next := make([]string, 0, len(labels))
		for _, label := range labels {
			if LabelKey(label) != fromKey {
				next = append(next, label)
			} else if to != "" {
				next = append(next, to)
			}
		}
		if len(next) == 0 {
			next = nil
		}
		workspaces[i].Labels = next
		workspaces[i].UpdatedAt = now
		changed = append(changed, workspaces[i])
	}
	return changed
}

// LabelUpdateResult is what an edit changed. PreviousName is set when the name changed; Workspaces
// are the records whose assignments the rename rewrote.
type LabelUpdateResult struct {
	Revision     LabelRevision
	Label        LabelDefinition
	PreviousName string
	Changed      bool
	Workspaces   []WorkspaceRecord
}

// UpdateLabel renames and/or recolours a label; a nil field is left alone. Renaming onto another
// label's name is refused rather than merged (a case-only edit of the same label passes), and a
// recolour does not touch any workspace. Ported from Node's WorkspaceLabelService.update.
func (s *LabelStore) UpdateLabel(name string, newName, color *string) (LabelUpdateResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	fromName, err := requireLabelName(name)
	if err != nil {
		return LabelUpdateResult{}, err
	}
	fromKey := LabelKey(fromName)
	var target *string
	if newName != nil {
		normalized, err := requireLabelName(*newName)
		if err != nil {
			return LabelUpdateResult{}, err
		}
		target = &normalized
	}

	catalog, err := s.loadLabelCatalogLocked()
	if err != nil {
		return LabelUpdateResult{}, err
	}
	index := -1
	for i := range catalog.Labels {
		if LabelKey(catalog.Labels[i].Name) == fromKey {
			index = i
			break
		}
	}
	if index == -1 {
		return LabelUpdateResult{}, &LabelError{Code: "label_not_found", Message: "Label not found"}
	}
	existing := catalog.Labels[index]
	if target != nil && LabelKey(*target) != fromKey {
		toKey := LabelKey(*target)
		for _, label := range catalog.Labels {
			if LabelKey(label.Name) == toKey {
				return LabelUpdateResult{}, &LabelError{Code: "label_name_taken", Message: "A label with that name already exists"}
			}
		}
	}
	nameChanged := target != nil && *target != existing.Name
	if color != nil && !validLabelColor(*color) {
		return LabelUpdateResult{}, &LabelError{Code: "invalid_request", Message: "Invalid label color"}
	}
	colorChanged := color != nil && *color != existing.Color
	if !nameChanged && !colorChanged {
		return LabelUpdateResult{Label: existing}, nil
	}
	label := existing
	if nameChanged {
		label.Name = *target
	}
	if color != nil {
		label.Color = *color
	}

	result := LabelUpdateResult{Label: label, Changed: true}
	// Workspaces store names, so only a rename rewrites assignments; a recolour is catalog-only.
	var workspaces []WorkspaceRecord
	if nameChanged {
		result.PreviousName = existing.Name
		workspaces, err = readJSONArray[WorkspaceRecord](s.store.ProjectStore.workspacesPath())
		if err != nil {
			return LabelUpdateResult{}, err
		}
		result.Workspaces = rewriteLabelAssignments(workspaces, fromKey, label.Name)
		if len(result.Workspaces) == 0 {
			workspaces = nil
		}
	}
	catalog.Labels[index] = label
	result.Revision, err = s.commitLabelsLocked(&catalog, workspaces)
	if err != nil {
		return LabelUpdateResult{}, err
	}
	return result, nil
}

// InspectLabelUsage counts the workspaces that carry the label, for the delete confirmation.
func (s *LabelStore) InspectLabelUsage(name string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normalized, err := requireLabelName(name)
	if err != nil {
		return 0, err
	}
	if _, err := s.loadLabelCatalogLocked(); err != nil {
		return 0, err
	}
	key := LabelKey(normalized)
	workspaces, err := readJSONArray[WorkspaceRecord](s.store.ProjectStore.workspacesPath())
	if err != nil {
		return 0, err
	}
	count := 0
	for _, w := range workspaces {
		for _, label := range w.Labels {
			if LabelKey(label) == key {
				count++
				break
			}
		}
	}
	return count, nil
}

// LabelDeleteResult is what a delete changed: DeletedName is the catalog's name for the label ("" when
// there was none to delete), Workspaces the records it was removed from.
type LabelDeleteResult struct {
	Revision    LabelRevision
	DeletedName string
	Workspaces  []WorkspaceRecord
}

// DeleteLabel removes a label from the catalog and from every workspace that carries it. A label the
// catalog does not have deletes nothing. Ported from Node's WorkspaceLabelService.delete.
func (s *LabelStore) DeleteLabel(name string) (LabelDeleteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normalized, err := requireLabelName(name)
	if err != nil {
		return LabelDeleteResult{}, err
	}
	key := LabelKey(normalized)
	catalog, err := s.loadLabelCatalogLocked()
	if err != nil {
		return LabelDeleteResult{}, err
	}
	index := -1
	for i := range catalog.Labels {
		if LabelKey(catalog.Labels[i].Name) == key {
			index = i
			break
		}
	}
	if index == -1 {
		return LabelDeleteResult{}, nil
	}
	result := LabelDeleteResult{DeletedName: catalog.Labels[index].Name}
	workspaces, err := readJSONArray[WorkspaceRecord](s.store.ProjectStore.workspacesPath())
	if err != nil {
		return LabelDeleteResult{}, err
	}
	result.Workspaces = rewriteLabelAssignments(workspaces, key, "")
	if len(result.Workspaces) == 0 {
		workspaces = nil
	}
	catalog.Labels = append(catalog.Labels[:index:index], catalog.Labels[index+1:]...)
	result.Revision, err = s.commitLabelsLocked(&catalog, workspaces)
	if err != nil {
		return LabelDeleteResult{}, err
	}
	return result, nil
}

// LabelCatalog is the persisted label set plus the monotonic counters the client replica
// needs. The app's host-replica applies `workspace.label.update` frames only when
// `update.seq === cursor.afterSeq + 1` within the same generation, so both numbers have to
// advance for every catalog mutation.
type LabelCatalog struct {
	Generation string            `json:"generation"`
	HeadSeq    int               `json:"headSeq"`
	Labels     []LabelDefinition `json:"labels"`
}

func (s *LabelStore) labelCatalogPath() string {
	return filepath.Join(s.homeDir, home.LabelCatalogFile)
}

// LoadLabelCatalog returns the catalog, bootstrapping a generation on first read.
func (s *LabelStore) LoadLabelCatalog() (LabelCatalog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLabelCatalogLocked()
}

// Keep only a failed synchronous rollback in memory. A later label operation
// can retry it, but must never overwrite intervening workspace edits.
type labelRollback struct{ before, after []byte }

func (s *LabelStore) retryLabelRollbackLocked() error {
	pending := s.pendingLabelRollback
	if pending == nil {
		return nil
	}
	path := s.store.ProjectStore.workspacesPath()
	// Compare raw bytes: a rollback snapshot has to detect any intervening workspace write, even
	// edits that still decode to the same records.
	current, err := os.ReadFile(path)
	if err != nil {
		return labelRollbackError()
	}
	if !bytes.Equal(current, pending.before) {
		if !bytes.Equal(current, pending.after) {
			return labelRollbackError()
		}
		if err := s.writeLabelFile(path, pending.before, 0600); err != nil {
			return labelRollbackError()
		}
	}
	if err := s.removeLabelCommitJournalLocked(); err != nil {
		return labelRollbackError()
	}
	s.pendingLabelRollback = nil
	return nil
}

func labelRollbackError() error {
	return &LabelError{Code: "workspace_label_storage_uncertain", Message: "Label rollback failed. Check the workspace and label files before retrying."}
}

func labelCommitRecoveryFailure(cause error) error {
	return fmt.Errorf("%w: %v", &LabelError{Code: "workspace_label_storage_uncertain", Message: "Cannot recover an interrupted label commit. Check the label catalog and workspace files before retrying."}, cause)
}

// finishLabelRollbackLocked clears the journal after restoring the previous live files. If the
// journal cannot be removed, keep the in-memory rollback so a later label operation retries the
// cleanup instead of letting startup recovery apply the rejected commit.
func (s *LabelStore) finishLabelRollbackLocked(before, after []byte, cause error) error {
	if err := s.removeLabelCommitJournalLocked(); err != nil {
		s.pendingLabelRollback = &labelRollback{before: before, after: after}
		return labelRollbackError()
	}
	return cause
}

func labelStorageError() error {
	return &LabelError{Code: "workspace_label_storage_uncertain", Message: "Cannot read or save workspace labels. Check the label catalog and retry."}
}

func (s *LabelStore) loadLabelCatalogLocked() (LabelCatalog, error) {
	if err := s.retryLabelRollbackLocked(); err != nil {
		return LabelCatalog{}, err
	}
	if err := s.store.recoverLabelCommitLocked(); err != nil {
		return LabelCatalog{}, err
	}
	// A missing sequence must not decode to the legitimate initial zero.
	var disk struct {
		Generation string            `json:"generation"`
		HeadSeq    *int              `json:"headSeq"`
		Labels     []LabelDefinition `json:"labels"`
	}
	if err := home.ReadJSONFile(s.labelCatalogPath(), &disk); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LabelCatalog{Generation: "gen_1", Labels: []LabelDefinition{}}, nil
		}
		return LabelCatalog{}, labelStorageError()
	}
	invalidRevision := strings.TrimSpace(disk.Generation) == "" || disk.HeadSeq == nil || *disk.HeadSeq < 0
	if invalidRevision || disk.Labels == nil {
		return LabelCatalog{}, labelStorageError()
	}
	catalog := LabelCatalog{Generation: disk.Generation, HeadSeq: *disk.HeadSeq, Labels: disk.Labels}
	if err := validateLabelCatalogShape(catalog); err != nil {
		return LabelCatalog{}, labelStorageError()
	}
	return catalog, nil
}

// LabelRevision identifies a committed update, not a second mutation at broadcast time.
type LabelRevision struct {
	Generation string
	Seq        int
}

// Nil inputs leave the corresponding file untouched. Cross-file edits write a durable commit
// journal first, so restart recovery can finish a process exit between the two files. A
// synchronous failure still rolls back immediately while holding the store lock.
func (s *LabelStore) commitLabelsLocked(catalog *LabelCatalog, workspaces []WorkspaceRecord) (LabelRevision, error) {
	var revision LabelRevision
	var data, assignments []byte
	var err error
	if catalog != nil {
		catalog.HeadSeq++
		if catalog.HeadSeq <= 0 {
			return LabelRevision{}, labelStorageError()
		}
		data, err = home.EncodeJSON(catalog)
		if err != nil {
			return LabelRevision{}, err
		}
		revision = LabelRevision{Generation: catalog.Generation, Seq: catalog.HeadSeq}
	}
	if workspaces != nil {
		assignments, err = home.EncodeJSON(workspaces)
		if err != nil {
			return LabelRevision{}, err
		}
	}
	if catalog != nil && workspaces == nil {
		if err := s.writeLabelFile(s.labelCatalogPath(), data, 0o600); err != nil {
			return LabelRevision{}, fmt.Errorf("save label catalog: %w", err)
		}
		return revision, nil
	}
	if catalog == nil && workspaces != nil {
		if err := s.writeAtomic(s.store.ProjectStore.workspacesPath(), assignments, 0o600); err != nil {
			return LabelRevision{}, err
		}
		return revision, nil
	}
	if catalog == nil && workspaces == nil {
		return revision, nil
	}

	catalogBefore, err := readLabelFileSnapshot(s.labelCatalogPath())
	if err != nil {
		return LabelRevision{}, err
	}
	workspacesBefore, err := readLabelFileSnapshot(s.store.ProjectStore.workspacesPath())
	if err != nil {
		return LabelRevision{}, err
	}
	journal := labelCommitJournal{
		Version:                labelCommitJournalVersion,
		Generation:             catalog.Generation,
		Seq:                    catalog.HeadSeq,
		CatalogBeforeSHA256:    catalogBefore.sha256(),
		CatalogAfterSHA256:     sha256Hex(data),
		WorkspacesBeforeSHA256: workspacesBefore.sha256(),
		WorkspacesAfterSHA256:  sha256Hex(assignments),
		Catalog:                *catalog,
		Workspaces:             workspaces,
	}
	journalData, err := home.EncodeJSON(journal)
	if err != nil {
		return LabelRevision{}, err
	}
	if err := s.writeAtomic(s.labelCommitPath(), journalData, 0o600); err != nil {
		return LabelRevision{}, fmt.Errorf("write label commit journal: %w", err)
	}
	if err := s.writeAtomic(s.store.ProjectStore.workspacesPath(), assignments, 0o600); err != nil {
		return LabelRevision{}, s.finishLabelRollbackLocked(workspacesBefore.data, assignments, err)
	}
	if err := s.writeLabelFile(s.labelCatalogPath(), data, 0o600); err != nil {
		saveErr := fmt.Errorf("save label catalog: %w", err)
		if restoreErr := s.writeLabelFile(s.store.ProjectStore.workspacesPath(), workspacesBefore.data, 0o600); restoreErr != nil {
			s.pendingLabelRollback = &labelRollback{before: workspacesBefore.data, after: assignments}
			return LabelRevision{}, labelRollbackError()
		}
		return LabelRevision{}, s.finishLabelRollbackLocked(workspacesBefore.data, assignments, saveErr)
	}
	// Both files now hold the target revision. A leftover journal is harmless: recovery removes
	// it when both hashes already match the target.
	_ = s.removeLabelCommitJournalLocked()
	return revision, nil
}
