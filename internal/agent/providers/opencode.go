package providers

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/execres"
)

// OpenCodeSession hosts an OpenCode agent via its HTTP/SSE server (`opencode serve`)
// or an ACP/JSON-RPC compatible OpenCode binary.
type OpenCodeSession struct {
	baseURL          string
	version          int
	httpClient       *http.Client
	streamHTTPClient *http.Client
	cmd              *exec.Cmd
	pool             *OpenCodePool
	serverGeneration int
	streamGeneration int
	acpFallbk        *ACPSession
	sessionContext   *openCodeSessionContext
	ownedPool        *OpenCodePool
	ownsMCP          bool

	controlMu               sync.Mutex
	mu                      sync.Mutex
	status                  string
	sessionID               string
	cwd                     string
	model                   string
	modelProvider           string
	modeID                  string
	providerAgent           string
	thinking                string
	autoAccept              bool
	systemPrompt            string
	mcpServers              map[string]sdk.MCPServerConfig
	turnCounter             int
	nextOptimisticMessageID string
	// nextOutputSchema constrains the next reply (the prompt's json_schema format), then clears.
	nextOutputSchema      map[string]any
	activeTurnID          string
	activeRequestToken    string
	activePromptMessageID string
	v2Execution           openCodeExecution
	timeline              []sdk.TimelineEntry
	finishWaiters         []chan error
	turnErr               error // Retain the result for waiters that arrive after dispatch has settled.
	// lastUsage is the token accounting from the most recent turn, for the context ring.
	lastUsage *sdk.AgentUsage
	// lastError is the provider's own text for the most recent failure.
	lastError          string
	terminalErr        error
	eventSubscribers   map[int]func(map[string]any)
	nextSubID          int
	eventCancel        context.CancelFunc
	dispatchCancel     context.CancelFunc
	stopServerWatch    func()
	releaseServer      func() error
	closed             bool
	partTypes          map[string]string
	messageRoles       map[string]string
	materializedText   map[string]string
	closedParts        map[string]bool
	toolIndexByID      map[string]int
	pendingPermissions map[string]*openCodePending
	eventTimelineIndex int
}

func validateOpenCodeProviderOptions(spec ProviderSpec, options map[string]any) error {
	if value := options["agent"]; value != nil {
		if _, ok := value.(string); !ok {
			return invalidProviderOption(spec.ID, "agent", "a string")
		}
	}
	return nil
}

func openCodeProviderAgent(options map[string]any) string {
	agent, _ := options["agent"].(string)
	return strings.TrimSpace(agent)
}

// StartOpenCodeSession starts or attaches to an OpenCode agent session.
func StartOpenCodeSession(cfg LaunchConfig, cmdOverride string) (ManagedSession, error) {
	return startOpenCodeSessionWithArgs(cfg, cmdOverride, nil)
}

func startOpenCodeSessionWithArgs(cfg LaunchConfig, cmdOverride string, commandArgs []string) (ManagedSession, error) {
	if _, _, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig); err != nil {
		return nil, err
	}
	cfg.Env = launchEnvironment(cfg)
	// Preserve only the historical explicit `binary acp` command, not filenames ending in acp.
	// Normal ACP providers are selected by the resolved spec in StartProviderSession.
	if strings.HasSuffix(cmdOverride, " acp") {
		spec := GetProviderSpec("opencode")
		spec.DefaultArgs = append(append([]string{}, commandArgs...), "acp")
		session, err := StartACPSession(cfg, spec, strings.TrimSuffix(cmdOverride, " acp"))
		if err != nil {
			return nil, err
		}
		return session, nil
	}
	urlOverride := strings.TrimSpace(openCodeCatalogEnv(cfg.Env, "OPENCODE_SERVER_URL"))
	if strings.HasPrefix(cmdOverride, "http://") || strings.HasPrefix(cmdOverride, "https://") {
		urlOverride = cmdOverride
	}

	if urlOverride != "" {
		if len(cfg.MCPServers) != 0 {
			return nil, fmt.Errorf("OpenCode session MCP requires an owned server; an external server's directory configuration cannot be changed")
		}
		if err := validateExternalOpenCodeEnvironment(cfg.Env); err != nil {
			return nil, err
		}
		session, err := newHTTPOpenCodeSessionForVersion(cfg, strings.TrimRight(urlOverride, "/"), 2, openCodeCatalogEnv(cfg.Env, "OPENCODE_SERVER_PASSWORD"))
		if err != nil {
			return nil, err
		}
		return session, nil
	}

	// Forward only the configured command tail, not the provider's default verb.
	// A failed native launch never retries a different protocol.
	dedicated := len(cfg.MCPServers) != 0
	var pool *OpenCodePool
	if dedicated {
		pool = NewOpenCodePool(cfg.HomeDir, cmdOverride, commandArgs)
		pool.SetEnv(openCodePoolEnv(cfg.Env))
	} else {
		pool = sharedOpenCodePool(cfg.HomeDir, cmdOverride, commandArgs, openCodePoolEnv(cfg.Env))
	}
	server, err := pool.Acquire(context.Background())
	if err == nil && server != nil {
		var sess *OpenCodeSession
		var sessErr error
		if server.Version == 2 {
			sess, sessErr = newOpenCodeV2SessionWithContext(cfg, server.URL, server.password, dedicated, newOpenCodeSessionContext(cfg))
		} else if dedicated {
			sessErr = fmt.Errorf("scoped MCP requires OpenCode v2")
		} else {
			sess, sessErr = newHTTPOpenCodeSessionForVersion(cfg, server.URL, server.Version, server.password)
		}
		if sessErr != nil {
			if dedicated {
				pool.Shutdown()
			} else {
				_ = pool.Release(server)
			}
			return nil, sessErr
		}
		if dedicated {
			sess.ownedPool = pool
		}
		sess.attachServer(server)
		return sess, nil
	}
	if dedicated {
		pool.Shutdown()
	}
	return nil, err
}

