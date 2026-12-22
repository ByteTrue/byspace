package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/proc"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/home"
)

func acpAutoAcceptEnabled(cfg LaunchConfig) bool {
	if configured, exists := cfg.ProviderOptions[acpAutoAcceptFeatureID]; exists {
		enabled, _ := configured.(bool)
		return enabled
	}
	enabled, _ := cfg.FeatureValues[acpAutoAcceptFeatureID].(bool)
	return enabled
}

// ErrACPTurnCanceled distinguishes a provider-cancelled turn from a wait deadline.
var ErrACPTurnCanceled = errors.New("ACP turn cancelled")

// ACPSession hosts any Agent Client Protocol (ACP) JSON-RPC 2.0 agent
// (Copilot, Cursor, Kimi, Kiro, Trae, or any custom ACP binary a user connects).
const (
	copilotAgentModeID      = "https://agentclientprotocol.com/protocol/session-modes#agent"
	copilotAutopilotModeID  = "https://agentclientprotocol.com/protocol/session-modes#autopilot"
	copilotAllowAllModeID   = "allow-all"
	copilotAllowAllConfigID = "allow_all"
	acpAutoAcceptFeatureID  = "auto_accept"
)

type ACPSession struct {
	idleActivity nativeIdleActivity
	provider     string
	cmd          *exec.Cmd
	stdin        io.WriteCloser

	writeMu          sync.Mutex
	gooseSelectionMu sync.Mutex
	nextID           atomic.Int64

	// acpTerminals holds the commands the agent asked the client to run (reverse terminal).
	acpTerminals   map[string]*acpTerminal
	acpTerminalsMu sync.Mutex

	mu        sync.Mutex
	pending   map[int64]chan map[string]any
	status    string
	sessionID string
	// lastUsage is the token accounting from the most recent prompt, for the context ring.
	lastUsage *sdk.AgentUsage
	// lastError is the provider's own text for the most recent failure.
	lastError               string
	cwd                     string
	model                   string
	modeID                  string
	thinking                string
	autoAccept              bool
	hermesFullAccess        bool
	antigravity             antigravityTurnState
	turnCounter             int
	nextOptimisticMessageID string
	activeTurnID            string
	activeTextIdx           int
	activeThinkIdx          int
	activeUserTextIdx       int
	activeUserMessageID     string
	streamSeq               int
	frames                  *sdk.StreamFrames
	emitMu                  sync.Mutex
	timeline                []sdk.TimelineEntry
	toolIndexByID           map[string]int
	mcpServerNames          []string
	commands                []sdk.SlashCommand
	// commandsUpdatedAt is when the agent last published part of its command inventory, and
	// commandsSettled records that the first listing already waited for it. ACP agents publish in
	// batches, so a read right after startup returns one batch and none of the skills.
	commandsUpdatedAt            time.Time
	commandsSettled              bool
	pendingPermissions           map[string]map[string]any
	permissionRPCIDs             map[string]any
	permissionTurns              map[string]string
	elicitationForms             map[string]acpForm
	finishWaiters                []chan error
	finishErr                    error
	promptCancel                 context.CancelFunc
	promptSent                   chan struct{}
	interruptTurnID              string
	eventSubscribers             map[int]func(map[string]any)
	nextSubID                    int
	closed                       bool
	delivering                   int
	deliveryCond                 *sync.Cond
	beforeEventDelivery          func() // test gate for the terminal snapshot/delivery handoff
	closeRequested               bool
	agentCapabilities            map[string]any
	configOptions                []any
	negotiatedSelections         map[string]string
	negotiatedSelectionRevisions map[string]uint64
	nextNegotiatedRevision       uint64
	nativeModels                 []sdk.Model
	nativeModes                  []ModeDefinition
	nativeModesProvided          bool
	waitDone                     chan struct{}
	currentTitle                 string
	lastActivityAt               string
	importHistory                *acpImportHistory
	diagnostics                  *acpDiagnostics
	processErr                   error
	agy                          *agySubagents
	loadReplay                   *antigravityLoadReplay
	loadReplayEndsAtResponse     bool
}

// ACPStartupStage identifies the startup operation that failed.
type ACPStartupStage string

const (
	ACPStartupLaunch     ACPStartupStage = "launch"
	ACPStartupInitialize ACPStartupStage = "initialize"
	ACPStartupSession    ACPStartupStage = "session"
)

// ACPStartupError preserves the failed stage for diagnostics without changing the native error text.
type ACPStartupError struct {
	Stage ACPStartupStage
	Err   error
}

func (e *ACPStartupError) Error() string { return e.Err.Error() }
func (e *ACPStartupError) Unwrap() error { return e.Err }

// StartACPSession spawns an ACP agent process and completes `initialize` + `session/new` (or `session/load`).
func StartACPSession(cfg LaunchConfig, spec ProviderSpec, cmdOverride string) (*ACPSession, error) {
	session, err := startACPSessionWithNegotiationTimeout(context.Background(), 3*time.Second, cfg, spec, cmdOverride)
	if err == nil && spec.ID == "mistral-vibe" {
		// Catalog probes need only selectors; interactive sessions must also be ready to
		// publish Vibe's delayed command/skill inventory before the composer opens.
		session.settleCommands(context.Background())
	}
	return session, err
}

func startACPSession(ctx context.Context, cfg LaunchConfig, spec ProviderSpec, cmdOverride string) (*ACPSession, error) {
	return startACPSessionWithNegotiationTimeout(ctx, 0, cfg, spec, cmdOverride)
}

func startACPSessionWithNegotiationTimeout(ctx context.Context, negotiationTimeout time.Duration, cfg LaunchConfig, spec ProviderSpec, cmdOverride string) (*ACPSession, error) {
	if _, _, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig); err != nil {
		return nil, &ACPStartupError{Stage: ACPStartupLaunch, Err: err}
	}
	if cfg.SessionHandle != "" && strings.TrimSpace(cfg.SessionHandle) == "" {
		return nil, &ACPStartupError{Stage: ACPStartupSession, Err: errors.New("ACP session handle is blank")}
	}
	bin := strings.TrimSpace(cmdOverride)
	args := append([]string(nil), spec.DefaultArgs...)
	if bin == "" {
		bin = spec.Binary
	}
	// OpenCode accepts the historical command string `opencode acp`; only its executable
	// participates in lookup. Other overrides keep their complete argument tail in cfg.
	if spec.ID == "opencode" && strings.HasSuffix(bin, " acp") {
		args = []string{"acp"}
		bin = strings.TrimSuffix(bin, " acp")
	}
	env := launchEnvironment(cfg)
	if resolved := execres.LookupEnv(bin, env); resolved != "" {
		bin = resolved
	}

	cmd := proc.Command(bin, args...)
	if cfg.Cwd != "" {
		cmd.Dir = cfg.Cwd
	}
	cmd.Env = home.ProviderProcessEnv(env)
	cmd.Env = execres.AppendStandardDirs(cmd.Env)
	if isAntigravity(spec.ID) {
		if _, err := checkAgyVersion(ctx, bin, args, cmd.Env, cfg.Cwd); err != nil {
			return nil, &ACPStartupError{Stage: ACPStartupLaunch, Err: err}
		}
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, &ACPStartupError{Stage: ACPStartupLaunch, Err: err}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, &ACPStartupError{Stage: ACPStartupLaunch, Err: err}
	}
	diagnostics := newACPDiagnostics(cmd.Env)
	cmd.Stderr = diagnostics
	if err := cmd.Start(); err != nil {
		return nil, &ACPStartupError{Stage: ACPStartupLaunch, Err: err}
	}
	// Executable discovery can probe several candidates. Keep the interactive negotiation budget
	// intact by starting it only after the process has launched.
	if negotiationTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, negotiationTimeout)
		defer cancel()
	}

	s := &ACPSession{
		provider:           spec.ID,
		cmd:                cmd,
		stdin:              stdin,
		pending:            make(map[int64]chan map[string]any),
		status:             "idle",
		cwd:                cfg.Cwd,
		model:              cfg.Model,
		modeID:             cfg.ModeID,
		thinking:           cfg.ThinkingOptionID,
		autoAccept:         acpAutoAcceptEnabled(cfg),
		activeTextIdx:      -1,
		activeThinkIdx:     -1,
		activeUserTextIdx:  -1,
		toolIndexByID:      make(map[string]int),
		mcpServerNames:     acpMCPServerNames(cfg.MCPServers),
		pendingPermissions: make(map[string]map[string]any),
		permissionRPCIDs:   make(map[string]any),
		eventSubscribers:   make(map[int]func(map[string]any)),
		waitDone:           make(chan struct{}),
		diagnostics:        diagnostics,
	}
	go s.waitForProcess()
	s.frames = sdk.NewStreamFrames(s.flushFramesOnTimer)
	go s.readLoop(stdout)

	failStart := func(stage ACPStartupStage, err error) (*ACPSession, error) {
		_ = s.Close()
		return nil, &ACPStartupError{Stage: stage, Err: s.withDiagnostics(err)}
	}
	initializeResult, err := s.rpcCall(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": acpProviderClientCapabilities(cfg.Provider, cfg.ProviderConfig),
	})
	if err != nil {
		return failStart(ACPStartupInitialize, fmt.Errorf("acp initialize: %w", err))
	}
	s.agentCapabilities, _ = initializeResult["agentCapabilities"].(map[string]any)
	if cfg.HandoffContext != "" {
		promptCapabilities, _ := s.agentCapabilities["promptCapabilities"].(map[string]any)
		if promptCapabilities["embeddedContext"] != true {
			return failStart(ACPStartupInitialize, fmt.Errorf("ACP provider cannot receive private chat history: embedded context is unsupported"))
		}
	}
	s.configureAntigravityReplay(initializeResult)
	mcpServers, err := normalizeACPMCPServers(cfg.MCPServers)
	if err != nil {
		return failStart(ACPStartupSession, err)
	}

	openParams := map[string]any{"cwd": cfg.Cwd, "mcpServers": mcpServers}
	if isAntigravity(spec.ID) {
		if metadata := agySessionMetadata(initializeResult, cfg.SystemPrompt); metadata != nil {
			openParams["_meta"] = metadata
		}
	}
	if cfg.SessionHandle != "" {
		method, err := acpResumeMethod(s.agentCapabilities)
		if err != nil {
			return failStart(ACPStartupSession, err)
		}
		// Replay belongs to the existing native session, so its id must be set before updates arrive.
		s.mu.Lock()
		s.sessionID = cfg.SessionHandle
		s.initAGYSubagents(cfg, args, cmd.Env)
		s.mu.Unlock()
		openParams["sessionId"] = cfg.SessionHandle
		res, err := s.rpcCall(ctx, method, openParams)
		if err != nil {
			return failStart(ACPStartupSession, fmt.Errorf("acp %s: %w", method, err))
		}
		if res == nil {
			return failStart(ACPStartupSession, fmt.Errorf("acp %s: response has no session state", method))
		}
		if returned, present := res["sessionId"]; present && returned != cfg.SessionHandle {
			return failStart(ACPStartupSession, fmt.Errorf("acp %s: response changed the restored session identity", method))
		}
		// The load response ends replay. Commit its last buffered message before exposing
		// the session, and do not leave replay cursors looking like foreground work.
		s.flushFramesOnTimer()
		s.mu.Lock()
		s.activeTextIdx, s.activeThinkIdx, s.activeUserTextIdx = -1, -1, -1
		s.activeUserMessageID = ""
		s.mu.Unlock()
		s.applyACPSessionCatalog(res)
		// Hermes' client-owned approval mode is not part of the native session snapshot.
		if !cfg.ApplyResumeOverrides && cfg.Provider != "agy" && cfg.Provider != "antigravity" && cfg.Provider != "hermes" {
			return s, nil
		}
	} else {
		res, err := s.rpcCall(ctx, "session/new", openParams)
		if err != nil {
			return failStart(ACPStartupSession, fmt.Errorf("acp session/new: %w", err))
		}
		sid, _ := res["sessionId"].(string)
		if strings.TrimSpace(sid) == "" {
			return failStart(ACPStartupSession, fmt.Errorf("acp session/new: response has no sessionId"))
		}
		s.mu.Lock()
		s.sessionID = sid
		s.initAGYSubagents(cfg, args, cmd.Env)
		s.mu.Unlock()
		s.applyACPSessionCatalog(res)
	}

	// Prefer the negotiated config selector; native-only catalogs use their dedicated RPC.
	modelToSet := strings.TrimSpace(cfg.Model)
	if cfg.Provider == "copilot" {
		s.mu.Lock()
		modelToSet = copilotInitialModel(modelToSet, s.model)
		s.mu.Unlock()
	}
	if modelToSet != "" && modelToSet != "default" {
		if _, err := s.SetModel(ctx, cfg.Provider, modelToSet); err != nil {
			return failStart(ACPStartupSession, err)
		}
	}
	if isAntigravity(spec.ID) {
		if err := s.setAgyInitialMode(ctx, cfg.ModeID); err != nil {
			return failStart(ACPStartupSession, err)
		}
	} else if value := strings.TrimSpace(cfg.ModeID); value != "" && (value != "default" || cfg.Provider == "hermes") {
		if err := s.SetMode(ctx, value); err != nil {
			return failStart(ACPStartupSession, err)
		}
	}
	if value := strings.TrimSpace(cfg.ThinkingOptionID); value != "" && value != "default" {
		if err := s.SetThinkingLevel(ctx, value); err != nil {
			return failStart(ACPStartupSession, err)
		}
	}
	if cfg.Provider == "copilot" {
		if value, _ := cfg.FeatureValues["agent"].(string); strings.TrimSpace(value) != "" {
			if err := s.setConfigOptionValue(ctx, "_agent", strings.TrimSpace(value)); err != nil {
				return failStart(ACPStartupSession, err)
			}
		}
	}
	if cfg.Provider == "cursor" {
		if value, _ := cfg.FeatureValues["fast"].(string); strings.TrimSpace(value) != "" {
			if err := s.setConfigOptionValue(ctx, "fast", strings.TrimSpace(value)); err != nil {
				return failStart(ACPStartupSession, err)
			}
		}
	}

	s.readyAGYSubagents()
	return s, nil
}

