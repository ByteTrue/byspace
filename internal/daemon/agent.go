package daemon

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"regexp"
	"strings"
	"sync"
)

type agentSessions struct {
	lastPageStats timelineStats
	idle          map[string]*idleRuntime
	openCode      openCodeServers
	probes        map[string]*catalogProbe
	probeSlots    chan struct{}
	updates       map[string]result
	instances     result
	catalogs      map[string]toolCatalog
	waiting       map[string]chan struct{}
	codexCatalogs map[string]*modelCatalog
	running       map[string]*agentRun
	ctx           context.Context
	cancel        context.CancelFunc
	group         sync.WaitGroup
}
type agentRun struct {
	staleRuntime    bool
	parked          bool
	instructions    string
	voice           *voiceTurn
	usageGrant      *usageSource
	usageReport     string
	scheduled       bool
	heartbeat       string
	onExit          func()
	interrupted     bool
	delegated       bool
	authorized      func() bool
	allowed         map[string]bool
	systemPrompt    string
	receipt         string
	disposed        bool
	cancel          context.CancelFunc
	sawCommand      bool
	background      []result
	stopBackground  chan backgroundStop
	attachments     []result
	control         *turnControl
	commandReply    *commandReply
	creationReplies []func(creation)

	registered      func() error
	replies         []func(string)
	pending         map[string]codexMessage
	streamed        map[string]bool
	nativeMessageID string
	a               *access
	agent           result
	client          *codexProcess
	owner           account
	text, messageID string
}

var agentUUID = regexp.MustCompile("^[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}$")