func newHTTPOpenCodeSession(cfg LaunchConfig, baseURL string) (*OpenCodeSession, error) {
	return newHTTPOpenCodeSessionForVersion(cfg, baseURL, 1, "")
}

func newHTTPOpenCodeSessionForVersion(cfg LaunchConfig, baseURL string, version int, password string) (*OpenCodeSession, error) {
	if version == 2 {
		return newOpenCodeV2Session(cfg, baseURL, password)
	}
	if version != 1 {
		return nil, fmt.Errorf("unsupported OpenCode protocol version %d", version)
	}
	client := newOpenCodeHTTPClient(password)
	s := &OpenCodeSession{
		baseURL:          baseURL,
		version:          version,
		httpClient:       client,
		streamHTTPClient: newOpenCodeStreamHTTPClient(password),
		status:           "idle",
		cwd:              cfg.Cwd,
		model:            cfg.Model,
		modelProvider:    cfg.ModelProvider,
		modeID:           cfg.ModeID,
		providerAgent:    openCodeProviderAgent(cfg.ProviderOptions),
		thinking:         cfg.ThinkingOptionID,
		sessionID:        cfg.SessionHandle,
		eventSubscribers: make(map[int]func(map[string]any)),
		partTypes:        make(map[string]string), messageRoles: make(map[string]string),
		materializedText: make(map[string]string), closedParts: make(map[string]bool),
		toolIndexByID: make(map[string]int), pendingPermissions: make(map[string]*openCodePending),
		systemPrompt: cfg.SystemPrompt, mcpServers: cfg.MCPServers, eventTimelineIndex: -1,
	}

	if s.sessionID == "" {
		body, _ := json.Marshal(map[string]any{"cwd": cfg.Cwd})
		resp, err := client.Post(baseURL+"/session", "application/json", bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("opencode create session: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return nil, fmt.Errorf("opencode v1 create session: %s: %s", resp.Status, strings.TrimSpace(string(message)))
		}
		var res map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			return nil, fmt.Errorf("opencode create session: %w", err)
		}
		id, _ := res["id"].(string)
		if id == "" {
			return nil, fmt.Errorf("opencode create session: response has no id")
		}
		s.sessionID = id
	}
	if err := s.initializeControls(context.Background(), cfg); err != nil {
		return nil, err
	}
	s.startEventStream()
	return s, nil
}

func (s *OpenCodeSession) Status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *OpenCodeSession) Timeline() []sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdk.TimelineEntry, len(s.timeline))
	copy(out, s.timeline)
	return out
}

func (s *OpenCodeSession) SeedTimeline(entries []sdk.TimelineEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timeline = make([]sdk.TimelineEntry, len(entries))
	copy(s.timeline, entries)
}

func (s *OpenCodeSession) SetNextOptimisticMessageID(id string) {
	s.mu.Lock()
	s.nextOptimisticMessageID = id
	s.mu.Unlock()
}

// SetNextOutputSchema constrains the next reply to schema.
func (s *OpenCodeSession) SetNextOutputSchema(schema any) error {
	if s.version == 2 {
		return errors.New("OpenCode v2 does not support BySpace structured outputs")
	}
	object, ok := schema.(map[string]any)
	if !ok {
		return errors.New("OpenCode structured outputs require a JSON object schema.")
	}
	s.mu.Lock()
	s.nextOutputSchema = object
	s.mu.Unlock()
	return nil
}

func (s *OpenCodeSession) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastError
}

// TurnToken returns "" for providers without an explicit turn token; the daemon then relies
// on its own turn id comparison.
func (s *OpenCodeSession) TurnToken() string { return "" }

// Usage reports token/cost accounting when the provider exposes it.
// Usage reports the token accounting from the most recent turn.
//
// The composer's context ring reads this; without it an OpenCode agent showed no usage at all
// even though every step reports it.
func (s *OpenCodeSession) Usage(_ context.Context) *sdk.AgentUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastUsage == nil {
		return nil
	}
	usage := *s.lastUsage
	return &usage
}

func (s *OpenCodeSession) StreamSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.timeline)
}

func (s *OpenCodeSession) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != "running" {
		return "", ""
	}
	return s.activeTurnID, ""
}

func (s *OpenCodeSession) LastAssistantText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.timeline) - 1; i >= 0; i-- {
		if s.timeline[i].Item.Type == "assistant_message" {
			return s.timeline[i].Item.Text
		}
	}
	return ""
}

// AppendTimelineItem stores one item in the session's own timeline and returns the entry.
//
// It does not broadcast: the daemon emits the timeline event itself, so a provider cannot re-enter
// its own event loop. The entry deliberately carries no turn id — the daemon uses this for rows that
// belong to no turn, such as the system-error row a failed turn leaves behind.
func (s *OpenCodeSession) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := sdk.TimelineEntry{
		Seq:       len(s.timeline) + 1,
		SeqEnd:    len(s.timeline) + 1,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Item:      sdk.LimitTimelineItemContent(item),
	}
	s.timeline = append(s.timeline, entry)
	return entry
}

func (s *OpenCodeSession) UsesRequestScopedTurnStart() bool {
	return s.version == 2
}