func (s *ACPSession) applyACPSessionCatalog(result map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if models, _ := result["models"].(map[string]any); models != nil {
		s.model, _ = models["currentModelId"].(string)
		s.nativeModels = nil
		available, _ := models["availableModels"].([]any)
		for _, raw := range available {
			entry, _ := raw.(map[string]any)
			id, _ := entry["modelId"].(string)
			name, _ := entry["name"].(string)
			if id != "" {
				metadata, _ := entry["_meta"].(map[string]any)
				s.nativeModels = append(s.nativeModels, sdk.Model{Provider: s.provider, ID: id, Name: name, Metadata: metadata})
			}
		}
	}
	if modes, _ := result["modes"].(map[string]any); modes != nil {
		s.modeID, _ = modes["currentModeId"].(string)
		s.nativeModes = nil
		s.nativeModesProvided = true
		available, _ := modes["availableModes"].([]any)
		for _, raw := range available {
			entry, _ := raw.(map[string]any)
			id, _ := entry["id"].(string)
			name, _ := entry["name"].(string)
			description, _ := entry["description"].(string)
			if id != "" {
				unattended, explicit := entry["isUnattended"].(bool)
				s.nativeModes = append(s.nativeModes, ModeDefinition{
					ID: id, Label: name, Description: description,
					Icon: stringValue(entry["icon"]), ColorTier: stringValue(entry["colorTier"]),
					PermissionTier: stringValue(entry["permissionTier"]),
					IsUnattended:   unattended, UnattendedExplicit: explicit,
				})
			}
		}
	}
	if options, ok := result["configOptions"].([]any); ok {
		s.applyNegotiatedConfigOptionsLocked(options)
	}
	if s.provider == "copilot" {
		s.normalizeCopilotCatalogLocked()
	}
	if s.provider == "hermes" {
		s.normalizeHermesModeLocked()
	}
}

// acpClientCapabilities builds the `initialize` capability advertisement from the provider's
// `params.clientCapabilities`. Host filesystem access is opt-in: an agent that runs remotely or in
// a container must not be told the host can read its paths. Terminal support remains enabled.
func acpResumeMethod(capabilities map[string]any) (string, error) {
	if load, _ := capabilities["loadSession"].(bool); load {
		return "session/load", nil
	}
	sessionCapabilities, _ := capabilities["sessionCapabilities"].(map[string]any)
	if acpCapabilityPresent(sessionCapabilities["resume"]) {
		return "session/resume", nil
	}
	return "", fmt.Errorf("ACP agent does not support session resume")
}

// ACP capability flags are either booleans or method-map markers. Malformed values fail closed.
func acpCapabilityPresent(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case map[string]any:
		return typed != nil
	default:
		return false
	}
}

func acpSupportsImages(capabilities map[string]any) bool {
	promptCapabilities, _ := capabilities["promptCapabilities"].(map[string]any)
	supported, _ := promptCapabilities["image"].(bool)
	return supported
}

func acpProviderClientCapabilities(providerID string, providerConfig map[string]any) map[string]any {
	caps := acpClientCapabilities(providerConfig)
	if providerID == "cursor" {
		caps["_meta"] = map[string]any{"parameterizedModelPicker": true}
	}
	return caps
}

func acpClientCapabilities(providerConfig map[string]any) map[string]any {
	caps := map[string]any{
		"fs": map[string]any{
			"readTextFile":  false,
			"writeTextFile": false,
		},
		"terminal":    true,
		"elicitation": map[string]any{"form": map[string]any{}, "url": map[string]any{}},
	}
	params, _ := providerConfig["params"].(map[string]any)
	override, _ := params["clientCapabilities"].(map[string]any)
	if override == nil {
		return caps
	}
	if terminal, ok := override["terminal"].(bool); ok {
		caps["terminal"] = terminal
	}
	if fs, ok := override["fs"].(map[string]any); ok {
		fsCaps := caps["fs"].(map[string]any)
		if read, ok := fs["readTextFile"].(bool); ok {
			fsCaps["readTextFile"] = read
		}
		if write, ok := fs["writeTextFile"].(bool); ok {
			fsCaps["writeTextFile"] = write
		}
	}
	return caps
}

func (s *ACPSession) rpcCall(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	return s.rpcCallWithSent(ctx, method, params, nil)
}

func (s *ACPSession) rpcCallWithSent(ctx context.Context, method string, params map[string]any, sent chan struct{}) (map[string]any, error) {
	done := s.idleActivity.begin()
	defer done()
	id := s.nextID.Add(1)
	ch := make(chan map[string]any, 1)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		if sent != nil {
			close(sent)
		}
		return nil, fmt.Errorf("acp process closed")
	}
	s.pending[id] = ch
	replay := s.beginAntigravityLoadLocked(id, method, params)
	if isAntigravity(s.provider) && method == "session/prompt" {
		s.antigravity.promptID = id
	}
	s.mu.Unlock()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	err := s.sendJSON(req)
	if sent != nil {
		close(sent)
	}
	if err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, err
	}

	select {
	case resp := <-ch:
		if errObj, ok := resp["error"].(map[string]any); ok {
			msg, _ := errObj["message"].(string)
			code, _ := errObj["code"].(float64)
			return nil, &acpRPCError{Code: int(code), Message: msg}
		}
		res, _ := resp["result"].(map[string]any)
		if err := s.waitAntigravityReplay(ctx, replay); err != nil {
			return nil, err
		}
		return res, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (s *ACPSession) sendJSON(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.writeJSONLocked(v)
}

func (s *ACPSession) writeJSONLocked(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	n, err := s.stdin.Write(b)
	if n != len(b) && err == nil {
		return io.ErrShortWrite
	}
	return err
}

func (s *ACPSession) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if len(data) > 0 {
			s.noteAntigravityReplayRead()
		}
		return bufio.ScanLines(data, atEOF)
	})
	for sc.Scan() {
		var msg map[string]any
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		method, hasMethod := msg["method"].(string)
		idVal, hasID := msg["id"]

		if hasID && !hasMethod {
			var numID int64
			switch v := idVal.(type) {
			case float64:
				numID = int64(v)
			case int64:
				numID = v
			}
			s.mu.Lock()
			ch, ok := s.pending[numID]
			if ok {
				delete(s.pending, numID)
				s.noteAntigravityLoadResponseLocked(numID)
				s.noteAntigravityPromptResponseLocked(numID, msg)
			}
			s.mu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}

		if hasMethod {
			s.handleNotificationOrRequest(method, idVal, msg)
		}
	}

	// Kill every command the agent asked us to run. These are OUR children: when the ACP
	// process dies the requests stop coming, and a build or a test run left behind becomes an
	// orphan that keeps writing to stdout and holding a port.
	s.acpTerminalsMu.Lock()
	orphans := make([]*acpTerminal, 0, len(s.acpTerminals))
	for _, terminal := range s.acpTerminals {
		orphans = append(orphans, terminal)
	}
	s.acpTerminals = make(map[string]*acpTerminal)
	s.acpTerminalsMu.Unlock()
	for _, terminal := range orphans {
		if terminal.cmd != nil && terminal.cmd.Process != nil {
			_ = terminal.cmd.Process.Kill()
		}
	}

	s.flushTailOnExit()
	exitErr := s.processExitError(sc.Err())
	s.mu.Lock()
	alreadyClosed := s.closed || s.closeRequested
	s.closed = true
	s.clearPermissionsLocked()
	s.status = "closed"
	if s.agy != nil {
		s.agy.close()
	}
	s.activeTurnID = ""
	if !alreadyClosed {
		s.lastError = exitErr.Error()
	}
	if s.promptCancel != nil {
		s.promptCancel()
		s.promptCancel = nil
	}
	for id, ch := range s.pending {
		delete(s.pending, id)
		ch <- map[string]any{"error": map[string]any{"message": exitErr.Error()}}
	}
	if !alreadyClosed || len(s.finishWaiters) > 0 {
		s.notifyFinishLocked(exitErr)
	}
	var subs []func(map[string]any)
	if !alreadyClosed {
		subs = s.copySubscribersLocked()
	}
	var events []map[string]any
	if s.agy != nil {
		events = s.agy.takeEvents()
	}
	s.mu.Unlock()
	// A closed stdout can precede process exit. Reclaim that owned process even
	// when the daemon drops this runtime after receiving process_exit.
	if s.cmd != nil {
		go s.closeACPProcess()
	}
	s.deliverEvents(subs, events)
	if len(subs) > 0 {
		s.deliverEvents(subs, []map[string]any{{"type": "process_exit", "error": exitErr.Error()}})
	}
}

