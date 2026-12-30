package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	agenttitle "github.com/ByteTrue/byspace/internal/agent/title"
	"github.com/ByteTrue/byspace/internal/naming"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

type autoNameFlight struct {
	prompt            string
	done              chan struct{}
	result            naming.Result
	err               error
	branchWorkClaimed bool
}

// autoNameFlightRetention keeps a completed naming flight joinable briefly so a workspace create
// and its first agent share one generation.
const autoNameFlightRetention = 15 * time.Second

// errBackgroundSpawnRefused marks a naming flight that never started because the server began
// closing. Waiters treat it like any other failure: nothing is named.
var errBackgroundSpawnRefused = errors.New("server is closing")

// namingSeed wraps a user prompt in `<user-prompt>` tags so models do not treat it as an instruction.
func namingSeed(prompt string) string {
	return "<user-prompt>\n" + strings.TrimSpace(prompt) + "\n</user-prompt>"
}

type daemonNamingGenerator struct {
	server *Server
	cwd    string
}

func (g daemonNamingGenerator) Generate(ctx context.Context, seed string) (naming.Result, error) {
	return generateMetadata(ctx, g.server, g.cwd, seed, naming.TitlePrompt, naming.ParsePartial)
}

func (s *Server) generateCommitMessage(ctx context.Context, cwd, diff string) (string, error) {
	return generateMetadata(ctx, s, cwd, diff, naming.CommitPrompt, func(reply string) (string, error) {
		line := naming.CleanCommitMessage(reply)
		if line == "" {
			return "", errors.New("model returned no commit message")
		}
		return line, nil
	})
}

func (s *Server) generatePRText(ctx context.Context, cwd, diff string) (naming.PRText, error) {
	return generateMetadata(ctx, s, cwd, diff, naming.PullRequestPrompt, naming.ParsePRText)
}

func metadataGenerationInstructions(meta map[string]any) string {
	instructions, _ := meta["instructions"].(string)
	return strings.TrimSpace(instructions)
}

// Keep the prompt and all candidate launches on the same configuration snapshot.
// A failed launch or unusable reply advances to the next configured provider, never an implicit extra one.
func generateMetadata[T any](ctx context.Context, s *Server, cwd, material string, render func(naming.ProjectOverrides, string) string, parse func(string) (T, error)) (T, error) {
	var zero T
	cfg := s.store.LoadDaemonConfig()
	meta, _ := cfg["metadataGeneration"].(map[string]any)
	prompt := render(naming.ReadProjectOverrides(cwd), metadataGenerationInstructions(meta)) + material
	entries, _ := meta["providers"].([]any)
	if len(entries) == 0 {
		entries = []any{map[string]any{"provider": "pi", "model": meta["model"]}}
	}
	var lastErr error
	for _, raw := range entries {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		entry, _ := raw.(map[string]any)
		id, _ := entry["provider"].(string)
		selected, err := selectProvider(id, cfg)
		if err != nil {
			lastErr = err
			continue
		}
		model, _ := entry["model"].(string)
		reply, err := s.runMetadataSession(ctx, cwd, selected, strings.TrimSpace(model), prompt)
		if err == nil {
			var result T
			result, err = parse(reply)
			if err == nil {
				return result, nil
			}
		}
		lastErr = err
	}
	return zero, lastErr
}