func (s *OpenCodeSession) Prompt(ctx context.Context, message string, images []sdk.ImageContent) error {
	requestToken := sdk.RequestToken(ctx)
	requestMessageID := ""
	if s.version == 2 && requestToken != "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return fmt.Errorf("create OpenCode prompt message ID: %w", err)
		}
		requestMessageID = fmt.Sprintf("msg_byspace_%x", id[:])
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("OpenCode session is closed")
	}
	if s.status == "running" {
		s.mu.Unlock()
		return fmt.Errorf("OpenCode turn is already running")
	}
	s.resetOpenCodeTurnUsageLocked()
	s.turnErr = nil
	s.turnCounter++
	s.activeTurnID = fmt.Sprintf("turn_%d", s.turnCounter)
	s.activeRequestToken = requestToken
	s.activePromptMessageID = requestMessageID
	stop := s.v2Execution.stopping
	verify := s.v2Execution.verify
	if s.version == 2 {
		s.v2Execution.submitted = make(chan struct{})
		s.v2Execution.submitting = true
		s.v2Execution.pending = nil
		s.v2Execution.promptDeliveredSeq = 0
		s.v2Execution.modelStepStartedSeq = 0
		s.v2Execution.startEmitted = false
	}
	turnID := s.activeTurnID
	dispatchCtx, dispatchCancel := context.WithCancel(context.Background())
	s.dispatchCancel = dispatchCancel
	if verify {
		s.v2Execution.turnCtx = dispatchCtx
	}
	s.status = "running"
	optimisticMsgID := takeOptimisticMessageID(&s.nextOptimisticMessageID)
	userEntry := sdk.TimelineEntry{
		Seq: len(s.timeline) + 1, TurnID: s.activeTurnID, Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Item: userMessage(message, optimisticMsgID),
	}
	s.timeline = append(s.timeline, userEntry)
	outputSchema := s.nextOutputSchema
	s.nextOutputSchema = nil
	subs := s.copyOpenCodeSubscribersLocked()
	s.mu.Unlock()
	for _, fn := range subs {
		fn(map[string]any{"type": "turn_start", "turnId": turnID})
	}
	publishOpenCodeTimeline(subs, userEntry.Seq, userEntry.TurnID, userEntry.Item)
	go func() {
		requestCtx, cancel := context.WithTimeout(dispatchCtx, 30*time.Second)
		defer cancel()
		if stop != nil {
			select {
			case <-stop:
			case <-requestCtx.Done():
				s.finishOpenCodeTurnForID(turnID, requestCtx.Err(), false)
				return
			}
		}
		if verify {
			if err := s.prepareReplacement(requestCtx, turnID); err != nil {
				s.finishOpenCodeTurnForID(turnID, err, false)
				return
			}
		}
		if err := s.dispatchOpenCodePrompt(requestCtx, sdk.ChatPromptText(ctx, message), images, openCodePromptOptions{outputSchema: outputSchema, messageID: requestMessageID}); err != nil {
			// A dispatch timeout is a terminal dispatch failure, not permission to leave the turn
			// running forever. A late error still cannot settle a newer turn.
			s.finishOpenCodeTurnForID(turnID, err, false)
		} else if s.version == 2 {
			s.acceptOpenCodePrompt(turnID)
		}
	}()
	return nil
}

func (s *OpenCodeSession) resetOpenCodeTurnUsageLocked() {
	if s.version != 1 || s.lastUsage == nil {
		return
	}
	usage := *s.lastUsage
	usage.TotalCostUSD = 0
	s.lastUsage = &usage
}

func (s *OpenCodeSession) copyOpenCodeSubscribersLocked() []func(map[string]any) {
	subs := make([]func(map[string]any), 0, len(s.eventSubscribers))
	for _, fn := range s.eventSubscribers {
		subs = append(subs, fn)
	}
	return subs
}

func (s *OpenCodeSession) finishOpenCodeTurn(turnErr error, canceled bool) {
	s.mu.Lock()
	turnID := s.activeTurnID
	s.mu.Unlock()
	s.finishOpenCodeTurnForID(turnID, turnErr, canceled)
}

func (s *OpenCodeSession) finishOpenCodeTurnForID(expectedTurnID string, turnErr error, canceled bool) {
	s.mu.Lock()
	turnID := s.activeTurnID
	if turnID == "" || turnID != expectedTurnID {
		s.mu.Unlock()
		return
	}
	if s.dispatchCancel != nil {
		s.dispatchCancel()
		s.dispatchCancel = nil
	}
	s.turnErr = turnErr
	if turnErr != nil {
		s.lastError = turnErr.Error()
	}
	if !s.closed {
		s.status = "idle"
	} else {
		s.status = "closed"
	}
	s.activeTurnID = ""
	s.activeRequestToken = ""
	s.activePromptMessageID = ""
	// Once a replacement has a confirmed terminal projection, later prompts
	// can use normal SSE again. An overlapping stop still needs its own fence.
	if s.v2Execution.turnCtx != nil && !s.v2Execution.submitting && s.v2Execution.stopping == nil && !canceled {
		s.v2Execution.verify = false
	}
	s.v2Execution.endAdmission()
	s.v2Execution.turnCtx = nil
	// Native termination can omit individual permission and question replies.
	pendingIDs := make([]string, 0, len(s.pendingPermissions))
	for id := range s.pendingPermissions {
		pendingIDs = append(pendingIDs, id)
	}
	clear(s.pendingPermissions)
	waiters := s.finishWaiters
	s.finishWaiters = nil
	subs := s.copyOpenCodeSubscribersLocked()
	s.mu.Unlock()
	for _, ch := range waiters {
		ch <- turnErr
		close(ch)
	}
	for _, fn := range subs {
		for _, id := range pendingIDs {
			fn(map[string]any{"type": "permission_resolved", "requestId": id})
		}
		switch {
		case canceled:
			fn(map[string]any{"type": "byspace_turn_canceled", "turnId": turnID, "reason": "Interrupted"})
		case turnErr != nil:
			fn(map[string]any{"type": "byspace_turn_failed", "turnId": turnID, "error": turnErr.Error()})
		default:
			fn(map[string]any{"type": "byspace_turn_completed", "turnId": turnID})
		}
	}
}