func (s *ACPSession) handleNotificationOrRequest(method string, rpcID any, msg map[string]any) {
	done := s.idleActivity.begin()
	defer done()
	params, _ := msg["params"].(map[string]any)
	if method == "session/update" && (s.skipAntigravityLateReplay(params) || s.collectImportUpdate(params)) {
		return
	}
	var extraEvents []map[string]any

	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	// The reverse terminal family. Handled first so the main switch stays about session state.
	if s.handleACPReverseTerminal(rpcID, method, params) {
		return
	}
	if s.handleHopliteRunPhase(method, params) {
		return
	}

	switch method {
	case "fs/read_text_file":
		filePath, _ := params["path"].(string)
		b, err := os.ReadFile(filePath)
		if err == nil {
			// `line` and `limit` are how an agent reads a window of a large file. Ignoring them
			// returns the whole file: the agent believes it is looking at lines 100-120 while it
			// has the first line, and a large file crosses the pipe in full.
			if window := sliceLines(string(b), params); window != "" {
				b = []byte(window)
			}
		}
		if err != nil {
			_ = s.sendJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpcID,
				"error":   map[string]any{"code": -32000, "message": err.Error()},
			})
		} else {
			_ = s.sendJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpcID,
				"result":  map[string]any{"content": string(b)},
			})
		}
		return

	case "fs/write_text_file":
		filePath, _ := params["path"].(string)
		content, _ := params["content"].(string)
		// The parent directory may not exist yet — an agent writing a new module under a fresh
		// package directory otherwise fails on a missing directory rather than creating it.
		if dir := filepath.Dir(filePath); dir != "" && dir != "." {
			_ = os.MkdirAll(dir, 0o755)
		}
		if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
			_ = s.sendJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpcID,
				"error":   map[string]any{"code": -32000, "message": err.Error()},
			})
		} else {
			_ = s.sendJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpcID,
				"result":  map[string]any{},
			})
		}
		return

	case "elicitation/create":
		if rpcID != nil {
			s.handleElicitation(rpcID, params)
		}
		return
	case "session/request_permission":
		reqID := fmt.Sprintf("acp_perm_%v", rpcID)
		toolCall, _ := params["toolCall"].(map[string]any)
		s.mu.Lock()
		callID, _ := toolCall["toolCallId"].(string)
		canceledTool := isAntigravity(s.provider) && (s.antigravity.canceledCalls[callID] || (s.activeTurnID != "" && s.interruptTurnID == s.activeTurnID))
		snapshot := sdk.TimelineItem{Type: "tool_call", CallID: callID}
		idx, exists := s.toolIndexByID[callID]
		if exists && idx >= 0 && idx < len(s.timeline) {
			snapshot = s.timeline[idx].Item
		}
		if s.provider == "copilot" {
			toolCall = s.transformCopilotToolUpdate(toolCall)
		}
		s.mergeACPToolSnapshot(&snapshot, toolCall)
		if !canceledTool && exists && idx >= 0 && idx < len(s.timeline) {
			s.timeline[idx].Item = snapshot
		}
		s.mu.Unlock()
		title := snapshot.Name
		toolKind, _ := snapshot.Metadata["kind"].(string)
		name := toolKind
		if name == "" {
			name = title
		}
		kind := "tool"
		if toolKind == "switch_mode" {
			kind = "mode"
		}
		nativeOptions, _ := params["options"].([]any)
		actions := make([]map[string]any, 0, len(nativeOptions))
		for _, raw := range nativeOptions {
			option, _ := raw.(map[string]any)
			optionID, _ := option["optionId"].(string)
			label, _ := option["name"].(string)
			optionKind, _ := option["kind"].(string)
			behavior := "deny"
			if strings.HasPrefix(optionKind, "allow") {
				behavior = "allow"
			}
			actions = append(actions, map[string]any{"id": optionID, "label": label, "behavior": behavior})
		}
		if !canceledTool && s.shouldAutoAcceptPermission(nativeOptions) {
			if allow := firstACPAllowOption(nativeOptions); allow != nil {
				_ = s.sendJSON(map[string]any{"jsonrpc": "2.0", "id": rpcID, "result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": allow["optionId"]}}})
				return
			}
		}
		requestParams := make(map[string]any, len(params))
		for key, value := range params {
			requestParams[key] = value
		}
		requestParams["toolCall"] = safeACPToolUpdate(toolCall)
		request := map[string]any{
			"id": reqID, "provider": s.provider, "name": name, "kind": kind, "title": title,
			"detail":   snapshot.Detail,
			"actions":  actions,
			"metadata": map[string]any{"toolCallId": callID, "rawRequest": requestParams, "options": nativeOptions},
		}
		s.publishACPPermission(rpcID, request, nil)
		return

	case "_kiro.dev/commands/available":
		// Kiro announces its palette through this extension notification instead of the standard
		// available_commands_update: built-ins arrive under `commands` with a leading "/", skills and
		// prompts under `prompts`. Reading only `commands` left every Kiro skill out of the composer.
		s.mu.Lock()
		// Notifications can precede session/new's response or omit the session ID entirely.
		if sessionID, scoped := params["sessionId"].(string); scoped && s.sessionID != "" && sessionID != s.sessionID {
			s.mu.Unlock()
			return
		}
		s.commandsUpdatedAt = time.Now()
		s.commands = mapKiroAvailableCommands(params["commands"], params["prompts"])
		if len(s.commands) == 0 {
			s.commandsSettled = true
		}
		s.mu.Unlock()
		return
	}

	if method != "session/update" {
		return
	}

	upd, _ := params["update"].(map[string]any)
	if upd == nil {
		upd = params
	}
	updType, _ := upd["sessionUpdate"].(string)

	s.mu.Lock()
	if sessionID, present := params["sessionId"]; present && s.sessionID != "" && sessionID != s.sessionID {
		s.mu.Unlock()
		return
	}
	if s.suppressAntigravityUpdateLocked(updType) {
		s.mu.Unlock()
		return
	}
	switch updType {
	case "user_message_chunk":
		s.activeTextIdx = -1
		s.activeThinkIdx = -1
		text := extractACPChunkText(upd)
		messageID, _ := upd["messageId"].(string)
		if text != "" {
			if s.activeUserTextIdx < 0 || s.activeUserTextIdx >= len(s.timeline) || (messageID != "" && s.activeUserMessageID != "" && messageID != s.activeUserMessageID) {
				s.activeUserTextIdx = s.appendItemLocked(sdk.TimelineItem{Type: "user_message", MessageID: messageID})
				s.activeUserMessageID = messageID
			}
			s.timeline[s.activeUserTextIdx].Item.Text += text
			if s.frames.AddText(s.activeUserTextIdx, sdk.TimelineItem{Type: "user_message", Text: text, MessageID: messageID}, s.activeTurnID) {
				extraEvents = append(extraEvents, s.flushFramesLocked()...)
			}
		}

	case "agent_message_chunk":
		s.activeUserTextIdx = -1
		s.activeUserMessageID = ""
		s.activeThinkIdx = -1
		text := extractACPChunkText(upd)
		if text != "" {
			if s.activeTextIdx < 0 || s.activeTextIdx >= len(s.timeline) {
				s.activeTextIdx = s.appendItemLocked(sdk.TimelineItem{
					Type: "assistant_message",
				})
			}
			s.timeline[s.activeTextIdx].Item.Text += text
			if s.frames.AddText(s.activeTextIdx, sdk.TimelineItem{Type: "assistant_message", Text: text}, s.activeTurnID) {
				extraEvents = append(extraEvents, s.flushFramesLocked()...)
			}
		}

	case "agent_thought_chunk":
		s.activeTextIdx = -1
		s.activeUserTextIdx = -1
		s.activeUserMessageID = ""
		text := extractACPChunkText(upd)
		if text != "" {
			if s.activeThinkIdx < 0 || s.activeThinkIdx >= len(s.timeline) {
				s.activeThinkIdx = s.appendItemLocked(sdk.TimelineItem{
					Type: "reasoning",
				})
			}
			s.timeline[s.activeThinkIdx].Item.Text += text
			if s.frames.AddText(s.activeThinkIdx, sdk.TimelineItem{Type: "reasoning", Text: text}, s.activeTurnID) {
				extraEvents = append(extraEvents, s.flushFramesLocked()...)
			}
		}

	case "tool_call", "tool_call_update":
		s.activeTextIdx = -1
		s.activeThinkIdx = -1
		s.activeUserTextIdx = -1
		s.activeUserMessageID = ""
		callID, _ := upd["toolCallId"].(string)
		if s.skipAntigravityToolLocked(callID) {
			if status := acpToolStatus(acpDetailString(upd, "status")); status != "running" {
				extraEvents = append(extraEvents, s.retirePermissionsLocked(func(id string) bool {
					metadata, _ := s.pendingPermissions[id]["metadata"].(map[string]any)
					return metadata["toolCallId"] == callID
				})...)
			}
			break
		}
		idx, exists := s.toolIndexByID[callID]
		if !exists || idx < 0 || idx >= len(s.timeline) {
			idx = s.appendItemLocked(sdk.TimelineItem{Type: "tool_call", CallID: callID, Error: nil})
			s.toolIndexByID[callID] = idx
		}
		item := s.timeline[idx].Item
		if s.provider == "copilot" {
			upd = s.transformCopilotToolUpdate(upd)
		}
		previousStatus := item.Status
		s.mergeACPToolSnapshot(&item, upd)
		s.timeline[idx].Item = item
		if s.agy != nil {
			s.agy.tool(item, upd)
			item = s.timeline[idx].Item
			extraEvents = append(extraEvents, s.agy.takeEvents()...)
		}
		visible := s.sentItemLocked(idx)
		if s.frames.AddToolCall(idx, item, s.activeTurnID, visible) {
			extraEvents = append(extraEvents, s.flushFramesLocked()...)
		}
		if updType == "tool_call" || !exists {
			extraEvents = append(extraEvents, map[string]any{"type": "tool_execution_start", "toolCallId": callID, "toolName": item.Name})
		}
		terminal := item.Status == "completed" || item.Status == "failed" || item.Status == "canceled"
		wasTerminal := previousStatus == "completed" || previousStatus == "failed" || previousStatus == "canceled"
		if terminal && !wasTerminal {
			if callID != "" {
				resolved := s.retirePermissionsLocked(func(id string) bool {
					metadata, _ := s.pendingPermissions[id]["metadata"].(map[string]any)
					return metadata["toolCallId"] == callID
				})
				extraEvents = append(extraEvents, resolved...)
			}
			extraEvents = append(extraEvents, map[string]any{"type": "tool_execution_end", "toolCallId": callID})
		}

	case "plan":
		s.activeTextIdx = -1
		s.activeThinkIdx = -1
		s.activeUserTextIdx = -1
		s.activeUserMessageID = ""
		idx := -1
		for index := len(s.timeline) - 1; index >= 0; index-- {
			if s.timeline[index].Item.Type == "todo" {
				idx = index
				break
			}
		}
		if idx < 0 {
			s.streamSeq++
			idx = s.appendItemWithSeqLocked(s.streamSeq, sdk.TimelineItem{Type: "todo"})
		}
		s.timeline[idx].Item.Items = acpPlanItems(upd["entries"])
		extraEvents = append(extraEvents, map[string]any{"type": "byspace_stream_timeline", "seq": s.timeline[idx].Seq, "turnId": s.timeline[idx].TurnID, "item": s.timeline[idx].Item})

	case "current_mode_update":
		if modeID, ok := upd["currentModeId"].(string); ok {
			if s.provider == "copilot" {
				modeID = copilotModeID(modeID)
			}
			if isAntigravity(s.provider) {
				modeID = s.agyReportedModeLocked(modeID)
			}
			s.modeID = modeID
			if s.provider == "hermes" {
				s.normalizeHermesModeLocked()
				modeID = s.modeID
			}
			s.recordNegotiatedSelectionLocked("mode", modeID)
		}
		extraEvents = append(extraEvents, map[string]any{"type": "mode_changed", "provider": s.provider, "currentModeId": s.modeID})

	case "config_option_update":
		if options, ok := upd["configOptions"].([]any); ok {
			previousMode := s.modeID
			previousFeatures := acpFeatureSelections(s.provider, s.configOptions)
			extraEvents = append(extraEvents, s.applyNegotiatedConfigOptionsLocked(options)...)
			if nextFeatures := acpFeatureSelections(s.provider, options); !equalACPFeatureSelections(previousFeatures, nextFeatures) {
				extraEvents = append(extraEvents, map[string]any{"type": "feature_values_changed", "featureValues": nextFeatures})
			}
			if s.provider == "copilot" && previousMode != s.modeID {
				extraEvents = append(extraEvents, map[string]any{"type": "mode_changed", "provider": s.provider, "currentModeId": s.modeID})
			}
		}

	case "session_info_update":
		if title, ok := upd["title"].(string); ok {
			s.currentTitle = title
		}
		if updated, ok := upd["updatedAt"].(string); ok {
			if _, err := time.Parse(time.RFC3339Nano, updated); err == nil {
				s.lastActivityAt = updated
			}
		}
		extraEvents = append(extraEvents, map[string]any{"type": "session_info_updated"})

	case "usage_update":
		maxTokens, maxOK := numericParam(upd, "size")
		usedTokens, usedOK := numericParam(upd, "used")
		if maxOK && usedOK && maxTokens > 0 && usedTokens >= 0 {
			usage := sdk.AgentUsage{ContextWindowMaxTokens: &maxTokens, ContextWindowUsedTokens: &usedTokens}
			if s.lastUsage != nil {
				copy := *s.lastUsage
				copy.ContextWindowMaxTokens = &maxTokens
				copy.ContextWindowUsedTokens = &usedTokens
				usage = copy
			}
			s.lastUsage = &usage
			extraEvents = append(extraEvents, map[string]any{"type": "usage_updated", "provider": s.provider, "usage": usage, "turnId": s.activeTurnID})
		}

	case "available_commands_update":
		s.commandsUpdatedAt = time.Now()
		if cmds, ok := upd["availableCommands"].([]any); ok {
			s.commands = nil
			for _, rawCmd := range cmds {
				if m, ok := rawCmd.(map[string]any); ok {
					name, _ := m["name"].(string)
					desc, _ := m["description"].(string)
					if name != "" {
						// The hint is what the composer shows beside the name; dropping it left every
						// ACP command looking argument-free.
						hint := ""
						if input, ok := m["input"].(map[string]any); ok {
							hint, _ = input["hint"].(string)
						}
						s.commands = append(s.commands, sdk.SlashCommand{
							Name:         strings.TrimLeft(name, "/"),
							Description:  desc,
							ArgumentHint: hint,
							Kind:         acpCommandKind(s.provider, strings.TrimLeft(name, "/")),
							Source:       "acp",
						})
					}
				}
			}
			// An agent that published an empty inventory has none to publish; waiting the quiet window
			// would only delay the answer.
			if len(s.commands) == 0 {
				s.commandsSettled = true
			}
		}
	}

	s.noteAntigravityUpdateLocked(updType)
	if updType != "user_message_chunk" && updType != "agent_message_chunk" && updType != "agent_thought_chunk" &&
		updType != "tool_call" && updType != "tool_call_update" {
		extraEvents = append(s.flushFramesLocked(), extraEvents...)
	}
	subs := s.copySubscribersLocked()
	s.mu.Unlock()

	s.deliverEvents(subs, extraEvents)
}

