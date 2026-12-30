package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
)

// importedTranscript is everything an import needs from a provider's on-disk transcript: the record
// to create and the history to seed it with.
type importedTranscript struct {
	sourceCwd string
	record    store.AgentRecord
	history   []sdk.TimelineEntry
}

// Claude resumes by ID. Keep its resolved transcript with the owned segment
// for physical-file checks, without publishing local history paths in snapshots.
const importSourceFile = "importSourceFile"

func publicPersistenceHandle(p *store.AgentPersistenceHandle) *store.AgentPersistenceHandle {
	if p == nil || p.Metadata[importSourceFile] == nil {
		return p
	}
	result := *p
	result.Metadata = maps.Clone(p.Metadata)
	delete(result.Metadata, importSourceFile)
	return &result
}

// The launcher may find a project-local file by the transcript's native ID.
// Never let a path or a different local copy redirect the reserved import.
func claudeImportMatchesFile(id, cwd, root string, file os.FileInfo) bool {
	if strings.ContainsAny(id, `/\`) || strings.HasSuffix(id, ".jsonl") {
		return false
	}
	if root == "" {
		return true
	}
	target := providers.FindClaudeTranscript(id, cwd, root)
	if target == "" {
		return true
	}
	info, err := os.Stat(target)
	return err == nil && os.SameFile(file, info)
}

func importClaudeTranscript(provider, transcript, requestedCwd string, descriptor sdk.ImportableSession, history []sdk.TimelineEntry) (importedTranscript, error) {
	transcriptCwd, title := descriptor.Cwd, descriptor.Title
	if len(history) == 0 {
		return importedTranscript{}, errors.New("the Claude transcript has no messages to import")
	}
	cwd := strings.TrimSpace(requestedCwd)
	if cwd == "" {
		cwd = transcriptCwd
	}
	if cwd == "" {
		return importedTranscript{}, errors.New("the Claude transcript does not record a working directory")
	}
	lastActivity := time.Now().UTC().Format(time.RFC3339Nano)
	if info, statErr := os.Stat(transcript); statErr == nil {
		lastActivity = info.ModTime().UTC().Format(time.RFC3339Nano)
	}
	return importedTranscript{
		record: store.AgentRecord{
			ID:         newAgentID(),
			Provider:   provider,
			Cwd:        cwd,
			CreatedAt:  time.Now().UTC().Format(time.RFC3339Nano),
			UpdatedAt:  lastActivity,
			Title:      &title,
			LastStatus: "idle",
			Persistence: &store.AgentPersistenceHandle{
				Provider:  provider,
				SessionID: descriptor.ProviderHandleID,
				// The session id, not the transcript path: the provider resumes by id, and the
				// imported history is seeded from the transcript separately.
				NativeHandle: descriptor.ProviderHandleID,
				Metadata:     map[string]any{importSourceFile: transcript},
			},
		},
		history:   history,
		sourceCwd: transcriptCwd,
	}, nil
}

// Negotiation and history loading happen before registration. A failed import
// must not admit callbacks, publish a provisional record or start a handle sync.
func (s *Server) prepareImportedSession(ctx context.Context, rec store.AgentRecord, overrides map[string]any) (providers.ManagedSession, store.AgentRecord, error) {
	sess, rec, err := s.prepareAgentSession(rec)
	if err != nil {
		s.revokeAgentMCPTokenQuietly(rec.ID)
		s.revokeAgentCredentialQuietly(rec.ID)
		return nil, rec, err
	}
	selection, err := negotiateACPResumeOverrides(ctx, sess, rec.Provider, overrides)
	if err != nil {
		return nil, rec, s.rejectImportedSession(rec.ID, sess, err)
	}
	applyACPSelection(&rec, selection)
	return sess, rec, nil
}

func (s *Server) rejectImportedSession(id string, sess providers.ManagedSession, err error) error {
	s.revokeAgentMCPTokenQuietly(id)
	s.revokeAgentCredentialQuietly(id)
	return errors.Join(err, closeProviderAndWait(sess))
}

// Keep the local owner archived throughout native restore and override negotiation.
// Reopening is an update, never a license to recreate an owner that disappeared.
func (s *Server) reopenArchivedImport(ctx context.Context, original store.AgentRecord, overrides map[string]any) (_ *store.AgentRecord, err error) {
	defer s.beginLifecycleMutation(original.ID)()
	if err := s.retryArchiveClose(original.ID); err != nil {
		return nil, err
	}
	current, err := s.store.GetAgent(original.ID)
	if err != nil {
		return nil, err
	}
	if current == nil || !reflect.DeepEqual(*current, original) {
		return nil, errors.New("archived agent changed before import")
	}
	rec := original.Clone()
	// Scoped imports require an existing owner before reaching this point.
	// Only an unassigned, unrestricted import needs ordinary Workspace inference.
	needsWorkspace := rec.WorkspaceID == "" && strings.TrimSpace(rec.Cwd) != ""
	if needsWorkspace {
		_, ws, err := s.ensureWorkspaceForCwd(rec.Cwd)
		if err != nil {
			return nil, err
		}
		rec.WorkspaceID = ws.WorkspaceID
	}
	cfg, err := s.nativeArchiveLaunchConfig(rec)
	if err != nil {
		return nil, err
	}
	native, err := providers.UnarchiveNativeSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if native {
		defer func() {
			if err != nil {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer cancel()
				_, archiveErr := providers.ArchiveNativeSession(cleanup, cfg)
				err = errors.Join(err, archiveErr)
			}
		}()
	}
	rec.ArchivedAt = nil
	rec.LastStatus = "idle"
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	var sess providers.ManagedSession
	if len(overrides) != 0 {
		sess, rec, err = s.prepareImportedSession(ctx, rec, overrides)
		if err != nil {
			return nil, err
		}
	}
	saved, updated, err := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
		if !reflect.DeepEqual(*current, original) {
			return false
		}
		*current = rec
		return true
	})
	if err == nil && !updated {
		err = errors.New("archived agent changed during import")
	}
	if err != nil {
		if sess != nil {
			err = s.rejectImportedSession(rec.ID, sess, err)
		}
		return nil, err
	}
	if sess != nil {
		if _, err := s.registerAgentSession(rec, sess); err != nil {
			_, restored, restoreErr := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
				if current.ArchivedAt != nil || current.UpdatedAt != rec.UpdatedAt || current.Provider != rec.Provider || !samePersistenceIdentity(current.Persistence, rec.Persistence) {
					return false
				}
				*current = original
				return true
			})
			if !restored && restoreErr == nil {
				restoreErr = errors.New("agent changed before import rollback")
			}
			return nil, errors.Join(err, restoreErr)
		}
	}
	return saved, nil
}

// importFailureMessage turns a launch failure into something a user can act on.
//
// The import sheet shows the daemon's message as-is, so a raw `exec: "claude": executable file not
// found in $PATH` reads as a bug in BySpace rather than as a missing tool on this host.
func importFailureMessage(provider string, err error) string {
	if errors.Is(err, exec.ErrNotFound) || strings.Contains(err.Error(), "executable file not found") {
		return fmt.Sprintf("importing a %s session needs the %s command on this host's PATH", provider, provider)
	}
	return err.Error()
}

// findClaudeTranscriptIn locates `<config>/projects/**\/<sessionId>.jsonl`.
//
// The session id is the file name, so the project directory does not have to be guessed from the
// cwd — which matters when the caller only has a handle.
func findClaudeTranscriptIn(root, handle string) (string, error) {
	trimmed := strings.TrimSpace(handle)
	if trimmed == "" {
		return "", errors.New("an import needs the provider session handle")
	}
	if strings.HasSuffix(trimmed, ".jsonl") {
		if _, err := os.Stat(trimmed); err == nil {
			return trimmed, nil
		}
		return "", fmt.Errorf("no Claude transcript at %s", trimmed)
	}
	if root == "" {
		return "", errors.New("Claude history has no configured directory or home")
	}
	projectsDir := filepath.Join(root, "projects")
	var found string
	_ = filepath.WalkDir(projectsDir, func(candidate string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || found != "" {
			return nil
		}
		if strings.HasSuffix(entry.Name(), ".jsonl") && strings.TrimSuffix(entry.Name(), ".jsonl") == trimmed {
			found = candidate
		}
		return nil
	})
	if found == "" {
		return "", fmt.Errorf("no Claude transcript for session %s", trimmed)
	}
	return found, nil
}

// importHandleOnlyRecord creates an agent from a provider session handle with no transcript to read.
//
// The record is idle and empty. That is the honest state: the daemon knows the provider and the
// handle, and the provider itself owns whatever history the handle points at.
func (s *Server) importHandleOnlyRecord(provider, handle, requestedCwd string) (importedTranscript, error) {
	trimmed := strings.TrimSpace(handle)
	if trimmed == "" {
		return importedTranscript{}, errors.New("an import needs the provider session handle")
	}
	cwd := strings.TrimSpace(requestedCwd)
	if cwd == "" {
		return importedTranscript{}, errors.New("an import needs the working directory of the session")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return importedTranscript{
		record: store.AgentRecord{
			ID:         newAgentID(),
			Provider:   provider,
			Cwd:        cwd,
			CreatedAt:  now,
			UpdatedAt:  now,
			LastStatus: "idle",
			Persistence: &store.AgentPersistenceHandle{
				Provider:     provider,
				SessionID:    trimmed,
				NativeHandle: trimmed,
			},
		},
	}, nil
}

// Different protocols may resolve the same native session file. They
// cannot split ownership of one file. Reserve it until commit or failure so a
// second import cannot pass the disk scan while the first is still launching.
func (s *Server) reserveSessionFileImport(path string, file os.FileInfo) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for pending, info := range s.sessionFileImports {
		if pending == path || os.SameFile(file, info) {
			return nil
		}
	}
	if s.sessionFileImports == nil {
		s.sessionFileImports = make(map[string]os.FileInfo)
	}
	s.sessionFileImports[path] = file
	return func() {
		s.mu.Lock()
		delete(s.sessionFileImports, path)
		s.mu.Unlock()
	}
}

// Older records may store the file in SessionID. Ignore opaque provider
// IDs, including identical IDs from distinct native session directories.
func ownsSessionFile(p *store.AgentPersistenceHandle, path string, file os.FileInfo) bool {
	if p == nil {
		return false
	}
	for _, candidate := range []string{stringifyHandle(p.NativeHandle), p.SessionID, stringifyHandle(p.Metadata[importSourceFile])} {
		if candidate == path {
			return true
		}
		if !filepath.IsAbs(candidate) && !strings.HasSuffix(candidate, ".jsonl") {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && os.SameFile(file, info) {
			return true
		}
	}
	return false
}

// Only the original provider can reopen a single archived current segment.
// Compare persisted file identities even if the original alias was removed.
func (s *Server) sessionFileImportOwner(provider, path string, file os.FileInfo) (*store.AgentRecord, bool) {
	records, err := s.store.ListAgentsStrict()
	if err != nil {
		return nil, false
	}
	var owner *store.AgentRecord
	for i := range records {
		rec := &records[i]
		for segment, session := range ownedProviderSessions(*rec) {
			p := session.Persistence
			if !ownsSessionFile(p, path, file) {
				continue
			}
			if owner != nil || segment != 0 || rec.ArchivedAt == nil || rec.Rewind != nil ||
				rec.Provider != provider || p.Provider != provider {
				return nil, false
			}
			owner = rec
		}
	}
	return owner, true
}

func providerSessionHandleMatches(rec store.AgentRecord, provider, handle string) bool {
	for _, session := range ownedProviderSessions(rec) {
		if nativeProviderHandleMatches(session.Provider, session.Persistence, provider, handle) {
			return true
		}
	}
	return false
}

func ownedProviderSessions(rec store.AgentRecord) []store.PreviousProviderSession {
	sessions := []store.PreviousProviderSession{{Provider: rec.Provider, Persistence: rec.Persistence}}
	if rec.ProviderHistory != nil {
		sessions = append(sessions, rec.ProviderHistory.Previous...)
	}
	return sessions
}

func nativeProviderHandleMatches(owner string, persistence *store.AgentPersistenceHandle, provider, handle string) bool {
	if owner != provider || persistence == nil {
		return false
	}
	wanted := strings.TrimSpace(handle)
	if wanted == "" {
		return false
	}
	wantedNormalized := normalizedProviderHandle(strings.TrimSuffix(wanted, ".jsonl"))
	for _, candidate := range []string{persistence.SessionID, stringifyHandle(persistence.NativeHandle)} {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" {
			continue
		}
		fileHandles := filepath.IsAbs(trimmed) && filepath.IsAbs(wanted)
		if fileHandles && pathutil.AreEquivalent(trimmed, wanted) {
			return true
		}
		if trimmed == wanted || strings.TrimSuffix(trimmed, ".jsonl") == wanted {
			return true
		}
		if wantedNormalized != "" && normalizedProviderHandle(strings.TrimSuffix(trimmed, ".jsonl")) == wantedNormalized {
			return true
		}
	}
	return false
}

// providerSessionRecords returns every agent record that owns this provider session.
func (s *Server) providerSessionRecords(provider, handle string) ([]store.AgentRecord, error) {
	agents, err := s.store.ListAgents()
	if err != nil {
		return nil, err
	}
	var matching []store.AgentRecord
	for _, rec := range agents {
		if providerSessionHandleMatches(rec, provider, handle) {
			matching = append(matching, rec)
		}
	}
	return matching, nil
}

// providerSessionAlreadyImported reports whether an active agent already owns this provider session.
// An archived record is reopenable through the import path instead of counting as a duplicate.
func (s *Server) providerSessionAlreadyImported(provider, handle string) bool {
	records, err := s.providerSessionRecords(provider, handle)
	if err != nil {
		return false
	}
	for _, rec := range records {
		if rec.ArchivedAt == nil || !nativeProviderHandleMatches(rec.Provider, rec.Persistence, provider, handle) {
			return true
		}
	}
	return false
}

// archivedProviderSession returns the most recently updated archived owner of a provider session.
func (s *Server) archivedProviderSession(provider, handle string) *store.AgentRecord {
	records, err := s.providerSessionRecords(provider, handle)
	if err != nil {
		return nil
	}
	var newest *store.AgentRecord
	for i := range records {
		rec := &records[i]
		// Retired segments remain owned but cannot reopen the current segment.
		if rec.ArchivedAt == nil || !nativeProviderHandleMatches(rec.Provider, rec.Persistence, provider, handle) {
			continue
		}
		if newest == nil || rec.UpdatedAt > newest.UpdatedAt || (rec.UpdatedAt == newest.UpdatedAt && rec.ID > newest.ID) {
			newest = rec
		}
	}
	return newest
}

func stringifyHandle(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
