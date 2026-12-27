package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
)

const labelCommitJournalVersion = 1

// labelCommitJournal is the durable intent for one cross-file label catalog + workspace
// assignment commit. The before/after hashes let restart recovery detect that a file was changed
// outside the interrupted commit instead of overwriting newer work.
type labelCommitJournal struct {
	Version                int               `json:"version"`
	Generation             string            `json:"generation"`
	Seq                    int               `json:"seq"`
	CatalogBeforeSHA256    string            `json:"catalogBeforeSha256"`
	CatalogAfterSHA256     string            `json:"catalogAfterSha256"`
	WorkspacesBeforeSHA256 string            `json:"workspacesBeforeSha256"`
	WorkspacesAfterSHA256  string            `json:"workspacesAfterSha256"`
	Catalog                LabelCatalog      `json:"catalog"`
	Workspaces             []WorkspaceRecord `json:"workspaces"`
}

type labelFileSnapshot struct {
	path   string
	data   []byte
	exists bool
}

func readLabelFileSnapshot(path string) (labelFileSnapshot, error) {
	snap := labelFileSnapshot{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return snap, nil
	}
	if err != nil {
		return snap, err
	}
	snap.data = data
	snap.exists = true
	return snap, nil
}

func (snap labelFileSnapshot) sha256() string {
	if !snap.exists {
		return ""
	}
	return sha256Hex(snap.data)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validOptionalSHA256(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validateLabelCatalogShape(catalog LabelCatalog) error {
	if strings.TrimSpace(catalog.Generation) == "" {
		return fmt.Errorf("missing label generation")
	}
	if catalog.HeadSeq < 0 {
		return fmt.Errorf("negative label sequence")
	}
	if catalog.Labels == nil {
		return fmt.Errorf("missing labels array")
	}
	seen := make(map[string]bool, len(catalog.Labels))
	for _, label := range catalog.Labels {
		key := LabelKey(label.Name)
		if key == "" || seen[key] || !validLabelColor(label.Color) {
			return fmt.Errorf("invalid label definition")
		}
		seen[key] = true
	}
	return nil
}

func validateLabelCommitJournal(j labelCommitJournal) ([]byte, []byte, error) {
	if j.Version != labelCommitJournalVersion {
		return nil, nil, fmt.Errorf("unsupported version %d", j.Version)
	}
	if err := validateLabelCatalogShape(j.Catalog); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(j.Generation) == "" || j.Generation != j.Catalog.Generation {
		return nil, nil, fmt.Errorf("generation does not match catalog")
	}
	if j.Seq <= 0 || j.Seq != j.Catalog.HeadSeq {
		return nil, nil, fmt.Errorf("sequence does not match catalog")
	}
	if j.Workspaces == nil {
		return nil, nil, fmt.Errorf("missing workspaces array")
	}
	seenWorkspaceIDs := make(map[string]bool, len(j.Workspaces))
	for _, workspace := range j.Workspaces {
		if strings.TrimSpace(workspace.WorkspaceID) == "" || seenWorkspaceIDs[workspace.WorkspaceID] {
			return nil, nil, fmt.Errorf("invalid workspace record")
		}
		seenWorkspaceIDs[workspace.WorkspaceID] = true
	}
	if !validOptionalSHA256(j.CatalogBeforeSHA256) || !validOptionalSHA256(j.CatalogAfterSHA256) ||
		!validOptionalSHA256(j.WorkspacesBeforeSHA256) || !validOptionalSHA256(j.WorkspacesAfterSHA256) {
		return nil, nil, fmt.Errorf("invalid file digest")
	}
	if j.CatalogAfterSHA256 == "" || j.WorkspacesAfterSHA256 == "" {
		return nil, nil, fmt.Errorf("missing target digest")
	}
	catalogData, err := home.EncodeJSON(j.Catalog)
	if err != nil {
		return nil, nil, err
	}
	if sha256Hex(catalogData) != j.CatalogAfterSHA256 {
		return nil, nil, fmt.Errorf("catalog digest mismatch")
	}
	workspacesData, err := home.EncodeJSON(j.Workspaces)
	if err != nil {
		return nil, nil, err
	}
	if sha256Hex(workspacesData) != j.WorkspacesAfterSHA256 {
		return nil, nil, fmt.Errorf("workspaces digest mismatch")
	}
	return catalogData, workspacesData, nil
}

func (s *LabelStore) labelCommitPath() string {
	return filepath.Join(s.homeDir, home.LabelCommitFile)
}

func (s *LabelStore) removeLabelCommitJournalLocked() error {
	err := os.Remove(s.labelCommitPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *LabelStore) restoreLabelSnapshotLocked(snap labelFileSnapshot, writer func(string, []byte, os.FileMode) error) error {
	if snap.exists {
		return writer(snap.path, snap.data, 0o600)
	}
	err := os.Remove(snap.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// recoverLabelCommitLocked completes an interrupted cross-file label commit. It refuses to write
// anything when the journal is malformed or when either live file has moved away from both the
// pre- and post-images recorded in the journal, preserving the evidence for inspection.
func (s *Store) recoverLabelCommitLocked() error {
	labels := s.LabelStore
	raw, err := os.ReadFile(labels.labelCommitPath())
	if errors.Is(err, os.ErrNotExist) {
		s.core.labelRecoveryErr = nil
		return nil
	}
	if err != nil {
		s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("read label commit journal: %w", err))
		return s.core.labelRecoveryErr
	}
	var parsed labelCommitJournal
	if err := json.Unmarshal(raw, &parsed); err != nil {
		s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("parse label commit journal: %w", err))
		return s.core.labelRecoveryErr
	}
	catalogData, workspacesData, err := validateLabelCommitJournal(parsed)
	if err != nil {
		s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("invalid label commit journal: %w", err))
		return s.core.labelRecoveryErr
	}
	catalogPath := labels.labelCatalogPath()
	workspacesPath := s.ProjectStore.workspacesPath()
	catalogSnap, err := readLabelFileSnapshot(catalogPath)
	if err != nil {
		s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("read label catalog: %w", err))
		return s.core.labelRecoveryErr
	}
	workspacesSnap, err := readLabelFileSnapshot(workspacesPath)
	if err != nil {
		s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("read workspace assignments: %w", err))
		return s.core.labelRecoveryErr
	}
	catalogHash := catalogSnap.sha256()
	workspacesHash := workspacesSnap.sha256()
	if catalogHash != parsed.CatalogBeforeSHA256 && catalogHash != parsed.CatalogAfterSHA256 {
		s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("label catalog changed since the interrupted commit"))
		return s.core.labelRecoveryErr
	}
	if workspacesHash != parsed.WorkspacesBeforeSHA256 && workspacesHash != parsed.WorkspacesAfterSHA256 {
		s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("workspace assignments changed since the interrupted commit"))
		return s.core.labelRecoveryErr
	}
	writeCatalog := catalogHash != parsed.CatalogAfterSHA256
	writeWorkspaces := workspacesHash != parsed.WorkspacesAfterSHA256
	if !writeCatalog && !writeWorkspaces {
		if err := labels.removeLabelCommitJournalLocked(); err != nil {
			s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("remove label commit journal: %w", err))
			return s.core.labelRecoveryErr
		}
		s.core.labelRecoveryErr = nil
		return nil
	}
	if writeCatalog {
		if err := labels.writeLabelFile(catalogPath, catalogData, 0o600); err != nil {
			s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("recover label catalog: %w", err))
			return s.core.labelRecoveryErr
		}
	}
	if writeWorkspaces {
		if err := s.core.writeAtomic(workspacesPath, workspacesData, 0o600); err != nil {
			joinErr := fmt.Errorf("recover workspace assignments: %w", err)
			if writeCatalog {
				if restoreErr := labels.restoreLabelSnapshotLocked(catalogSnap, labels.writeLabelFile); restoreErr != nil {
					joinErr = errors.Join(joinErr, fmt.Errorf("restore label catalog: %w", restoreErr))
				}
			}
			s.core.labelRecoveryErr = labelCommitRecoveryFailure(joinErr)
			return s.core.labelRecoveryErr
		}
	}
	if err := labels.removeLabelCommitJournalLocked(); err != nil {
		s.core.labelRecoveryErr = labelCommitRecoveryFailure(fmt.Errorf("remove label commit journal: %w", err))
		return s.core.labelRecoveryErr
	}
	s.core.labelRecoveryErr = nil
	return nil
}

// RecoverLabelCommit completes an interrupted label catalog + workspace assignment commit. The
// daemon calls it before serving workspaces or labels; Store.New also runs it so direct store
// users cannot publish a half-committed pair. On failure the journal and both files are left for
// inspection and the error is reported again by label and workspace reads.
func (s *Store) RecoverLabelCommit() error {
	s.core.mu.Lock()
	defer s.core.mu.Unlock()
	return s.recoverLabelCommitLocked()
}