func (s *Server) runMetadataSession(ctx context.Context, cwd string, selected providers.ResolvedProvider, model, promptText string) (string, error) {
	spec := selected.Spec()
	modelProvider, modelID, err := spec.ResolveMetadataModel(model)
	if err != nil {
		return "", err
	}
	sess, err := s.startCheckedProviderSession(providers.LaunchConfig{
		Provider:       spec.ID,
		ProviderConfig: selected.Config(),
		PiCommand:      s.piCommand,
		NoSession:      true,
		Cwd:            cwd,
		Model:          modelID,
		ModelProvider:  modelProvider,
		HomeDir:        s.homeDir,
	}, providers.StartProviderSession)
	if err != nil {
		return "", err
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Prompt(ctx, promptText, nil); err != nil {
		return "", err
	}
	if err := sess.WaitForFinish(ctx); err != nil {
		return "", err
	}
	reply := sess.LastAssistantText()
	if strings.TrimSpace(reply) == "" {
		return "", fmt.Errorf("model returned no text")
	}
	return reply, nil
}

func (s *Server) namingGeneratorForCwd(cwd string) naming.Generator {
	s.autoNameMu.Lock()
	custom := s.namingGenerator
	s.autoNameMu.Unlock()
	if custom != nil {
		return custom
	}
	return daemonNamingGenerator{server: s, cwd: cwd}
}

// spawnAutoName runs fn on a goroutine tracked by bgWg and autoNameWg. It reports false when the
// server has begun closing, in which case fn never runs.
func (s *Server) spawnAutoName(fn func()) bool {
	if !s.registerBackgroundGoroutine() {
		return false
	}
	s.autoNameWg.Add(1)
	go func() {
		defer s.autoNameWg.Done()
		defer s.bgWg.Done()
		fn()
	}()
	return true
}

// getOrStartWorkspaceNamingFlight returns an active or newly started naming flight for (workspaceID, prompt).
// Sharing one flight keeps workspace creation with `firstAgentContext` and the immediately following
// `create_agent` call on a single model invocation instead of racing two parallel calls.
func (s *Server) getOrStartWorkspaceNamingFlight(workspaceID, cwd string, first workspaceFirstAgent, claimBranch bool) (*autoNameFlight, bool) {
	// The later create_agent names the same turn by its original prompt, not
	// by the extra attachment text sent only to the naming model.
	trimmed := strings.TrimSpace(first.Prompt)
	seed := first.namingSeed()
	if strings.TrimSpace(workspaceID) == "" || seed == "" {
		return nil, false
	}
	s.autoNameMu.Lock()
	if s.autoNameFlights == nil {
		s.autoNameFlights = make(map[string]*autoNameFlight)
	}
	if existing, ok := s.autoNameFlights[workspaceID]; ok && existing.prompt == trimmed {
		runBranch := false
		if claimBranch && !existing.branchWorkClaimed {
			existing.branchWorkClaimed = true
			runBranch = true
		}
		s.autoNameMu.Unlock()
		return existing, runBranch
	}
	flight := &autoNameFlight{
		prompt:            trimmed,
		done:              make(chan struct{}),
		branchWorkClaimed: claimBranch,
	}
	s.autoNameFlights[workspaceID] = flight
	s.autoNameMu.Unlock()

	if !s.spawnAutoName(func() {
		ctx, cancel := context.WithTimeout(s.backgroundContext(), 60*time.Second)
		defer cancel()

		flight.result, flight.err = s.namingGeneratorForCwd(cwd).Generate(ctx, seed)
		close(flight.done)
		s.afterBackground(autoNameFlightRetention, func() {
			s.autoNameMu.Lock()
			if s.autoNameFlights[workspaceID] == flight {
				delete(s.autoNameFlights, workspaceID)
			}
			s.autoNameMu.Unlock()
		})
	}) {
		// Shutdown began before the flight could start. Resolve it now so a waiter admitted just
		// before the gate closed is not left on a channel nobody closes, and drop it so the next
		// caller does not join a flight that will never run.
		s.autoNameMu.Lock()
		if s.autoNameFlights[workspaceID] == flight {
			delete(s.autoNameFlights, workspaceID)
		}
		s.autoNameMu.Unlock()
		flight.err = errBackgroundSpawnRefused
		close(flight.done)
		return flight, false
	}

	return flight, claimBranch
}

// scheduleWorktreeBranchAutoName asynchronously names an unpublished branch-off worktree from its first prompt.
func (s *Server) scheduleWorktreeBranchAutoName(ws store.WorkspaceRecord, first workspaceFirstAgent) {
	if !ws.BranchAutoNameEligible || isHomeWorkspaceRecord(ws) || ws.Kind != "worktree" {
		return
	}
	initialBranch := strings.TrimSpace(derefOr(ws.InitialAutoBranch, derefOr(ws.Branch, "")))
	flight, runBranch := s.getOrStartWorkspaceNamingFlight(ws.WorkspaceID, ws.Cwd, first, true)
	if flight == nil || !runBranch {
		return
	}
	s.launchBranchAutoNameCompletion(flight, ws.WorkspaceID, initialBranch)
}

func (s *Server) launchBranchAutoNameCompletion(flight *autoNameFlight, workspaceID, initialBranch string) {
	s.spawnAutoName(func() {
		ctx := s.backgroundContext()
		select {
		case <-flight.done:
		case <-ctx.Done():
			return
		}
		if flight.err == nil && strings.TrimSpace(flight.result.Branch) != "" {
			applyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			s.applyGeneratedWorktreeBranch(applyCtx, workspaceID, initialBranch, flight.result.Branch)
			cancel()
		} else {
			s.clearWorkspaceBranchAutoNameEligibility(workspaceID)
		}
	})
}

// scheduleAgentAutoName asynchronously sets an agent session tab title from the naming model and, if
// the workspace is an unrenamed branch-off worktree, also applies the generated branch name.
func (s *Server) scheduleAgentAutoName(agent store.AgentRecord, prompt string) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" || agent.ManualTitleSet || agent.AutoTitleApplied {
		return
	}
	provisional := agenttitle.Resolve("", trimmed).Provisional

	ws := s.findWorkspaceRecord(agent.WorkspaceID)
	claimBranch := ws != nil && ws.ArchivedAt == nil && !isHomeWorkspaceRecord(*ws) && ws.Kind == "worktree" && ws.BranchAutoNameEligible
	initialBranch := ""
	if ws != nil {
		initialBranch = strings.TrimSpace(derefOr(ws.InitialAutoBranch, derefOr(ws.Branch, "")))
	}

	var flight *autoNameFlight
	var runBranch bool
	if agent.WorkspaceID != "" {
		flight, runBranch = s.getOrStartWorkspaceNamingFlight(agent.WorkspaceID, agent.Cwd, workspaceFirstAgent{Prompt: trimmed}, claimBranch)
	}
	if flight == nil {
		// Unattached or isolated agent without a workspace id runs its own naming turn directly.
		flight = &autoNameFlight{prompt: trimmed, done: make(chan struct{})}
		if !s.spawnAutoName(func() {
			ctx, cancel := context.WithTimeout(s.backgroundContext(), 60*time.Second)
			defer cancel()
			flight.result, flight.err = s.namingGeneratorForCwd(agent.Cwd).Generate(ctx, namingSeed(trimmed))
			close(flight.done)
		}) {
			// Shutdown began before the flight could start: resolve it so the title step below
			// does not wait on a channel nobody closes.
			flight.err = errBackgroundSpawnRefused
			close(flight.done)
		}
	} else if runBranch && ws != nil {
		s.launchBranchAutoNameCompletion(flight, ws.WorkspaceID, initialBranch)
	}

	s.spawnAutoName(func() {
		ctx := s.backgroundContext()
		select {
		case <-flight.done:
		case <-ctx.Done():
			return
		}
		if flight.err != nil || strings.TrimSpace(flight.result.Title) == "" {
			return
		}
		s.applyGeneratedAgentTitle(agent.ID, provisional, flight.result.Title)
	})
}