func (s *OpenCodeSession) Steer(ctx context.Context, message string, images []sdk.ImageContent) error {
	s.mu.Lock()
	if s.status != "running" || s.activeTurnID == "" {
		s.mu.Unlock()
		return fmt.Errorf("OpenCode has no active turn to steer")
	}
	s.mu.Unlock()
	if err := s.dispatchOpenCodePrompt(ctx, message, images, openCodePromptOptions{delivery: "steer"}); err != nil {
		return err
	}
	s.mu.Lock()
	optimisticMsgID := takeOptimisticMessageID(&s.nextOptimisticMessageID)
	turnID := s.activeTurnID
	entry := sdk.TimelineEntry{Seq: len(s.timeline) + 1, TurnID: turnID, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Item: userMessage(message, optimisticMsgID)}
	s.timeline = append(s.timeline, entry)
	subs := s.copyOpenCodeSubscribersLocked()
	s.mu.Unlock()
	publishOpenCodeTimeline(subs, entry.Seq, turnID, entry.Item)
	return nil
}

func (s *OpenCodeSession) Abort(ctx context.Context) error {
	s.mu.Lock()
	sid := s.sessionID
	// Bind the native interrupt and local cleanup to the turn that was active when Abort began.
	// A slow HTTP response must not cancel a turn started after the native idle event.
	expectedTurnID := s.activeTurnID
	endpoint := s.baseURL + "/session/" + url.PathEscape(sid) + "/abort"
	if s.version == 2 {
		if expectedTurnID == "" {
			s.mu.Unlock()
			return nil
		}
		if s.v2Execution.stopping != nil {
			s.mu.Unlock()
			return fmt.Errorf("OpenCode interrupt already in progress")
		}
		stop := make(chan struct{})
		s.v2Execution.stopping = stop
		defer func() { s.mu.Lock(); s.v2Execution.stopping = nil; close(stop); s.mu.Unlock() }()
		if submitted := s.v2Execution.submitted; submitted != nil {
			s.mu.Unlock()
			select {
			case <-submitted:
			case <-ctx.Done():
				return ctx.Err()
			}
			s.mu.Lock()
			if expectedTurnID != s.activeTurnID {
				s.mu.Unlock()
				return nil
			}
		}
		// Native interrupt is session-wide. A replacement must await its response
		// and native inactivity even if SSE releases this turn first.
		s.v2Execution.verify = true
		endpoint = s.baseURL + "/api/session/" + url.PathEscape(sid) + "/interrupt"
	}
	s.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("opencode interrupt: %s", resp.Status)
	}

	s.mu.Lock()
	if expectedTurnID == "" || s.activeTurnID != expectedTurnID {
		s.mu.Unlock()
		return nil
	}
	for _, index := range failRunningToolCalls(s.timeline, "Interrupted") {
		entry := &s.timeline[index]
		if entry.SeqEnd == 0 {
			entry.SeqEnd = entry.Seq
		}
	}
	s.mu.Unlock()
	s.finishOpenCodeTurnForID(expectedTurnID, nil, true)
	return nil
}

func (s *OpenCodeSession) WaitForFinish(ctx context.Context) error {
	s.mu.Lock()
	if s.terminalErr != nil {
		err := s.terminalErr
		s.mu.Unlock()
		return err
	}
	if s.status != "running" {
		err := s.turnErr
		s.mu.Unlock()
		return err
	}
	ch := make(chan error, 1)
	s.finishWaiters = append(s.finishWaiters, ch)
	s.mu.Unlock()

	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *OpenCodeSession) ArchiveNative(ctx context.Context, archived bool) error {
	s.mu.Lock()
	sid, cwd := s.sessionID, s.cwd
	endpoint := s.baseURL + "/session/" + url.PathEscape(sid)
	if s.version == 2 {
		endpoint = s.baseURL + "/api/session/" + url.PathEscape(sid)
	}
	s.mu.Unlock()
	var body map[string]any
	if s.version == 2 {
		body = map[string]any{"archived": archived}
	} else {
		archivedAt := int64(0)
		if archived {
			archivedAt = time.Now().UnixMilli()
		}
		body = map[string]any{"time": map[string]any{"archived": archivedAt}}
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, endpoint+openCodeSessionQuery(s.version, cwd), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("opencode archive: %s: %s", resp.Status, strings.TrimSpace(string(message)))
	}
	return nil
}

func (s *OpenCodeSession) Capabilities() sdk.AgentCapabilities {
	return capabilitiesForProtocol("opencode-http")
}

func (s *OpenCodeSession) GetState(ctx context.Context) (*sdk.SessionState, error) {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if s.version == 2 {
		if err := s.refreshV2Controls(ctx); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := &sdk.SessionState{
		SessionID:     s.sessionID,
		ThinkingLevel: s.thinking,
		ModeID:        s.modeID,
		IsStreaming:   s.status == "running",
	}
	if s.model != "" {
		state.Model = &sdk.Model{Provider: s.modelProvider, ID: s.model}
	}
	return state, nil
}

func (s *OpenCodeSession) SetModel(ctx context.Context, provider, modelID string) (*sdk.Model, error) {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if s.version == 2 {
		return s.setV2Model(ctx, provider, modelID)
	}
	return s.setV1Model(ctx, provider, modelID)
}

func (s *OpenCodeSession) SetMode(ctx context.Context, modeID string) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if s.version == 2 {
		return s.setV2Mode(ctx, modeID)
	}
	return s.setV1Mode(ctx, modeID)
}

func (s *OpenCodeSession) SetThinkingLevel(ctx context.Context, level string) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if s.version == 2 {
		return s.setV2Thinking(ctx, level)
	}
	return s.setV1Thinking(ctx, level)
}