func (a *access) startAgents(ctx context.Context) {
	a.sessions.ctx, a.sessions.cancel = context.WithCancel(ctx)
	a.sessions.idle = make(map[string]*idleRuntime)
	a.sessions.group.Add(1)
	go a.watchIdle(a.sessions.ctx)
	a.sessions.waiting = make(map[string]chan struct{})
	a.sessions.running = make(map[string]*agentRun)
}
func (a *access) stopAgents() {
	a.mu.Lock()
	a.invalidateIdle()
	a.sessions.cancel()
	a.mu.Unlock()
	a.sessions.group.Wait()
}
func (a *access) runAgent(run *agentRun, register bool, ready func(error)) {
	id := str(run.agent["id"])
	if a.sessions.ctx.Err() != nil || a.sessions.running[id] != nil {
		ready(errors.New("Agent busy"))
		return
	}
	if !register && run.systemPrompt == "" {
		err := a.db.QueryRow("SELECT prompt FROM agent_instructions WHERE agent=?", id).Scan(&run.systemPrompt)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			ready(errors.New("Cannot load agent instructions"))
			return
		}
	}
	provider := str(run.agent["provider"])
	run.usageGrant = a.usage[provider]
	if g := run.usageGrant; g != nil && len(g.rows) == 1 {
		run.usageReport = str(g.rows[0]["id"])
	}
	options := run.launchOptions()
	run.instructions = str(options["developerInstructions"])
	launch, e := a.providerLaunchWithOptions(provider, options)
	if e != nil {
		ready(e)
		return
	}
	ctx, cancel := context.WithCancel(a.sessions.ctx)
	if run.delegated && !a.codexInstance(provider) {
		ready(errors.New("Delegation requires a managed Codex instance"))
		cancel()
		return
	}
	idle := a.claimIdle(run)
	if idle != nil {
		cancel()
		cancel = idle.cancel
	}
	run.cancel = cancel
	initial := maps.Clone(run.agent)
	a.sessions.running[id] = run
	if !register {
		a.settleWatches()
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		defer func() {
			if !run.parked {
				cancel()
			}
		}()
		defer func() {
			a.mu.Lock()
			if a.sessions.running[id] == run {
				delete(a.sessions.running, id)
				a.settleWatches()
			}
			if run.onExit != nil {
				run.onExit()
			}
			a.mu.Unlock()
		}()
		done := func(err error) {
			reason := ""
			if err != nil {
				reason = err.Error()
			}
			if run.messageID != "" {
				if _, e := a.db.Exec("UPDATE agent_messages SET outcome=? WHERE agent=? AND message=? AND outcome IS NULL", reason, id, run.messageID); e != nil {
					err = errors.New("Message outcome unknown")
					reason = err.Error()
				}
			}
			if (err != nil || run.text == "" && len(run.attachments) == 0) && a.sessions.running[id] == run {
				delete(a.sessions.running, id)
				a.settleWatches()
			}
			ready(err)
			for _, ack := range run.replies {
				ack(reason)
			}
			run.replies = nil
		}
		var proc *codexProcess
		var err error
		var thread string
		defer func() {
			if proc != nil && !run.parked {
				proc.close()
			}
		}()
		if idle != nil {
			if idle.probe != nil {
				<-idle.probe
			}
			proc = idle.client
			thread = str(object(initial["persistence"])["sessionId"])
		} else if proc, err = launch(ctx, str(run.agent["cwd"]), initial); err == nil {
			if proc.protocol == "" {
				thread, err = proc.thread(initial, options)
			} else {
				if proc.openCode != nil {
					proc.openCode.instructions = run.instructions
				}
				thread, err = proc.openTool(initial)
				if err == nil && proc.protocol == "omp" {
					tools, _ := options["dynamicTools"].([]result)
					if len(tools) > 0 {
						err = proc.setOmpTools(tools)
					}
				}
			}
		}
		a.mu.Lock()
		run.client = proc
		s := run.agent
		if run.disposed || run.authorized != nil && !run.authorized() {
			done(errors.New("Delegation or workspace no longer available"))
			a.mu.Unlock()
			return
		}
		if err == nil && proc.protocol != "" {
			for _, key := range []string{"currentModeId", "availableModes", "capabilities", "model", "providerCommands"} {
				s[key] = initial[key]
			}
			a.rememberCatalog(provider, str(s["cwd"]), proc.catalog)
		}
		if err == nil && !register && s["persistence"] == nil {
			s["persistence"] = result{"provider": provider, "sessionId": thread}
			if proc.handle != "" {
				object(s["persistence"])["nativeHandle"] = proc.handle
			}
			err = a.commitAgent(s, nil, false)
		}
		if err == nil && register {
			s["persistence"] = result{"provider": provider, "sessionId": thread}
			if proc.handle != "" {
				object(s["persistence"])["nativeHandle"] = proc.handle
			}
			err = a.writeAgentState(s, nil, true, 0, true, nil, run.systemPrompt)
			if err != nil {
				s["persistence"] = nil
			} else if run.registered != nil {
				err = run.registered()
			}
		}
		if err != nil {
			done(err)
			a.mu.Unlock()
			return
		}
		if run.text == "" && len(run.attachments) == 0 {
			run.park()
			done(nil)
			a.mu.Unlock()
			return
		}
		if run.heartbeat != "" {
			if err = run.heartbeatPrompt(); err != nil {
				done(err)
				a.mu.Unlock()
				return
			}
		} else if register {
			if err = run.prompt(); err != nil {
				done(err)
				a.mu.Unlock()
				return
			}
		}
		cwd := str(s["cwd"])
		a.mu.Unlock()
		userText := !run.delegated && !run.scheduled && run.heartbeat == "" && run.voice == nil
		if proc.protocol == "" || userText && len(run.attachments) == 0 && (proc.protocol == "pi" || proc.protocol == "omp") {
			if status, e := proc.userCommand(thread, run.text, !userText); status != "" || e != nil {
				a.mu.Lock()
				defer a.mu.Unlock()
				if run.disposed {
					done(errors.New("Agent archived"))
					return
				}
				if e == nil {
					s["status"], s["requiresAttention"], s["attentionReason"] = "idle", false, nil
					e = a.commitAgent(s, result{"type": "assistant_message", "text": status}, false)
					if e == nil && proc.protocol != "" {
						run.park()
					}
				}
				if e != nil {
					run.fail(e.Error())
				}
				delete(a.sessions.running, id)
				done(e)
				if e == nil {
					a.drain(id)
				}
				a.settleWatches()
				return
			}
		}
		text := run.text
		if run.voice != nil {
			text = "<spoken-input>\n" + text + "\n</spoken-input>\n<instruction>This message was spoken by the user. Respond using the speak tool only. Clarify ambiguous requests before acting.</instruction>"
		}
		var skills []result
		if proc.protocol == "" && userText {
			text, skills = proc.resolveUserText(cwd, text, len(run.attachments) == 0)
		}
		input := result{"threadId": thread, "input": append(skills, promptBlocks(text, run.attachments)...)}
		if s["thinkingOptionId"] != nil {
			input["effort"] = s["thinkingOptionId"]
		}
		var out result
		if proc.protocol == "" {
			out, e = proc.request("turn/start", input, nil)
		} else {
			userBlock := -1
			if userText && text != "" {
				userBlock = 0
				for _, v := range run.attachments {
					if v["contextKind"] == "chat_history" {
						userBlock++
					}
				}
			}
			out, e = proc.promptTool(thread, input, userBlock)
		}
		a.mu.Lock()
		if run.disposed {
			done(errors.New("Delegation or workspace no longer available"))
			a.mu.Unlock()
			return
		}
		if e != nil {
			run.fail(e.Error())
		} else {
			turn := str(object(out["turn"])["id"])
			s["activeTurn"] = result{"turnId": turn, "startedAt": nowISO()}
			if run.scheduled {
				object(s["activeTurn"])["scheduled"] = true
			}
			if _, e = a.db.Exec("INSERT INTO prompt_turns VALUES(?,?,?)", id, run.messageID, turn); e == nil {
				e = a.commitAgent(s, nil, false)
			}
			if e == nil {
				a.agentEvent(id, result{"type": "turn_started", "turnId": turn, "provider": provider}, nil)
			}
		}
		done(e)
		a.mu.Unlock()
		if e == nil {
			run.listen()
		}
	}()
}
func (r *agentRun) prompt() error {
	if r.messageID == "" {
		r.messageID = newAgentID()
	}
	s := r.agent
	delete(s, "nextTurnPending")
	s["pendingPermissions"] = []result{}
	s["status"], s["lastUserMessageAt"], s["requiresAttention"], s["attentionReason"] = "running", nowISO(), false, nil
	delete(s, "lastError")
	return r.a.commitAgent(s, r.userMessage(), false)
}
func (r *agentRun) userMessage() result {
	item := result{"type": "user_message", "text": r.text, "messageId": r.messageID, "clientMessageId": r.messageID, "author": result{"accountId": r.owner.ID, "label": r.owner.Label, "avatarRevision": r.owner.AvatarRevision}}
	for _, v := range r.attachments {
		if v["role"] == "image" && v["type"] == "uploaded_file" {
			item["images"] = append(array(item["images"]), v)
		}
	}
	if r.receipt != "" {
		item["receipt"] = r.receipt
	}
	return item
}
func (r *agentRun) fail(msg string) {
	if r.disposed {
		return
	}
	s := r.agent
	s["status"], s["lastError"], s["requiresAttention"], s["attentionReason"], s["attentionTimestamp"] = "error", msg, true, "error", nowISO()
	s["activeTurn"], s["pendingPermissions"] = nil, []result{}
	if r.a.commitAgent(s, result{"type": "assistant_message", "text": "[System Error] " + msg}, false) == nil {
		r.a.agentEvent(str(s["id"]), result{"type": "turn_failed", "provider": s["provider"], "error": msg}, nil)
	}
}
func (in *agentInput) validate() error {
	if len([]rune(strings.TrimSpace(in.Config.Title))) > 200 {
		return errors.New("Agent title exceeds 200 characters")
	}
	if !agentUUID.MatchString(in.AgentID) || in.Internal || len(in.Config.McpServers) > 0 || len(in.Env) > 0 || len(in.Config.ToolPolicy) > 0 || len(in.Config.ProviderOptions) > 0 {
		return errors.New("Unsupported Codex session options")
	}
	if strings.ContainsRune(in.Config.Model, 0) {
		return errors.New("Invalid model")
	}
	if in.Labels == nil {
		in.Labels = map[string]string{}
	}
	return nil
}