func (s *Server) applyGeneratedAgentTitle(agentID, provisionalTitle, generatedTitle string) {
	cleaned := agenttitle.ClampExplicit(generatedTitle)
	if cleaned == "" {
		return
	}
	updated, changed, err := s.store.UpdateAgent(agentID, func(rec *store.AgentRecord) bool {
		if rec.ArchivedAt != nil || rec.ManualTitleSet || rec.AutoTitleApplied {
			return false
		}
		current := ""
		if rec.Title != nil {
			current = strings.TrimSpace(*rec.Title)
		}
		// Never overwrite a title the user edited concurrently, even if it was changed back or edited.
		if current != "" && current != provisionalTitle {
			return false
		}
		rec.Title = &cleaned
		rec.AutoTitleApplied = true
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		return true
	})
	if err != nil {
		log.Printf("persist auto agent title for %s: %v", agentID, err)
		return
	}
	if !changed || updated == nil {
		return
	}

	s.mu.Lock()
	if mp, ok := s.agents[agentID]; ok {
		mp.mutateRecord(func(rec *store.AgentRecord) {
			rec.Title = updated.Title
			rec.AutoTitleApplied = updated.AutoTitleApplied
			rec.UpdatedAt = updated.UpdatedAt
		})
	}
	s.mu.Unlock()

	s.broadcastAgentUpdate(*updated)
}

func (s *Server) applyGeneratedWorktreeBranch(ctx context.Context, workspaceID, expectedInitialBranch, candidateBranch string) {
	trimmedTarget := strings.TrimSpace(candidateBranch)
	if trimmedTarget == "" || workspace.AssertSafeGitRef(trimmedTarget, "branch name") != nil {
		s.clearWorkspaceBranchAutoNameEligibility(workspaceID)
		return
	}

	ws := s.findWorkspaceRecord(workspaceID)
	if ws == nil || ws.ArchivedAt != nil || isHomeWorkspaceRecord(*ws) || ws.Kind != "worktree" || !ws.BranchAutoNameEligible {
		return
	}
	// Consume eligibility up front so a skipped/colliding auto-rename never runs again later.
	s.clearWorkspaceBranchAutoNameEligibility(workspaceID)

	var renamed bool
	err := workspace.WithCheckoutMutation(ctx, ws.Cwd, func() error {
		renamed = s.tryGeneratedWorktreeBranch(ctx, ws.Cwd, expectedInitialBranch, trimmedTarget)
		return nil
	})
	if err != nil {
		return
	}
	if !renamed {
		return
	}
	s.refreshWorkspacePlacementAtCwd(ctx, ws.Cwd)
	s.broadcastCheckoutStatusUpdate(ctx, ws.Cwd)
}