// GetCommands asks the server for the commands it knows.
//
// OpenCode keeps the list server-side (built-ins, project commands and skills), so a hardcoded
// answer hid every project command. The static list below is only the fallback when the server
// cannot answer.
func (s *OpenCodeSession) GetCommands(ctx context.Context) ([]sdk.SlashCommand, error) {
	if commands := s.listCommandsFromServer(ctx); len(commands) > 0 {
		return commands, nil
	}
	return []sdk.SlashCommand{
		{Name: "compact", Description: "Compact session", Source: "builtin"},
	}, nil
}

func (s *OpenCodeSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.pendingPermissions))
	for _, request := range s.pendingPermissions {
		out = append(out, request.card)
	}
	return out
}

func (s *OpenCodeSession) RespondToPermission(requestID string, response map[string]any) error {
	return s.respondToOpenCodePermission(requestID, response)
}

func (s *OpenCodeSession) ListSubagents(parentAgentID string) []sdk.SubagentDescriptor {
	s.mu.Lock()
	sid, cwd, base, version, client := s.sessionID, s.cwd, s.baseURL, s.version, s.httpClient
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var sessions []map[string]any
	if version == 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/session?directory="+url.QueryEscape(cwd), nil)
		if err != nil {
			return []sdk.SubagentDescriptor{}
		}
		resp, err := client.Do(req)
		if err != nil {
			return []sdk.SubagentDescriptor{}
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return []sdk.SubagentDescriptor{}
		}
		var payload any
		if json.NewDecoder(resp.Body).Decode(&payload) != nil {
			return []sdk.SubagentDescriptor{}
		}
		rows, _ := payload.([]any)
		if object, ok := payload.(map[string]any); ok {
			rows, _ = object["data"].([]any)
		}
		for _, raw := range rows {
			if row, ok := raw.(map[string]any); ok {
				sessions = append(sessions, row)
			}
		}
	} else {
		visited := map[string]bool{sid: true}
		var discover func(string)
		discover = func(parent string) {
			if visited[parent] {
				return
			}
			visited[parent] = true
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/session/"+url.PathEscape(parent)+"/children?directory="+url.QueryEscape(cwd), nil)
			if err != nil {
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			if resp.StatusCode >= 400 {
				resp.Body.Close()
				return
			}
			var rows []map[string]any
			decodeErr := json.NewDecoder(resp.Body).Decode(&rows)
			resp.Body.Close()
			if decodeErr != nil {
				return
			}
			for _, row := range rows {
				id := openCodeString(row["id"])
				if id == "" || visited[id] {
					continue
				}
				row["parentID"] = parent
				sessions = append(sessions, row)
				discover(id)
			}
		}
		discover(sid)
	}
	var active map[string]json.RawMessage
	if version == 2 {
		if err := s.readV2State(ctx, "active", &active); err != nil {
			active = nil
		}
	}
	reachable := map[string]bool{sid: true}
	parents := map[string]string{}
	for {
		changed := false
		for _, row := range sessions {
			id, parent := openCodeString(row["id"]), openCodeParentID(row)
			if id != "" && reachable[parent] && !reachable[id] {
				parents[id] = parent
				reachable[id] = true
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	result := make([]sdk.SubagentDescriptor, 0, len(sessions))
	for _, child := range sessions {
		id := openCodeString(child["id"])
		parent := openCodeParentID(child)
		if id == "" || !reachable[id] || parents[id] == "" {
			continue
		}
		parentSubagentID := parent
		if parent == sid {
			parentSubagentID = ""
		}
		title := openCodeString(child["title"])
		status := openCodeString(child["status"])
		if status == "" {
			status = openCodeString(mapStringMap(child["status"])["type"])
		}
		if status == "" {
			status = openCodeString(child["outcome"])
		}
		if status == "" && openCodeSessionCompleted(child) {
			status = "completed"
		}
		if status == "" {
			status = "running"
		}
		if status == "busy" {
			status = "running"
		}
		if status == "succeeded" {
			status = "completed"
		}
		if status == "interrupted" {
			status = "canceled"
		}
		if status == "error" {
			status = "failed"
		}
		if status == "idle" && openCodeSessionCompleted(child) {
			status = "completed"
		}
		if status != "running" && status != "completed" && status != "failed" && status != "canceled" {
			status = "running"
		}
		if active != nil {
			// Only a successful active snapshot can confirm inactivity; metadata can
			// lack a terminal timestamp or retain a stale busy status after completion.
			_, running := active[id]
			switch {
			case running:
				status = "running"
			case openCodeString(child["outcome"]) == "failed":
				status = "failed"
			case openCodeString(child["outcome"]) == "interrupted":
				status = "canceled"
			case status == "running":
				status = "completed"
			}
		}
		childCwd := openCodeString(child["directory"])
		if childCwd == "" {
			childCwd = cwd
		}
		timing, _ := child["time"].(map[string]any)
		createdAt := openCodeTimeField(timing, "created")
		updatedAt := openCodeTimeField(timing, "updated", "created")
		descriptor := sdk.SubagentDescriptor{ID: id, ParentAgentID: parentAgentID, Provider: "opencode", Title: &title, Status: status, CreatedAt: createdAt, UpdatedAt: updatedAt, Cwd: &childCwd, SessionID: id}
		if parentSubagentID != "" {
			descriptor.ParentSubagentID = &parentSubagentID
		}
		applyOpenCodeSubagentFacts(child, &descriptor)
		if version == 2 {
			s.addOpenCodeSubagentFacts(ctx, id, childCwd, &descriptor)
		} else {
			descriptor.Subtitle = sdk.BuildSubagentSubtitle(descriptor.Kind, descriptor.Model, descriptor.Effort, descriptor.TotalTokens)
		}
		result = append(result, descriptor)
	}
	return result
}

func mapStringMap(value any) map[string]any { result, _ := value.(map[string]any); return result }

func openCodeSessionCompleted(session map[string]any) bool {
	timing, _ := session["time"].(map[string]any)
	_, completed := timing["completed"]
	return completed
}

func (s *OpenCodeSession) addOpenCodeSubagentFacts(ctx context.Context, sessionID, cwd string, descriptor *sdk.SubagentDescriptor) {
	endpoint := s.baseURL + "/api/session/" + url.PathEscape(sessionID) + "/message" + openCodeSessionQuery(2, cwd)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return
	}
	var payload any
	if json.NewDecoder(resp.Body).Decode(&payload) != nil {
		return
	}
	messages, _ := payload.([]any)
	if object, _ := payload.(map[string]any); object != nil {
		messages, _ = object["data"].([]any)
	}
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		info, _ := message["info"].(map[string]any)
		if info != nil {
			if openCodeString(info["role"]) == "assistant" {
				applyOpenCodeSubagentFacts(info, descriptor)
			}
		} else if openCodeString(message["type"]) == "assistant" {
			applyOpenCodeSubagentFacts(message, descriptor)
		}
	}
	descriptor.Subtitle = sdk.BuildSubagentSubtitle(descriptor.Kind, descriptor.Model, descriptor.Effort, descriptor.TotalTokens)
}

func applyOpenCodeSubagentFacts(message map[string]any, descriptor *sdk.SubagentDescriptor) {
	if agent := openCodeString(message["agent"]); agent != "" {
		descriptor.Kind = &agent
	}
	if model, _ := message["model"].(map[string]any); model != nil {
		if id := openCodeString(model["id"]); id != "" {
			descriptor.Model = &id
		}
		if variant := openCodeString(model["variant"]); variant != "" && variant != "default" {
			descriptor.Effort = &variant
		}
	}
	if tokens, _ := message["tokens"].(map[string]any); tokens != nil {
		total := 0
		for _, key := range []string{"input", "output", "reasoning"} {
			value, _ := numericParam(tokens, key)
			total += value
		}
		if cache, _ := tokens["cache"].(map[string]any); cache != nil {
			for _, key := range []string{"read", "write"} {
				value, _ := numericParam(cache, key)
				total += value
			}
		}
		total64 := int64(total)
		descriptor.TotalTokens = &total64
	}
}

func (s *OpenCodeSession) GetSubagent(parentAgentID, subagentID string) (sdk.SubagentDescriptor, bool) {
	for _, subagent := range s.ListSubagents(parentAgentID) {
		if subagent.ID == subagentID {
			return subagent, true
		}
	}
	return sdk.SubagentDescriptor{}, false
}

func (s *OpenCodeSession) OnEvent(fn func(map[string]any)) func() {
	s.mu.Lock()
	id := s.nextSubID
	s.nextSubID++
	s.eventSubscribers[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.eventSubscribers, id)
		s.mu.Unlock()
	}
}