func (s *ACPSession) publishACPPermission(rpcID any, request map[string]any, form acpForm) {
	reqID := request["id"].(string)
	s.mu.Lock()
	if s.closed || s.pendingPermissions[reqID] != nil {
		s.mu.Unlock()
		return
	}
	if s.permissionTurns == nil {
		s.permissionTurns = make(map[string]string)
	}
	if form != nil {
		if s.elicitationForms == nil {
			s.elicitationForms = make(map[string]acpForm)
		}
		s.elicitationForms[reqID] = form
	}
	s.permissionTurns[reqID] = s.activeTurnID
	s.permissionRPCIDs[reqID] = rpcID
	s.pendingPermissions[reqID] = request
	metadata, _ := request["metadata"].(map[string]any)
	callID, _ := metadata["toolCallId"].(string)
	canceledTool := isAntigravity(s.provider) && s.antigravity.canceledCalls[callID]
	if canceledTool || (s.activeTurnID != "" && s.interruptTurnID == s.activeTurnID) {
		s.retirePermissionsLocked(func(id string) bool { return id == reqID })
		if s.pendingPermissions[reqID] == nil {
			s.mu.Unlock()
			return
		}
	}
	subs := s.copySubscribersLocked()
	s.mu.Unlock()
	for _, fn := range subs {
		fn(map[string]any{"type": "permission_requested", "request": request})
	}
}

func acpPlanItems(raw any) []sdk.TaskItem {
	entries, _ := raw.([]any)
	items := make([]sdk.TaskItem, 0, len(entries))
	for _, entry := range entries {
		item, _ := entry.(map[string]any)
		text, _ := item["content"].(string)
		status, _ := item["status"].(string)
		items = append(items, sdk.TaskItem{Text: text, Status: status, Completed: status == "completed"})
	}
	return items
}

func acpToolStatus(raw string) string {
	switch raw {
	case "completed":
		return "completed"
	case "failed", "error":
		return "failed"
	case "cancelled", "canceled":
		return "canceled"
	default:
		return "running"
	}
}

func (s *ACPSession) mergeACPToolSnapshot(item *sdk.TimelineItem, upd map[string]any) {
	previous := item.Metadata
	upd = safeACPToolUpdate(upd)
	if title, _ := upd["title"].(string); title != "" {
		item.Name = title
	} else if kind, _ := upd["kind"].(string); kind != "" && item.Name == "" {
		item.Name = kind
	}
	if item.Name == "" {
		item.Name = "tool"
	}
	if status, ok := upd["status"].(string); ok || item.Status == "" {
		item.Status = acpToolStatus(status)
	}
	metadata := map[string]any{}
	for key, value := range item.Metadata {
		metadata[key] = value
	}
	for _, key := range []string{"name", "content", "locations", "kind", "rawInput", "rawOutput", "mcp"} {
		if value, exists := upd[key]; exists && value != nil {
			metadata[key] = value
		}
	}
	if terminal, exists := upd["terminal"]; exists {
		metadata["terminal"] = terminal
	} else if terminalID, exists := upd["terminalId"]; exists {
		metadata["terminalId"] = terminalID
	}
	item.Metadata = metadata
	if s.provider == "fx" {
		decorateFXTool(item)
	}
	if s.provider == "hermes" {
		decorateHermesTool(item, previous)
	}
	if s.provider == "mistral-vibe" {
		decorateVibeTool(item, previous, upd)
	}
	item.Detail = s.buildACPToolDetail(*item)
	if isAntigravity(s.provider) {
		s.decorateAntigravityTool(item)
	}
	item.Error = nil
	if item.Status == "failed" {
		item.Error = metadata["rawOutput"]
		if item.Error == nil {
			message := acpToolText(metadata["content"])
			if message == "" {
				message = "Tool call failed"
			}
			item.Error = map[string]any{"message": message}
		}
	}
}

func extractACPChunkText(upd map[string]any) string {
	if c, ok := upd["content"].(map[string]any); ok {
		// The daemon's handoff is an embedded context resource, never a user
		// message. Native live echoes and session/load replay use this same path.
		if c["type"] == "resource" {
			resource, _ := c["resource"].(map[string]any)
			if resource["uri"] == "byspace://chat-history" {
				return ""
			}
		}
		return acpContentText(c)
	}
	if t, ok := upd["text"].(string); ok {
		return t
	}
	return ""
}