func (s *Server) tryGeneratedWorktreeBranch(ctx context.Context, cwd, expectedInitialBranch, trimmedTarget string) bool {
	status := workspace.GetCheckoutStatus(ctx, cwd, "")
	attached := status.IsGit && status.CurrentBranch != nil
	if !attached {
		return false
	}
	currentBranch := strings.TrimSpace(*status.CurrentBranch)
	detached := currentBranch == "" || strings.EqualFold(currentBranch, "HEAD")
	if detached {
		return false
	}
	changed := expectedInitialBranch != "" && currentBranch != expectedInitialBranch
	if changed {
		return false
	}
	if trimmedTarget == currentBranch {
		return false
	}
	if err := s.validateBranchRenameTarget(ctx, cwd, status, currentBranch, trimmedTarget); err != nil {
		return false
	}
	isDefault := status.DefaultBranch != nil && strings.TrimSpace(*status.DefaultBranch) == trimmedTarget
	if isDefault {
		return false
	}
	if workspace.BranchHasAnyRemoteRef(ctx, cwd, currentBranch) {
		return false
	}
	exists, err := workspace.LocalBranchExists(ctx, cwd, trimmedTarget)
	available := err == nil && !exists
	if !available {
		return false
	}
	if workspace.BranchHasAnyRemoteRef(ctx, cwd, trimmedTarget) {
		return false
	}

	if _, err := workspace.RenameBranch(ctx, cwd, trimmedTarget); err != nil {
		return false
	}
	return true
}

func (s *Server) clearWorkspaceBranchAutoNameEligibility(workspaceID string) {
	if err := s.store.ClearWorkspaceBranchAutoNameEligibility(workspaceID); err != nil {
		log.Printf("clear branch auto-name eligibility for %s: %v", workspaceID, err)
	}
}

// maybeScheduleAgentAutoNameOnFirstMessage gives a blank agent its provisional and async model
// title from the first submitted user prompt, and names an eligible worktree branch if untouched.
func (s *Server) maybeScheduleAgentAutoNameOnFirstMessage(agentID, prompt string) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return
	}
	provisionalApplied := false
	updated, _, err := s.store.UpdateAgent(agentID, func(rec *store.AgentRecord) bool {
		if rec.ArchivedAt != nil || rec.ManualTitleSet || rec.AutoTitleApplied {
			return false
		}
		currentTitle := ""
		if rec.Title != nil {
			currentTitle = strings.TrimSpace(*rec.Title)
		}
		if currentTitle != "" {
			return false
		}
		derived := agenttitle.Resolve("", trimmed)
		if derived.Provisional == "" {
			return false
		}
		provisional := derived.Provisional
		rec.Title = &provisional
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		provisionalApplied = true
		return true
	})
	if err != nil {
		log.Printf("persist provisional agent title for %s: %v", agentID, err)
		return
	}
	if updated == nil || updated.ArchivedAt != nil {
		return
	}
	if toolExecution(*updated) != "" {
		// Keep the provisional title. Do not forward a restricted turn to an unguarded naming session.
		return
	}
	if updated.ManualTitleSet || updated.AutoTitleApplied {
		if ws := s.findWorkspaceRecord(updated.WorkspaceID); ws != nil && ws.BranchAutoNameEligible {
			s.scheduleWorktreeBranchAutoName(*ws, workspaceFirstAgent{Prompt: trimmed})
		}
		return
	}
	if !provisionalApplied {
		if updated.Title != nil && strings.TrimSpace(*updated.Title) != "" {
			return
		}
	} else {
		s.mu.Lock()
		if mp, ok := s.agents[agentID]; ok {
			mp.mutateRecord(func(rec *store.AgentRecord) {
				rec.Title = updated.Title
				rec.UpdatedAt = updated.UpdatedAt
			})
		}
		s.mu.Unlock()
		s.broadcastAgentUpdate(*updated)
	}
	s.scheduleAgentAutoName(*updated, trimmed)
}