func (s *OpenCodeSession) attachServer(server *OpenCodeServer) {
	if s == nil || server == nil {
		return
	}
	release := func() error {
		if server.pool == nil {
			return nil
		}
		return server.pool.Release(server)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = release()
		return
	}
	prevStop := s.stopServerWatch
	s.stopServerWatch = nil
	prevRelease := s.releaseServer
	s.releaseServer = nil
	s.mu.Unlock()
	if prevStop != nil {
		prevStop()
	}
	if prevRelease != nil {
		_ = prevRelease()
	}

	stop := server.OnExit(func(err error) { s.handleServerExitFrom(server, err) })

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		stop()
		_ = release()
		return
	}
	s.stopServerWatch = stop
	s.pool = server.pool
	s.serverGeneration = server.generation
	if server.pool != nil {
		s.releaseServer = release
	}
	s.mu.Unlock()
}

func (s *OpenCodeSession) handleServerExit(exitErr error) {
	s.handleServerExitFrom(nil, exitErr)
}

func (s *OpenCodeSession) handleServerExitFrom(server *OpenCodeServer, exitErr error) {
	s.mu.Lock()
	if s.closed || (server != nil && s.serverGeneration != server.generation) {
		s.mu.Unlock()
		return
	}
	pool := s.pool
	if pool == nil || server == nil {
		errMsg := "opencode server exited"
		if exitErr != nil {
			errMsg = fmt.Sprintf("opencode server exited: %v", exitErr)
		}
		s.closed, s.status, s.lastError = true, "closed", errMsg
		s.terminalErr = errors.New(errMsg)
		s.activeTurnID = ""
		clear(s.pendingPermissions)
		waiters := s.finishWaiters
		s.finishWaiters = nil
		subs := s.copyOpenCodeSubscribersLocked()
		eventCancel := s.eventCancel
		s.eventCancel = nil
		dispatchCancel := s.dispatchCancel
		s.dispatchCancel = nil
		s.stopServerWatch = nil
		releaseServer := s.releaseServer
		s.releaseServer = nil
		s.mu.Unlock()
		if eventCancel != nil {
			eventCancel()
		}
		if dispatchCancel != nil {
			dispatchCancel()
		}
		if releaseServer != nil {
			_ = releaseServer()
		}
		_ = s.releaseOpenCodeContext()
		for _, ch := range waiters {
			ch <- s.terminalErr
			close(ch)
		}
		for _, fn := range subs {
			fn(map[string]any{"type": "process_exit", "error": errMsg})
		}
		return
	}
	streamCancel := s.eventCancel
	s.eventCancel = nil
	s.streamGeneration++
	s.stopServerWatch = nil
	releaseServer := s.releaseServer
	s.releaseServer = nil
	s.mu.Unlock()
	if streamCancel != nil {
		streamCancel()
	}
	if releaseServer != nil {
		_ = releaseServer()
	}
	go s.recoverOpenCodeServer(pool)
}

