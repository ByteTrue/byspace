package server

import (
	"context"
	"fmt"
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

// firstAgentContextSeedAny extracts the prompt text from an untyped firstAgentContext payload.
func firstAgentContextSeedAny(ctx any) string {
	m, ok := ctx.(map[string]any)
	if !ok {
		return ""
	}
	return firstAgentContextSeed(m)
}

// namingSeed wraps a user prompt in `<user-prompt>` tags so models do not treat it as an instruction.
func namingSeed(prompt string) string {
	return "<user-prompt>\n" + strings.TrimSpace(prompt) + "\n</user-prompt>"
}

type daemonNamingGenerator struct {
	server *Server
	cwd    string
}

func (g daemonNamingGenerator) Generate(ctx context.Context, seed string) (naming.Result, error) {
	overrides := naming.ReadProjectOverrides(g.cwd)
	cfg := g.server.store.LoadDaemonConfig()
	if cfg != nil {
		if meta, ok := cfg["metadataGeneration"].(map[string]any); ok {
			if rawProviders, ok := meta["providers"].([]any); ok && len(rawProviders) > 0 {
				var lastErr error
				for _, item := range rawProviders {
					entry, ok := item.(map[string]any)
					if !ok {
						continue
					}
					providerID, _ := entry["provider"].(string)
					providerID = strings.TrimSpace(providerID)
					if providerID == "" {
						continue
					}
					model, _ := entry["model"].(string)
					model = strings.TrimSpace(model)
					var gen naming.Generator
					switch providerID {
					case "mock":
						if !providers.IsKnownProvider("mock") {
							continue
						}
						gen = mockNamingGenerator{cwd: g.cwd, model: model}
					case "pi":
						gen = naming.PiGenerator{
							Command:   g.server.piCommand,
							Model:     model,
							Overrides: overrides,
						}
					default:
						continue
					}
					res, err := gen.Generate(ctx, seed)
					if err == nil {
						return res, nil
					}
					lastErr = err
				}
				if lastErr != nil {
					return naming.Result{}, lastErr
				}
				return naming.Result{}, fmt.Errorf("no usable metadata generation provider configured")
			}
		}
	}
	return naming.PiGenerator{
		Command:   g.server.piCommand,
		Model:     g.server.namingModel(),
		Overrides: overrides,
	}.Generate(ctx, seed)
}

type mockNamingGenerator struct {
	cwd   string
	model string
}

func (m mockNamingGenerator) Generate(ctx context.Context, seed string) (naming.Result, error) {
	model := strings.TrimSpace(m.model)
	if model == "" {
		model = "e2e-fast-stream"
	}
	sess := providers.StartMockSession(providers.MockLaunchOptions{
		Cwd:   m.cwd,
		Model: model,
	})
	defer func() { _ = sess.Close() }()

	if err := sess.Prompt(ctx, naming.Prompt+seed, nil); err != nil {
		return naming.Result{}, err
	}
	if err := sess.WaitForFinish(ctx); err != nil {
		return naming.Result{}, err
	}
	reply := sess.LastAssistantText()
	if strings.TrimSpace(reply) == "" {
		return naming.Result{}, fmt.Errorf("mock model returned no text")
	}
	return naming.Parse(reply)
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

func (s *Server) spawnAutoName(fn func()) {
	s.bgWg.Add(1)
	s.autoNameWg.Add(1)
	go func() {
		defer s.autoNameWg.Done()
		defer s.bgWg.Done()
		fn()
	}()
}

// getOrStartWorkspaceNamingFlight returns an active or newly started naming flight for (workspaceID, prompt).
// Sharing one flight keeps workspace creation with `firstAgentContext` and the immediately following
// `create_agent` call on a single model invocation instead of racing two parallel calls.
func (s *Server) getOrStartWorkspaceNamingFlight(workspaceID, cwd, prompt string, claimBranch bool) (*autoNameFlight, bool) {
	trimmed := strings.TrimSpace(prompt)
	if strings.TrimSpace(workspaceID) == "" || trimmed == "" {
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

	s.spawnAutoName(func() {
		ctx, cancel := context.WithTimeout(s.backgroundContext(), 60*time.Second)
		defer cancel()

		flight.result, flight.err = s.namingGeneratorForCwd(cwd).Generate(ctx, namingSeed(trimmed))
		close(flight.done)
	})

	return flight, claimBranch
}

// scheduleWorktreeBranchAutoName asynchronously names an unpublished branch-off worktree from its first prompt.
func (s *Server) scheduleWorktreeBranchAutoName(ws store.WorkspaceRecord, prompt string) {
	if !ws.BranchAutoNameEligible || isHomeWorkspaceRecord(ws) || ws.Kind != "worktree" {
		return
	}
	initialBranch := strings.TrimSpace(derefOr(ws.InitialAutoBranch, derefOr(ws.Branch, "")))
	flight, runBranch := s.getOrStartWorkspaceNamingFlight(ws.WorkspaceID, ws.Cwd, prompt, true)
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
		flight, runBranch = s.getOrStartWorkspaceNamingFlight(agent.WorkspaceID, agent.Cwd, trimmed, claimBranch)
	}
	if flight == nil {
		// Unattached or isolated agent without a workspace id runs its own naming turn directly.
		flight = &autoNameFlight{prompt: trimmed, done: make(chan struct{})}
		s.spawnAutoName(func() {
			ctx, cancel := context.WithTimeout(s.backgroundContext(), 60*time.Second)
			defer cancel()
			flight.result, flight.err = s.namingGeneratorForCwd(agent.Cwd).Generate(ctx, namingSeed(trimmed))
			close(flight.done)
		})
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
	s.agentTitleMu.Lock()
	rec, err := s.store.GetAgent(agentID)
	if err != nil || rec == nil || rec.ArchivedAt != nil || rec.ManualTitleSet || rec.AutoTitleApplied {
		s.agentTitleMu.Unlock()
		return
	}
	current := ""
	if rec.Title != nil {
		current = strings.TrimSpace(*rec.Title)
	}
	// Never overwrite a title the user edited concurrently, even if it was changed back or edited.
	if current != "" && current != provisionalTitle {
		s.agentTitleMu.Unlock()
		return
	}
	rec.Title = &cleaned
	rec.AutoTitleApplied = true
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	_ = s.store.UpsertAgent(*rec)
	updated := *rec
	s.mu.Lock()
	if mp, ok := s.agents[agentID]; ok {
		mp.record.Title = updated.Title
		mp.record.AutoTitleApplied = updated.AutoTitleApplied
		mp.record.UpdatedAt = updated.UpdatedAt
	}
	s.mu.Unlock()
	s.agentTitleMu.Unlock()

	s.broadcastAgentUpdate(updated)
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

	status := workspace.GetCheckoutStatus(ctx, ws.Cwd, "")
	if !status.IsGit || status.CurrentBranch == nil {
		return
	}
	currentBranch := strings.TrimSpace(*status.CurrentBranch)
	if currentBranch == "" || strings.EqualFold(currentBranch, "HEAD") {
		return
	}
	if expectedInitialBranch != "" && currentBranch != expectedInitialBranch {
		return
	}
	if trimmedTarget == currentBranch {
		return
	}
	if status.DefaultBranch != nil && strings.TrimSpace(*status.DefaultBranch) == currentBranch {
		return
	}
	if status.DefaultBranch != nil && strings.TrimSpace(*status.DefaultBranch) == trimmedTarget {
		return
	}
	if status.UpstreamRef != nil && strings.TrimSpace(*status.UpstreamRef) != "" {
		return
	}
	if workspace.BranchHasAnyRemoteRef(ctx, ws.Cwd, currentBranch) {
		return
	}
	if s.hasAttachedPullRequest(ws.Cwd, currentBranch) {
		return
	}
	if exists, err := workspace.LocalBranchExists(ctx, ws.Cwd, trimmedTarget); err != nil || exists {
		return
	}
	if workspace.BranchHasAnyRemoteRef(ctx, ws.Cwd, trimmedTarget) {
		return
	}
	for _, occupied := range s.occupiedBranchesForCwd(ctx, ws.Cwd) {
		if occupied == trimmedTarget {
			return
		}
	}

	if _, err := workspace.RenameBranch(ctx, ws.Cwd, trimmedTarget); err != nil {
		return
	}
	s.refreshWorkspacePlacementAtCwd(ctx, ws.Cwd)
	s.broadcastCheckoutStatusUpdate(ctx, ws.Cwd)
}

func (s *Server) clearWorkspaceBranchAutoNameEligibility(workspaceID string) {
	ws := s.findWorkspaceRecord(workspaceID)
	if ws == nil || !ws.BranchAutoNameEligible {
		return
	}
	updated := *ws
	updated.BranchAutoNameEligible = false
	updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	_ = s.store.UpsertWorkspace(updated)
}

func (s *Server) clearWorkspaceBranchAutoNameEligibilityAtCwd(cwd string) {
	if strings.TrimSpace(cwd) == "" {
		return
	}
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return
	}
	target := workspace.CanonicalCwd(cwd)
	for _, ws := range records {
		if ws.ArchivedAt == nil && workspace.CanonicalCwd(ws.Cwd) == target && ws.BranchAutoNameEligible {
			ws.BranchAutoNameEligible = false
			ws.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			_ = s.store.UpsertWorkspace(ws)
		}
	}
}

// maybeScheduleAgentAutoNameOnFirstMessage gives a blank agent its provisional and async model
// title from the first submitted user prompt, and names an eligible worktree branch if untouched.
func (s *Server) maybeScheduleAgentAutoNameOnFirstMessage(agentID, prompt string) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return
	}
	s.agentTitleMu.Lock()
	rec, err := s.store.GetAgent(agentID)
	if err != nil || rec == nil || rec.ArchivedAt != nil {
		s.agentTitleMu.Unlock()
		return
	}
	if rec.ManualTitleSet || rec.AutoTitleApplied {
		ws := s.findWorkspaceRecord(rec.WorkspaceID)
		s.agentTitleMu.Unlock()
		if ws != nil && ws.BranchAutoNameEligible {
			s.scheduleWorktreeBranchAutoName(*ws, trimmed)
		}
		return
	}
	currentTitle := ""
	if rec.Title != nil {
		currentTitle = strings.TrimSpace(*rec.Title)
	}
	if currentTitle != "" {
		s.agentTitleMu.Unlock()
		return
	}
	derived := agenttitle.Resolve("", trimmed)
	if derived.Provisional != "" {
		provisional := derived.Provisional
		rec.Title = &provisional
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		_ = s.store.UpsertAgent(*rec)
		s.mu.Lock()
		if mp, ok := s.agents[agentID]; ok {
			mp.record.Title = rec.Title
			mp.record.UpdatedAt = rec.UpdatedAt
		}
		s.mu.Unlock()
	}
	snapshot := *rec
	s.agentTitleMu.Unlock()

	if derived.Provisional != "" {
		s.broadcastAgentUpdate(snapshot)
	}
	s.scheduleAgentAutoName(snapshot, trimmed)
}