func (s *ACPSession) copySubscribersLocked() []func(map[string]any) {
	subs := make([]func(map[string]any), 0, len(s.eventSubscribers))
	for _, fn := range s.eventSubscribers {
		subs = append(subs, fn)
	}
	return subs
}

// AppendTimelineItem stores one item in the session's own timeline and returns the entry.
//
// It does not broadcast: the daemon emits the timeline event itself, so a provider cannot re-enter
// its own event loop. The entry deliberately carries no turn id — the daemon uses this for rows that
// belong to no turn, such as the system-error row a failed turn leaves behind.
func (s *ACPSession) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streamSeq++
	entry := sdk.TimelineEntry{
		Seq:       s.streamSeq,
		SeqEnd:    s.streamSeq,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Item:      sdk.LimitTimelineItemContent(item),
	}
	s.timeline = append(s.timeline, entry)
	return entry
}

func (s *ACPSession) appendItemLocked(item sdk.TimelineItem) int {
	return s.appendItemWithSeqLocked(0, item)
}

func (s *ACPSession) appendItemWithSeqLocked(seq int, item sdk.TimelineItem) int {
	s.timeline = append(s.timeline, sdk.TimelineEntry{
		Seq:       seq,
		SeqEnd:    seq,
		TurnID:    s.activeTurnID,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Item:      sdk.LimitTimelineItemContent(item),
	})
	return len(s.timeline) - 1
}

func (s *ACPSession) appendUserMessageLocked(item sdk.TimelineItem) {
	preEvents := s.flushFramesLocked()
	s.streamSeq++
	s.appendItemWithSeqLocked(s.streamSeq, item)
	subs := s.copySubscribersLocked()
	seq := s.streamSeq
	turnID := s.activeTurnID
	s.mu.Unlock()
	for _, fn := range subs {
		for _, event := range preEvents {
			fn(event)
		}
		fn(map[string]any{
			"type": "byspace_stream_timeline", "seq": seq,
			"turnId": turnID, "item": item,
		})
	}
	s.mu.Lock()
}

func (s *ACPSession) flushTailOnExit() {
	// Not under emitMu: a subscriber may close the session while EOF is delivered. The process
	// has already stopped producing events, and the stopped timer cannot add another delivery.
	s.mu.Lock()
	events := s.flushFramesLocked()
	s.frames.Stop()
	subs := s.copySubscribersLocked()
	s.mu.Unlock()
	for _, fn := range subs {
		for _, event := range events {
			fn(event)
		}
	}
}

// ApplyFeatureValues waits for native controls before acknowledging the change.
func (s *ACPSession) ApplyFeatureValues(ctx context.Context, values map[string]any) error {
	for key, value := range values {
		switch key {
		case acpAutoAcceptFeatureID:
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("auto_accept requires a boolean")
			}
		case "agent", "fast":
			if _, ok := value.(string); !ok {
				return fmt.Errorf("%s requires a native selection", key)
			}
		default:
			return fmt.Errorf("unsupported ACP feature %q", key)
		}
	}
	for _, control := range []struct{ key, category string }{{"agent", "_agent"}, {"fast", "fast"}} {
		if value, exists := values[control.key]; exists {
			if err := s.setConfigOptionValue(ctx, control.category, value.(string)); err != nil {
				return err
			}
		}
	}
	if value, exists := values[acpAutoAcceptFeatureID]; exists {
		s.mu.Lock()
		s.autoAccept = value.(bool)
		s.mu.Unlock()
	}
	return nil
}

// FeatureDefinitions returns the controls negotiated by this native ACP session.
func (s *ACPSession) FeatureDefinitions() []FeatureDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	features := acpFeaturesForProvider(s.provider, s.configOptions)
	for index := range features {
		if features[index].ID == acpAutoAcceptFeatureID {
			features[index].DefaultValue = s.autoAccept
		}
	}
	return features
}

func (s *ACPSession) shouldAutoAcceptPermission(options []any) bool {
	s.mu.Lock()
	enabled := s.autoAccept || s.hermesFullAccess
	s.mu.Unlock()
	return enabled && !isACPChooserRequest(options)
}

func firstACPAllowOption(options []any) map[string]any {
	for _, raw := range options {
		option, _ := raw.(map[string]any)
		kind, _ := option["kind"].(string)
		if option != nil && strings.HasPrefix(kind, "allow") {
			return option
		}
	}
	return nil
}

func isACPChooserRequest(options []any) bool {
	allowed := 0
	for _, raw := range options {
		option, _ := raw.(map[string]any)
		kind, _ := option["kind"].(string)
		if strings.HasPrefix(kind, "allow") {
			allowed++
		}
	}
	return allowed > 1
}

// recordNegotiatedSelectionLocked records state returned by the agent, separately from the
// optimistic fields assigned by setters. Conformance uses this distinction to verify selection.
func (s *ACPSession) recordNegotiatedSelectionLocked(kind, value string) {
	if s.negotiatedSelections == nil {
		s.negotiatedSelections = make(map[string]string)
	}
	if s.negotiatedSelectionRevisions == nil {
		s.negotiatedSelectionRevisions = make(map[string]uint64)
	}
	s.nextNegotiatedRevision++
	s.negotiatedSelections[kind] = value
	s.negotiatedSelectionRevisions[kind] = s.nextNegotiatedRevision
}

func (s *ACPSession) applyNegotiatedConfigOptionsLocked(options []any) []map[string]any {
	s.configOptions = options
	var events []map[string]any
	modelOption := acpOption(options, "model")
	model := modelOption.current
	// Config selectors can supersede a deprecated native model inventory. Goose can clear
	// the current model when a newly selected backend has not picked one yet.
	if model != "" || s.provider == "goose" && modelOption.id != "" {
		s.model = model
		s.recordNegotiatedSelectionLocked("model", model)
		events = append(events, map[string]any{"type": "model_changed", "provider": s.provider, "modelId": s.gooseModelIDLocked(model)})
	}
	if mode := acpOption(options, "mode").current; mode != "" && (len(s.nativeModes) == 0 || s.provider == "hermes") {
		if isAntigravity(s.provider) {
			mode = s.agyReportedModeLocked(mode)
		}
		if s.provider == "hermes" && s.hermesFullAccess && mode == "ask" {
			mode = hermesFullAccessMode
		}
		s.modeID = mode
		s.recordNegotiatedSelectionLocked("mode", mode)
		events = append(events, map[string]any{"type": "mode_changed", "provider": s.provider, "currentModeId": mode})
	}
	if effort := acpOption(options, "thought_level").current; effort != "" || s.thinking != "" {
		s.thinking = effort
		s.recordNegotiatedSelectionLocked("thinking", effort)
		events = append(events, map[string]any{"type": "thinking_option_changed", "provider": s.provider, "thinkingOptionId": effort})
	}
	if s.provider == "copilot" {
		s.normalizeCopilotCatalogLocked()
	}
	if s.provider == "hermes" {
		s.normalizeHermesModeLocked()
	}
	return events
}

func (s *ACPSession) notifyFinishLocked(err error) {
	s.finishErr = err
	waiters := s.finishWaiters
	s.finishWaiters = nil
	for _, ch := range waiters {
		ch <- err
		close(ch)
	}
}

func (s *ACPSession) Status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *ACPSession) Timeline() []sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sdk.VisibleTimeline(s.timeline, s.frames.Pending())
}

func (s *ACPSession) SeedTimeline(entries []sdk.TimelineEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timeline = make([]sdk.TimelineEntry, len(entries))
	copy(s.timeline, entries)
	for _, entry := range entries {
		if entry.SeqEnd > s.streamSeq {
			s.streamSeq = entry.SeqEnd
		}
	}
}

func (s *ACPSession) SetNextOptimisticMessageID(id string) {
	s.mu.Lock()
	s.nextOptimisticMessageID = id
	s.mu.Unlock()
}

func (s *ACPSession) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastError
}

// TurnToken returns "" for providers without an explicit turn token; the daemon then relies
// on its own turn id comparison.
func (s *ACPSession) TurnToken() string { return "" }

// Usage reports token/cost accounting when the provider exposes it.
// Usage reports the token accounting the last prompt announced.
//
// ACP returns it on the session/prompt result, so it lands once per turn rather than streaming.
func (s *ACPSession) Usage(_ context.Context) *sdk.AgentUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastUsage == nil {
		return nil
	}
	usage := *s.lastUsage
	return &usage
}

func (s *ACPSession) StreamSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streamSeq
}

func (s *ACPSession) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != "running" {
		return "", ""
	}
	return s.activeTurnID, ""
}

func (s *ACPSession) LastAssistantText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.timeline) - 1; i >= 0; i-- {
		if s.timeline[i].Item.Type == "assistant_message" {
			return s.timeline[i].Item.Text
		}
	}
	return ""
}