func (s *OpenCodeSession) recoverOpenCodeServer(pool *OpenCodePool) {
	for {
		s.mu.Lock()
		closed, sessionID := s.closed, s.sessionID
		s.mu.Unlock()
		if closed {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), OpenCodeServerStartupTimeout)
		server, err := pool.Acquire(ctx)
		if err == nil && server != nil {
			releaseAbandoned := func() {
				if server.pool != nil {
					_ = server.pool.Release(server)
				}
			}
			client := newOpenCodeHTTPClient(server.password)
			probePath := "/session/" + url.PathEscape(sessionID)
			if server.Version == 2 {
				probePath = "/api/session/" + url.PathEscape(sessionID)
			}
			ready := false
			request, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+probePath, nil)
			if requestErr == nil {
				response, probeErr := client.Do(request)
				if probeErr == nil {
					response.Body.Close()
					if response.StatusCode == http.StatusOK {
						s.controlMu.Lock()
						s.mu.Lock()
						if !s.closed {
							s.baseURL, s.version, s.httpClient = server.URL, server.Version, client
							s.streamHTTPClient = newOpenCodeStreamHTTPClient(server.password)
							s.mu.Unlock()
							if server.Version == 2 {
								configureErr := s.configureV2(ctx)
								if configureErr == nil {
									configureErr = s.refreshV2Controls(ctx)
								}
								if configureErr != nil {
									s.controlMu.Unlock()
									releaseAbandoned()
									cancel()
									time.Sleep(time.Second)
									continue
								}
							}
							s.controlMu.Unlock()
							s.attachServer(server)
							s.startEventStream()
							_, _ = s.replayOpenCodeHistory(ctx, sessionID)
							if s.version == 2 {
								s.recoverOpenCodeApprovals(ctx)
							}
							ready = true
							cancel()
							return
						}
						s.mu.Unlock()
						s.controlMu.Unlock()
					}
				}
			}
			if !ready {
				releaseAbandoned()
			}
		}
		cancel()
		time.Sleep(time.Second)
	}
}

func (s *OpenCodeSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.status = "closed"
	turnID := s.activeTurnID
	if turnID == "" {
		clear(s.pendingPermissions)
	}
	cmd := s.cmd
	eventCancel := s.eventCancel
	s.eventCancel = nil
	stopServerWatch := s.stopServerWatch
	releaseServer := s.releaseServer
	s.releaseServer = nil
	s.stopServerWatch = nil
	s.mu.Unlock()
	if stopServerWatch != nil {
		stopServerWatch()
	}
	if eventCancel != nil {
		eventCancel()
	}
	s.finishOpenCodeTurnForID(turnID, fmt.Errorf("OpenCode session is closed"), false)
	s.mu.Lock()
	s.eventSubscribers = make(map[int]func(map[string]any))
	s.mu.Unlock()
	contextErr := s.releaseOpenCodeContext()
	if releaseServer != nil {
		contextErr = errors.Join(contextErr, releaseServer())
	}
	if s.ownedPool != nil {
		s.ownedPool.Shutdown()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	return contextErr
}

// ConversationFSRewind reports what this provider can rewind.
//
// OpenCode's revert restores the conversation and the files the session changed, so both are true.
func (s *OpenCodeSession) RewindCapabilities() RewindCapabilities {
	if s.version == 2 {
		return RewindCapabilities{Conversation: true, Both: true}
	}
	return RewindCapabilities{Both: true}
}

// Rewind reverts the conversation to a message.
//
// Ported from opencode/rewind.ts: `session.revert` with the message id. OpenCode keeps unrevert available only until a
// later prompt triggers its cleanup, which permanently drops the reverted messages, so there is nothing to undo here
// even if a caller asks.
func (s *OpenCodeSession) RewindConversation(ctx context.Context, messageID string) error {
	return s.RewindConversationMode(ctx, messageID, "both")
}

// RewindConversationMode keeps v2 conversation-only rewinds from touching files.
// The native revert endpoint cannot restore files without changing conversation history.
func (s *OpenCodeSession) RewindConversationMode(ctx context.Context, messageID, mode string) error {
	if mode == "files" {
		return sdk.RewindRefused{Err: errors.New("OpenCode does not support files-only rewind")}
	}
	trimmed := strings.TrimSpace(messageID)
	if trimmed == "" {
		return sdk.RewindRefused{Err: errors.New("rewind needs a message id")}
	}
	s.mu.Lock()
	sid := s.sessionID
	base := s.baseURL
	s.mu.Unlock()
	if sid == "" {
		return sdk.RewindRefused{Err: errors.New("rewind needs a session")}
	}
	resolved, err := s.resolveOpenCodeMessageID(ctx, trimmed)
	if err != nil {
		return sdk.RewindRefused{Err: err}
	}
	trimmed = resolved
	if s.version == 2 {
		if err := s.postOpenCodeV2(ctx, "/api/session/"+url.PathEscape(sid)+"/revert/stage", map[string]any{"messageID": trimmed, "files": mode == "both"}); err != nil {
			return err
		}
		if err := s.postOpenCodeV2(ctx, "/api/session/"+url.PathEscape(sid)+"/revert/commit", map[string]any{}); err != nil {
			return err
		}
		s.mu.Lock()
		s.status = "idle"
		s.mu.Unlock()
		return nil
	}

	if mode == "conversation" {
		return errors.New("OpenCode v1 does not support conversation-only rewind")
	}
	s.mu.Lock()
	directory := s.cwd
	s.mu.Unlock()
	body, err := json.Marshal(map[string]any{"messageID": trimmed, "directory": directory})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/session/"+sid+"/revert", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")

	response, err := s.httpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("opencode revert failed (%d): %s", response.StatusCode, strings.TrimSpace(string(raw)))
	}

	// The reverted messages are gone, so the transcript the client holds is wrong until it is re-read.
	s.mu.Lock()
	s.status = "idle"
	s.mu.Unlock()
	return nil
}

func (s *OpenCodeSession) RewindFiles(context.Context, string) error {
	return errors.New("OpenCode does not support files-only rewind")
}

func (s *OpenCodeSession) resolveOpenCodeMessageID(ctx context.Context, messageID string) (string, error) {
	lookup := func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, entry := range s.timeline {
			item := entry.Item
			if item.Type != "user_message" || (item.MessageID != messageID && item.OptimisticMessageID != messageID) {
				continue
			}
			if item.MessageID != "" && item.MessageID != item.OptimisticMessageID {
				return item.MessageID
			}
		}
		return ""
	}
	if resolved := lookup(); resolved != "" {
		return resolved, nil
	}
	s.mu.Lock()
	sessionID := s.sessionID
	s.mu.Unlock()
	if _, err := s.replayOpenCodeHistory(ctx, sessionID); err != nil {
		return "", err
	}
	if resolved := lookup(); resolved != "" {
		return resolved, nil
	}
	return messageID, nil
}

// TreeEntryForMessage maps a message id to the provider's own reference.
//
// OpenCode addresses messages by id directly, so the mapping is the identity. The pi session needs a translation
// because its rewind goes through a tree whose entries are not message ids.
func (s *OpenCodeSession) TreeEntryForMessage(messageID string) (string, bool) {
	trimmed := strings.TrimSpace(messageID)
	return trimmed, trimmed != ""
}

// openCodeUsageFromParts reads the token accounting the turn's step-finish parts carry.
//
// OpenCode reports it per step: fresh input, output, reasoning and the two cache buckets. The
// context ring's "used" is their sum — reading only `input` showed a long conversation as nearly
// empty — and the cost accumulates across steps.
func openCodeUsageFromParts(parts []any) *sdk.AgentUsage {
	usage := &sdk.AgentUsage{}
	seen := false
	for _, raw := range parts {
		part, ok := raw.(map[string]any)
		if !ok || part["type"] != "step-finish" {
			continue
		}
		tokens, _ := part["tokens"].(map[string]any)
		cache, _ := tokens["cache"].(map[string]any)
		used := intField(tokens, "input") + intField(tokens, "output") +
			intField(tokens, "reasoning") + intField(cache, "read") + intField(cache, "write")
		if used == 0 {
			continue
		}
		seen = true
		usage.InputTokens = intField(tokens, "input")
		usage.CachedInputTokens = intField(cache, "read")
		usage.OutputTokens = intField(tokens, "output")
		usage.ContextWindowUsedTokens = &used
		if cost, ok := part["cost"].(float64); ok {
			usage.TotalCostUSD += cost
		}
	}
	if !seen {
		return nil
	}
	return usage
}

// listCommandsFromServer reads GET /command, which returns the commands for one directory.
func (s *OpenCodeSession) listCommandsFromServer(ctx context.Context) []sdk.SlashCommand {
	s.mu.Lock()
	baseURL := s.baseURL
	cwd := s.cwd
	path := "/command"
	if s.version == 2 {
		path = "/api/command"
	}
	s.mu.Unlock()
	if baseURL == "" {
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil
	}
	if query := openCodeLocationQuery(s.version, cwd); query != "" {
		request.URL.RawQuery = strings.TrimPrefix(query, "?")
	}
	resp, err := s.httpClient.Do(request)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	type commandEntry struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Hints       []string `json:"hints"`
		Source      string   `json:"source"`
	}
	var entries []commandEntry
	if s.version == 2 {
		var envelope struct {
			Data []commandEntry `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
			return nil
		}
		entries = envelope.Data
	} else if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil
	}
	out := make([]sdk.SlashCommand, 0, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.Name) == "" {
			continue
		}
		kind := "command"
		if entry.Source == "skill" {
			kind = "skill"
		}
		out = append(out, sdk.SlashCommand{
			Name:         entry.Name,
			Description:  entry.Description,
			ArgumentHint: strings.Join(entry.Hints, " "),
			Kind:         kind,
			Source:       entry.Source,
		})
	}
	skills := s.listSkillsFromServer(ctx)
	if len(skills) > 0 {
		// /command also reports skills on some OpenCode versions. Once the native
		// /skill inventory answers, it is authoritative and carries the scope/path
		// metadata that the command projection cannot provide.
		commands := out[:0]
		for _, command := range out {
			if command.Kind != "skill" && command.Source != "skill" {
				commands = append(commands, command)
			}
		}
		out = commands
	}
	return append(out, skills...)
}

// openCodePoolEnv removes per-session identity and authority from helper processes.
// The remaining process configuration forms the pool key; unlike native session
// context, it never gets sent to a remote server.
func openCodePoolEnv(env []string) map[string]string {
	if env == nil {
		return nil
	}
	// Every client that can attach to the shared server must derive the same
	// PATH, whether it came through session startup or catalog/history probing.
	env = execres.AppendStandardDirs(env)
	out := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(key) == "" {
			continue
		}
		switch strings.ToUpper(key) {
		case "BYSPACE_AGENT_ID", "BYSPACE_AGENT_CWD", "BYSPACE_AGENT_CREDENTIAL", "BYSPACE_SUBAGENT_REPORT_TOKEN", "BYSPACE_SUBAGENT_REPORT_URL":
			continue
		}
		out[key] = value
	}
	return out
}