func (s *ACPSession) Prompt(ctx context.Context, message string, images []sdk.ImageContent) error {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	if s.closed || s.closeRequested {
		s.mu.Unlock()
		return fmt.Errorf("ACP session closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return fmt.Errorf("ACP turn is already running")
	}
	if len(images) > 0 && !acpSupportsImages(s.agentCapabilities) {
		s.mu.Unlock()
		return fmt.Errorf("ACP agent does not support image input")
	}
	s.turnCounter++
	s.resetAntigravityTurnLocked()
	s.activeTurnID = fmt.Sprintf("turn_%d", s.turnCounter)
	turnID := s.activeTurnID
	promptCtx, promptCancel := context.WithCancel(context.Background())
	s.promptCancel = promptCancel
	sent := make(chan struct{})
	s.promptSent = sent
	s.status = "running"
	s.finishErr = nil
	s.activeTextIdx = -1
	s.activeThinkIdx = -1
	s.activeUserTextIdx = -1
	s.activeUserMessageID = ""
	// The optimistic identity comes back on this row so the app can reconcile the bubble it rendered
	// optimistically instead of leaving a duplicate, and can settle the pending submission.
	optimisticMsgID := takeOptimisticMessageID(&s.nextOptimisticMessageID)
	s.appendUserMessageLocked(userMessage(message, optimisticMsgID))
	sid := s.sessionID
	handoff := sdk.ChatHistoryText(ctx)
	subs := s.copySubscribersLocked()
	s.mu.Unlock()

	for _, fn := range subs {
		fn(map[string]any{"type": "turn_start", "turnId": turnID})
	}

	go func() {
		promptBlocks := []map[string]any{{"type": "text", "text": message}}
		if handoff != "" {
			promptBlocks = append([]map[string]any{{"type": "resource", "resource": map[string]any{"uri": "byspace://chat-history", "mimeType": "text/plain", "text": handoff}}}, promptBlocks...)
		}
		promptBlocks = append(promptBlocks, imageBlocksForACP(images)...)
		res, err := s.rpcCallWithSent(promptCtx, "session/prompt", map[string]any{
			"sessionId": sid,
			"prompt":    promptBlocks,
		}, sent)
		if usage := acpUsageFromResult(res); usage != nil {
			s.mu.Lock()
			if s.activeTurnID == turnID {
				s.lastUsage = usage
			}
			s.mu.Unlock()
		}
		stopReason, _ := res["stopReason"].(string)
		if err == nil && stopReason == "" {
			err = fmt.Errorf("acp session/prompt: response has no stopReason")
		}
		if stopReason == "cancelled" {
			s.cancelPromptForID(turnID, "Cancelled by agent")
			return
		}
		if err == nil && stopReason == "end_turn" && isAntigravity(s.provider) {
			s.mu.Lock()
			if s.activeTurnID == turnID {
				err = s.antigravityTurnErrorLocked()
			}
			s.mu.Unlock()
		}
		if !s.deferAntigravityPrompt(turnID, stopReason, err) {
			s.finishPromptForID(turnID, err)
		}
	}()
	_ = ctx
	return nil
}

func (s *ACPSession) finishPrompt(err error) {
	s.mu.Lock()
	turnID := s.activeTurnID
	s.mu.Unlock()
	s.finishPromptForID(turnID, err)
}

func (s *ACPSession) finishPromptForID(expectedTurnID string, err error) {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	s.finishPromptLocked(expectedTurnID, err)
}

// Called with emitMu and mu held; releases mu before delivering the terminal.
func (s *ACPSession) finishPromptLocked(expectedTurnID string, err error) {
	if s.activeTurnID == "" || s.activeTurnID != expectedTurnID {
		s.mu.Unlock()
		return
	}
	s.stopAntigravityTimerLocked()
	if s.interruptTurnID == expectedTurnID && err == nil {
		s.deliverCancellationLocked("Interrupted")
		return
	}
	if s.promptCancel != nil {
		s.promptCancel()
		s.promptCancel = nil
	}
	// A successful prompt does not own requests that arrived outside its turn.
	resolved := s.retirePermissionsLocked(func(id string) bool { return err != nil || s.permissionTurns[id] == expectedTurnID })
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.agy != nil {
		outcome := "completed"
		if err != nil {
			outcome = "failed"
		}
		s.agy.turnEnd(outcome)
	}
	tail := append(s.flushFramesLocked(), resolved...)
	if s.agy != nil {
		tail = append(tail, s.agy.takeEvents()...)
	}
	hadText := s.activeTextIdx >= 0
	finishedTurnID := s.activeTurnID
	if err != nil {
		s.lastError = err.Error()
	}
	s.status = "idle"
	s.activeTurnID = ""
	s.activeTextIdx = -1
	s.activeThinkIdx = -1
	s.activeUserTextIdx = -1
	s.activeUserMessageID = ""
	s.notifyFinishLocked(err)
	endSubs := s.copySubscribersLocked()
	s.delivering++
	s.mu.Unlock()
	if s.beforeEventDelivery != nil {
		s.beforeEventDelivery()
	}

	events := append([]map[string]any(nil), tail...)
	if hadText {
		events = append(events, map[string]any{"type": "message_end"})
	}
	if err != nil {
		// A prompt the agent refused (auth, quota, a rejected request) is a failed turn. Reporting
		// agent_end made the daemon call it completed and write no [System Error] row.
		events = append(events, map[string]any{
			"type":              "byspace_turn_failed",
			"turnId":            finishedTurnID,
			"error":             err.Error(),
			"admissionRejected": IsNativePromptRejection(err),
		})
	} else {
		events = append(events, map[string]any{"type": "agent_end"})
	}
	s.deliverRegisteredEvents(endSubs, events)
}

func (s *ACPSession) Steer(ctx context.Context, message string, images []sdk.ImageContent) error {
	return s.Prompt(ctx, message, images)
}

func (s *ACPSession) Abort(ctx context.Context) error {
	s.mu.Lock()
	turnID, sent := s.activeTurnID, s.promptSent
	s.mu.Unlock()
	if turnID == "" {
		return nil
	}
	// Prompt writes asynchronously. A session-wide cancel must follow that
	// write and must never cross the start of a replacement turn.
	select {
	case <-sent:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	if err := s.sendTurnCancel(ctx, turnID); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed || s.activeTurnID != turnID {
		s.mu.Unlock()
		return nil
	}
	s.interruptTurnID = turnID
	if isAntigravity(s.provider) {
		s.rememberAntigravityCanceledRequestsLocked()
	}
	if isAntigravity(s.provider) && s.antigravity.wireDone {
		s.deliverCancellationLocked("Interrupted")
		return nil
	}
	events := s.retirePermissionsLocked(nil)
	subs := s.copySubscribersLocked()
	s.mu.Unlock()
	s.deliverEvents(subs, events)
	return nil
}

// Recheck after acquiring the wire: even if a replacement starts during Write,
// its prompt cannot reach the agent before this session-wide notification.
func (s *ACPSession) sendTurnCancel(ctx context.Context, turnID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	skip := s.closed || s.activeTurnID != turnID || s.interruptTurnID == turnID
	sid := s.sessionID
	s.mu.Unlock()
	if skip {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.writeJSONLocked(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sid}})
}

// Teardown ends the transport itself; don't wait on a final pipe write.
func (s *ACPSession) clearPermissionsLocked() {
	s.stopAntigravityTimerLocked()
	clear(s.pendingPermissions)
	clear(s.permissionRPCIDs)
	clear(s.permissionTurns)
	clear(s.elicitationForms)
}

func (s *ACPSession) cancelPromptForID(expectedTurnID string, reason string) {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	if s.activeTurnID == "" || s.activeTurnID != expectedTurnID {
		s.mu.Unlock()
		return
	}
	s.deliverCancellationLocked(reason)
}

// Called with emitMu and mu held. Releases mu before notifying subscribers.
func (s *ACPSession) deliverCancellationLocked(reason string) {
	events := s.finishCancellationLocked(reason)
	subs := s.copySubscribersLocked()
	s.mu.Unlock()
	for _, fn := range subs {
		for _, event := range events {
			fn(event)
		}
	}
}

// A claim removes only the RPC id. The visible request stays pending until
// the native write succeeds, and a failed write releases the claim for retry.
func (s *ACPSession) settlePermissionLocked(id string, rpcID any, err error) bool {
	if s.closed || s.pendingPermissions[id] == nil {
		return false
	}
	if err != nil {
		s.permissionRPCIDs[id] = rpcID
		return false
	}
	delete(s.permissionTurns, id)
	delete(s.elicitationForms, id)
	delete(s.pendingPermissions, id)
	return true
}

// emitMu serializes terminal events. Drop mu while waiting on the pipe so
// state readers and Close can still run even if the agent stops reading.
func (s *ACPSession) retirePermissionsLocked(match func(string) bool) []map[string]any {
	claims := make(map[string]any)
	for id, rpcID := range s.permissionRPCIDs {
		if match == nil || match(id) {
			claims[id] = rpcID
			delete(s.permissionRPCIDs, id)
		}
	}
	var events []map[string]any
	for id, rpcID := range claims {
		if s.closed {
			break
		}
		result := map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
		if s.elicitationForms[id] != nil {
			result = map[string]any{"action": "cancel"}
		}
		s.mu.Unlock()
		err := s.sendJSON(map[string]any{"jsonrpc": "2.0", "id": rpcID, "result": result})
		s.mu.Lock()
		if s.settlePermissionLocked(id, rpcID, err) {
			events = append(events, map[string]any{"type": "permission_resolved", "requestId": id, "resolution": map[string]any{"behavior": "deny", "message": "Permission request canceled"}})
		}
	}
	return events
}

// finishCancellationLocked clears every client-visible interaction before the
// turn's terminal event. Native permission requests are answered as cancelled.
func (s *ACPSession) finishCancellationLocked(reason string) []map[string]any {
	s.stopAntigravityTimerLocked()
	if isAntigravity(s.provider) {
		s.rememberAntigravityCanceledRequestsLocked()
	}
	turnID := s.activeTurnID
	if s.promptCancel != nil {
		s.promptCancel()
		s.promptCancel = nil
	}
	resolved := s.retirePermissionsLocked(nil)
	if s.closed && s.activeTurnID != turnID {
		return nil
	}
	var changedTools []int
	if isAntigravity(s.provider) {
		changedTools = s.cancelAntigravityToolsLocked()
	} else {
		changedTools = failRunningToolCalls(s.timeline, reason)
	}
	for _, index := range changedTools {
		s.frames.AddToolCall(index, s.timeline[index].Item, turnID, nil)
	}
	if s.agy != nil {
		s.agy.turnEnd("canceled")
	}
	events := append(s.flushFramesLocked(), resolved...)
	if s.agy != nil {
		events = append(events, s.agy.takeEvents()...)
	}
	s.status = "idle"
	s.activeTurnID = ""
	s.activeTextIdx = -1
	s.activeThinkIdx = -1
	s.activeUserTextIdx = -1
	s.activeUserMessageID = ""
	s.notifyFinishLocked(fmt.Errorf("%w: %s", ErrACPTurnCanceled, reason))
	if turnID != "" {
		events = append(events, map[string]any{
			"type": "byspace_turn_canceled", "turnId": turnID, "reason": reason,
		})
	}
	return events
}

func (s *ACPSession) WaitForFinish(ctx context.Context) error {
	s.mu.Lock()
	if s.status != "running" {
		err := s.finishErr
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

func (s *ACPSession) Capabilities() sdk.AgentCapabilities {
	s.mu.Lock()
	defer s.mu.Unlock()
	modelConfig := len(s.modelChoicesLocked()) > 0
	modeConfig := len(acpOption(s.configOptions, "mode").choices) > 0
	thinkingConfig := len(acpOption(s.configOptions, "thought_level").choices) > 0
	if s.provider == "mistral-vibe" {
		thinkingConfig = len(s.vibeThinkingLocked()) > 0
	}
	_, resumeErr := acpResumeMethod(s.agentCapabilities)
	sessionCapabilities, _ := s.agentCapabilities["sessionCapabilities"].(map[string]any)
	canLoad, _ := s.agentCapabilities["loadSession"].(bool)
	canList := acpCapabilityPresent(sessionCapabilities["list"])
	return sdk.AgentCapabilities{
		SupportsStreaming: true, SupportsSessionPersistence: resumeErr == nil, SupportsDynamicModes: len(s.nativeModes) > 0 || modeConfig,
		SupportsMcpServers: true, SupportsReasoningStream: true, SupportsToolInvocations: true,
		CanCancel: true, CanSelectModel: modelConfig, CanSelectThinking: thinkingConfig,
		SupportsImages: acpSupportsImages(s.agentCapabilities), SupportsAttachments: true,
		SupportsNativeSubagents: s.agy != nil, SupportsHistoryImport: canList && canLoad, SupportsSessionListing: canList,
	}
}

// AvailableModes reports the negotiated session catalog, not the generic ACP placeholder.
func (s *ACPSession) AvailableModes() []ModeDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.provider == "hermes" {
		return s.hermesModesLocked()
	}
	modes := s.nativeModes
	if len(modes) == 0 {
		modes = acpOption(s.configOptions, "mode").choices
	}
	out := append([]ModeDefinition{}, modes...)
	if s.provider == "mistral-vibe" {
		decorateVibeModes(out)
	}
	if isAntigravity(s.provider) {
		return agyModes(out)
	}
	return out
}

func (s *ACPSession) GetState(_ context.Context) (*sdk.SessionState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := &sdk.SessionState{
		SessionID:      s.sessionID,
		SessionName:    s.currentTitle,
		LastActivityAt: s.lastActivityAt,
		ModeID:         s.modeID,
		ThinkingLevel:  s.thinking,
		IsStreaming:    s.status == "running",
	}
	if s.model != "" {
		model := s.gooseModelIDLocked(s.model)
		state.Model = &sdk.Model{Provider: s.provider, ID: model, Name: model}
	}
	return state, nil
}

func (s *ACPSession) setConfigOptionValue(ctx context.Context, category, value string) error {
	s.mu.Lock()
	sid := s.sessionID
	option := acpOption(s.configOptions, category)
	s.mu.Unlock()
	if option.id == "" || !option.contains(value) {
		return fmt.Errorf("ACP %s %q is not available as a config option", category, value)
	}
	result, err := s.rpcCall(ctx, "session/set_config_option", map[string]any{
		"sessionId": sid, "configId": option.id, "value": value,
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if options, ok := result["configOptions"].([]any); ok {
		s.applyNegotiatedConfigOptionsLocked(options)
	} else {
		for _, raw := range s.configOptions {
			entry, _ := raw.(map[string]any)
			entryCategory, _ := entry["category"].(string)
			if entryCategory == category {
				entry["currentValue"] = value
				break
			}
		}
		switch category {
		case "model":
			s.model = value
		case "thought_level":
			s.thinking = value
		}
	}
	return nil
}

func (s *ACPSession) SetModel(ctx context.Context, provider, modelID string) (*sdk.Model, error) {
	s.mu.Lock()
	var modelIDs []string
	for _, choice := range s.modelChoicesLocked() {
		modelIDs = append(modelIDs, choice.ID)
	}
	modelID, legacyThinking := ResolveACPModelSelection(s.provider, modelID, modelIDs)
	s.mu.Unlock()
	handled := false
	if s.provider == "goose" {
		var err error
		handled, err = s.setGooseModel(ctx, modelID)
		if err != nil {
			return nil, err
		}
	}
	if !handled {
		if err := s.setSelection(ctx, "model", modelID); err != nil {
			return nil, err
		}

	}
	if legacyThinking != "" {
		s.mu.Lock()
		advertised := acpOption(s.configOptions, "thought_level").contains(legacyThinking)
		s.mu.Unlock()
		if advertised {
			if err := s.SetThinkingLevel(ctx, legacyThinking); err != nil {
				return nil, err
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	model := s.gooseModelIDLocked(s.model)
	return &sdk.Model{Provider: provider, ID: model, Name: model}, nil
}

func (s *ACPSession) SetMode(ctx context.Context, modeID string) error {
	if isAntigravity(s.provider) {
		return s.setAgyMode(ctx, modeID)
	}
	if s.provider == "hermes" {
		return s.setHermesMode(ctx, modeID)
	}
	if s.provider != "copilot" {
		return s.setSelection(ctx, "mode", modeID)
	}
	if modeID == copilotAllowAllModeID {
		if err := s.setSelection(ctx, "mode", copilotAgentModeID); err != nil {
			return err
		}
		if err := s.setACPConfigID(ctx, copilotAllowAllConfigID, "on"); err != nil {
			return err
		}
		s.mu.Lock()
		s.modeID = copilotAllowAllModeID
		s.mu.Unlock()
		return nil
	}
	modeID = copilotModeID(modeID)
	s.mu.Lock()
	leavingAllowAll := s.modeID == copilotAllowAllModeID
	s.mu.Unlock()
	if leavingAllowAll {
		if err := s.setACPConfigID(ctx, copilotAllowAllConfigID, "off"); err != nil {
			return err
		}
	}
	return s.setSelection(ctx, "mode", modeID)
}

func (s *ACPSession) setACPConfigID(ctx context.Context, configID, value string) error {
	s.mu.Lock()
	var option acpConfigOption
	for _, raw := range s.configOptions {
		entry, _ := raw.(map[string]any)
		id, _ := entry["id"].(string)
		if id == configID {
			choices, _ := entry["options"].([]any)
			current, _ := entry["currentValue"].(string)
			option = acpConfigOption{id: id, current: current, choices: acpChoices(choices)}
			break
		}
	}
	sid := s.sessionID
	s.mu.Unlock()
	if option.id == "" || !option.contains(value) {
		return fmt.Errorf("ACP config %s value %q is unavailable", configID, value)
	}
	result, err := s.rpcCall(ctx, "session/set_config_option", map[string]any{
		"sessionId": sid, "configId": configID, "value": value,
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	if options, ok := result["configOptions"].([]any); ok {
		s.applyNegotiatedConfigOptionsLocked(options)
	} else {
		for _, raw := range s.configOptions {
			entry, _ := raw.(map[string]any)
			if entry["id"] == configID {
				entry["currentValue"] = value
			}
		}
	}
	s.normalizeCopilotCatalogLocked()
	s.mu.Unlock()
	return nil
}

func (s *ACPSession) SetThinkingLevel(ctx context.Context, level string) error {
	if s.provider == "mistral-vibe" {
		s.mu.Lock()
		available := s.vibeSupportsThinkingLocked(level)
		s.mu.Unlock()
		if !available {
			return fmt.Errorf("Vibe thinking level %q is not available for the selected model", level)
		}
	}
	return s.setSelection(ctx, "thought_level", level)
}

func (s *ACPSession) setSelection(ctx context.Context, category, value string) error {
	s.mu.Lock()
	sid := s.sessionID
	models, modes, options := s.nativeModels, s.nativeModes, s.configOptions
	modelRevision := s.negotiatedSelectionRevisions["model"]
	modeRevision := s.negotiatedSelectionRevisions["mode"]
	requireModelConfirmation := category == "model" && acpPerModelThinking(s.provider) && acpOption(options, "model").hasChoices
	requireModeConfirmation := category == "mode" && isAntigravity(s.provider) && len(modes) == 0 && acpOption(options, "mode").hasChoices
	s.mu.Unlock()
	method := "session/set_config_option"
	params := map[string]any{"sessionId": sid}
	unavailable := fmt.Errorf("ACP %s %q is not available", category, value)
	switch {
	case category == "model" && !acpOption(options, "model").hasChoices && len(models) > 0:
		if !slices.ContainsFunc(models, func(model sdk.Model) bool { return model.ID == value }) {
			return unavailable
		}
		method = "session/set_model"
		params["modelId"] = value
	case category == "mode" && len(modes) > 0:
		if !slices.ContainsFunc(modes, func(mode ModeDefinition) bool { return mode.ID == value }) {
			return unavailable
		}
		method = "session/set_mode"
		params["modeId"] = value
	default:
		id := category
		if options != nil || category == "thought_level" {
			option := acpOption(options, category)
			if !option.contains(value) {
				return unavailable
			}
			id = option.id
		}
		params["configId"] = id
		params["value"] = value
	}
	result, err := s.rpcCall(ctx, method, params)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if options, ok := result["configOptions"].([]any); ok {
		s.applyNegotiatedConfigOptionsLocked(options)
	} else if !requireModelConfirmation && !requireModeConfirmation {
		switch category {
		case "model":
			s.model = value
		case "mode":
			s.modeID = value
		case "thought_level":
			s.thinking = value
		}
	}
	if requireModelConfirmation && (s.negotiatedSelectionRevisions["model"] <= modelRevision || s.negotiatedSelections["model"] != value) {
		return fmt.Errorf("ACP agent did not confirm model selection %q", value)
	}
	if requireModeConfirmation && (s.negotiatedSelectionRevisions["mode"] <= modeRevision || acpOption(s.configOptions, "mode").current != value) {
		return fmt.Errorf("ACP agent did not confirm mode selection %q", value)
	}
	return nil
}

// GetCommands returns the commands the agent announced.
//
// The first read waits for the inventory to go quiet: MiniMax sends its built-ins twice and a third
// batch with every discovered skill about 350ms later, so answering after the first batch listed the
// built-ins and none of the skills.
func (s *ACPSession) GetCommands(ctx context.Context) ([]sdk.SlashCommand, error) {
	s.settleCommands(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdk.SlashCommand, len(s.commands))
	copy(out, s.commands)
	if isAntigravity(s.provider) {
		for index := range out {
			out[index].Kind = agyCommandKind(out[index].Name)
		}
	}
	return out, nil
}

const (
	// The quiet window has to exceed the gap between an agent's own batches.
	acpCommandQuietWindow = 600 * time.Millisecond
	// ...and the whole wait is bounded for agents that publish once or never.
	acpCommandWaitTimeout = 1500 * time.Millisecond
	acpCommandPollWindow  = 25 * time.Millisecond
)

// acpSlowCommandProviders publish their inventory seconds after session/new, so the generic budget
// would answer with an empty palette. Ported from the node daemon's per-provider
// initialCommandsWaitTimeoutMs (cursor/kiro/trae = 10s).
var acpSlowCommandProviders = map[string]time.Duration{
	"cursor":       10 * time.Second,
	"kiro":         10 * time.Second,
	"trae":         10 * time.Second,
	"traecli":      10 * time.Second,
	"mistral-vibe": 10 * time.Second,
}

func (s *ACPSession) commandWaitTimeout() time.Duration {
	if timeout, ok := acpSlowCommandProviders[s.provider]; ok {
		return timeout
	}
	return acpCommandWaitTimeout
}

// mapKiroAvailableCommands merges the two lists Kiro reports. Built-ins carry a leading "/" and
// skills/prompts carry a "skill:" server name; names are stored without the slash because the
// composer prepends it on insertion.
func mapKiroAvailableCommands(lists ...any) []sdk.SlashCommand {
	var out []sdk.SlashCommand
	seen := map[string]bool{}
	for _, list := range lists {
		entries, _ := list.([]any)
		for _, rawEntry := range entries {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			name, _ := entry["name"].(string)
			name = strings.TrimLeft(strings.TrimSpace(name), "/")
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			description, _ := entry["description"].(string)
			hint := ""
			if meta, ok := entry["meta"].(map[string]any); ok {
				hint, _ = meta["hint"].(string)
			}
			kind := "command"
			if serverName, _ := entry["serverName"].(string); strings.HasPrefix(serverName, "skill:") {
				kind = "skill"
			}
			out = append(out, sdk.SlashCommand{
				Name:         name,
				Description:  description,
				ArgumentHint: hint,
				Kind:         kind,
				Source:       "acp",
			})
		}
	}
	return out
}

func (s *ACPSession) settleCommands(ctx context.Context) {
	s.mu.Lock()
	settled := s.commandsSettled
	s.mu.Unlock()
	if settled {
		return
	}
	deadline := time.Now().Add(s.commandWaitTimeout())
	for {
		s.mu.Lock()
		if s.commandsSettled || s.closed {
			s.mu.Unlock()
			return
		}
		lastUpdate := s.commandsUpdatedAt
		s.mu.Unlock()

		remaining := time.Until(deadline)
		if remaining <= 0 {
			// An agent that has not published by now may publish later, but every read must not pay the
			// timeout again: the wait is a one-shot startup cost.
			s.markCommandsSettled()
			return
		}
		if !lastUpdate.IsZero() && time.Since(lastUpdate) >= acpCommandQuietWindow {
			break
		}
		wait := acpCommandPollWindow
		if remaining < wait {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	s.markCommandsSettled()
}

func (s *ACPSession) markCommandsSettled() {
	s.mu.Lock()
	s.commandsSettled = true
	s.mu.Unlock()
}

func (s *ACPSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.pendingPermissions))
	for _, p := range s.pendingPermissions {
		out = append(out, p)
	}
	return out
}

func (s *ACPSession) RespondToPermission(requestID string, resp map[string]any) error {
	s.mu.Lock()
	rpcID, ok := s.permissionRPCIDs[requestID]
	request := s.pendingPermissions[requestID]
	if !ok || request == nil {
		s.mu.Unlock()
		return fmt.Errorf("unknown ACP permission request %q", requestID)
	}
	var result map[string]any
	var err error
	if form := s.elicitationForms[requestID]; form != nil {
		if isAntigravity(s.provider) {
			result, err = antigravityFormResult(form, request, resp)
		} else {
			result, err = form.result(resp)
		}
	} else {
		var selected map[string]any
		selected, err = acpPermissionOutcome(request, resp)
		result = map[string]any{"outcome": selected}
	}
	if err != nil {
		s.mu.Unlock()
		return err
	}
	owner := s.permissionTurns[requestID]
	delete(s.permissionRPCIDs, requestID)
	s.mu.Unlock()
	if owner != "" && resp["behavior"] == "deny" && resp["interrupt"] == true {
		err = s.sendTurnCancel(context.Background(), owner)
	}
	if err == nil {
		err = s.sendJSON(map[string]any{"jsonrpc": "2.0", "id": rpcID, "result": result})
	}
	s.mu.Lock()
	s.settlePermissionLocked(requestID, rpcID, err)
	if s.antigravity.deferred {
		s.scheduleAntigravitySettlementLocked()
	}
	s.mu.Unlock()
	return err
}

func acpPermissionOutcome(request, resp map[string]any) (map[string]any, error) {
	metadata, _ := request["metadata"].(map[string]any)
	rawOptions, _ := metadata["options"].([]any)
	behavior, _ := resp["behavior"].(string)
	selectedID, _ := resp["selectedActionId"].(string)
	var selected map[string]any
	if selectedID != "" {
		for _, raw := range rawOptions {
			option, _ := raw.(map[string]any)
			if id, _ := option["optionId"].(string); id == selectedID {
				selected = option
				break
			}
		}
		if selected == nil {
			return nil, fmt.Errorf("unknown ACP permission option %q", selectedID)
		}
		kind, _ := selected["kind"].(string)
		if (behavior == "allow") != strings.HasPrefix(kind, "allow") {
			return nil, fmt.Errorf("ACP permission option %q does not match behavior %q", selectedID, behavior)
		}
	} else {
		kinds := []string{"allow_once", "allow_always"}
		if behavior == "deny" {
			kinds = []string{"reject_once", "reject_always"}
		}
		for _, wanted := range kinds {
			for _, raw := range rawOptions {
				option, _ := raw.(map[string]any)
				if kind, _ := option["kind"].(string); kind == wanted {
					selected = option
					break
				}
			}
			if selected != nil {
				break
			}
		}
	}
	outcome := map[string]any{"outcome": "cancelled"}
	if selected != nil {
		outcome = map[string]any{"outcome": "selected", "optionId": selected["optionId"]}
	}
	return outcome, nil
}

func (s *ACPSession) OnEvent(fn func(map[string]any)) func() {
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

func (s *ACPSession) sentItemLocked(index int) *sdk.TimelineItem {
	for _, frame := range s.frames.Pending() {
		if frame.Kind == "tool_call" && frame.Row == index {
			return frame.Visible
		}
	}
	entry := s.timeline[index]
	if entry.Seq == 0 {
		return nil
	}
	item := entry.Item
	return &item
}

// flushFramesLocked keeps timeline sequence assignment after coalescing, as Pi does.
func (s *ACPSession) flushFramesLocked() []map[string]any {
	frames := s.frames.Take()
	if len(frames) == 0 {
		return nil
	}
	events := make([]map[string]any, 0, len(frames))
	for _, frame := range frames {
		if frame.Row < 0 || frame.Row >= len(s.timeline) {
			continue
		}
		s.streamSeq++
		entry := &s.timeline[frame.Row]
		if entry.Seq == 0 {
			entry.Seq = s.streamSeq
		}
		entry.SeqEnd = s.streamSeq
		item := frame.Item
		if frame.Kind == "tool_call" {
			item = entry.Item
		}
		events = append(events, map[string]any{
			"type": "byspace_stream_timeline", "seq": s.streamSeq,
			"turnId": frame.TurnID, "item": item,
		})
	}
	return events
}

func (s *ACPSession) flushFramesOnTimer() {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	events := s.flushFramesLocked()
	subs := s.copySubscribersLocked()
	s.mu.Unlock()
	s.deliverEvents(subs, events)
}

func (s *ACPSession) deliverEvents(subs []func(map[string]any), events []map[string]any) {
	s.mu.Lock()
	s.delivering++
	s.mu.Unlock()
	s.deliverRegisteredEvents(subs, events)
}

func (s *ACPSession) deliverRegisteredEvents(subs []func(map[string]any), events []map[string]any) {
	defer func() {
		s.mu.Lock()
		s.delivering--
		if s.delivering == 0 && s.deliveryCond != nil {
			s.deliveryCond.Broadcast()
		}
		closeRequested := s.closeRequested && s.delivering == 0
		s.mu.Unlock()
		if closeRequested {
			_ = s.Close()
		}
	}()
	for _, fn := range subs {
		for _, event := range events {
			fn(event)
		}
	}
}

// CloseAndWait drains active subscriber callbacks without changing Close's reentrant semantics.
func (s *ACPSession) CloseAndWait() error {
	for {
		s.mu.Lock()
		if s.deliveryCond == nil {
			s.deliveryCond = sync.NewCond(&s.mu)
		}
		for s.delivering > 0 {
			s.deliveryCond.Wait()
		}
		s.mu.Unlock()
		err := s.Close()
		s.mu.Lock()
		drained := s.closed && s.delivering == 0
		s.mu.Unlock()
		if drained || err != nil {
			return err
		}
	}
}

func (s *ACPSession) Close() error {
	// A subscriber may close the session from any event callback. Closing discards the tail instead
	// of calling that subscriber again, which would deadlock a once-guarded close.
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.closeACPProcess()
		return nil
	}
	if s.delivering > 0 {
		s.closeRequested = true
		s.mu.Unlock()
		return nil
	}
	s.closeRequested = false
	s.closed = true
	s.clearPermissionsLocked()
	s.status = "closed"
	frames := s.finishCancellationLocked("Session closed")
	if s.agy != nil {
		s.agy.close()
		frames = append(frames, s.agy.takeEvents()...)
	}
	s.frames.Stop()
	subs := s.copySubscribersLocked()
	s.eventSubscribers = make(map[int]func(map[string]any))
	s.mu.Unlock()
	s.deliverEvents(subs, frames)
	s.closeACPProcess()
	return nil
}

func (s *ACPSession) closeACPProcess() {
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		if s.waitDone != nil {
			select {
			case <-s.waitDone:
				return
			case <-time.After(2 * time.Second):
			}
		}
		_ = s.cmd.Process.Kill()
		if s.waitDone != nil {
			<-s.waitDone
		}
	}
}

// sliceLines returns the requested window of `content`, or "" when no window was asked for.
//
// Ported from readTextFile. ACP line numbers are 1-based and `limit` counts lines, so an agent
// asking for line 1 with limit 20 wants lines 1..20.
func sliceLines(content string, params map[string]any) string {
	line, hasLine := numericParam(params, "line")
	limit, hasLimit := numericParam(params, "limit")
	if !hasLine && !hasLimit {
		return ""
	}
	lines := strings.Split(content, "\n")
	start := 0
	if hasLine && line > 1 {
		start = line - 1
	}
	if start > len(lines) {
		return ""
	}
	end := len(lines)
	if hasLimit && limit > 0 && start+limit < end {
		end = start + limit
	}
	return strings.Join(lines[start:end], "\n")
}

// numericParam reads a JSON number from params.
func numericParam(params map[string]any, key string) (int, bool) {
	switch value := params[key].(type) {
	case float64:
		return int(value), true
	case int:
		return value, true
	case int64:
		return int(value), true
	default:
		return 0, false
	}
}

// acpUsageFromResult reads the usage a session/prompt result carries.
//
// ACP spells the cache bucket `cachedReadTokens`; everything else lines up with the daemon's
// AgentUsage. A provider that reports nothing yields nil, and the agent shows no usage.
func acpUsageFromResult(res map[string]any) *sdk.AgentUsage {
	usage, _ := res["usage"].(map[string]any)
	if usage == nil {
		return nil
	}
	entry := &sdk.AgentUsage{
		InputTokens:       intField(usage, "inputTokens"),
		OutputTokens:      intField(usage, "outputTokens"),
		CachedInputTokens: intField(usage, "cachedReadTokens"),
	}
	if entry.InputTokens == 0 && entry.OutputTokens == 0 && entry.CachedInputTokens == 0 {
		return nil
	}
	return entry
}
