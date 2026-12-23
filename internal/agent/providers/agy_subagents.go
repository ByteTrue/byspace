package providers

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Lifecycle and replay boundaries follow pinned a657c855, antigravity-provider/server/subagents.ts.
// Unlike its resemblance scoring, parent tool links below require a native conversation ID.
const agyMaxDepth = 8
const agyMaxItems = 200
const agyMaxBytes = 2 * 1024 * 1024
const agyPollInterval = 250 * time.Millisecond
const agyInvokeGrace = 10 * time.Second

type agyPendingCall struct {
	id, name string
	args     map[string]any
	emitted  bool
}
type agyOwner struct {
	id, parent               string
	depth, index             int
	reader                   agyTranscript
	pending                  []*agyPendingCall
	descriptor               sdk.SubagentDescriptor
	hidden, closed           bool
	rows                     []sdk.TimelineEntry
	rowIndex                 map[string]int
	bytes, turn, revision    int
	wake                     time.Time
	planner, tools, received bool
	plannerStatus, lastError string
}
type agyInvocation struct {
	name     string
	item     sdk.TimelineItem
	input    map[string]any
	output   any
	handled  bool
	finished time.Time
}

// All observer state is guarded by the owning ACP session's mu. Its poller shares emitMu with
// native notifications so transcript lifecycle transitions cannot overtake ACP tool snapshots.
type agySubagents struct {
	session       *ACPSession
	base          string
	root          *agyOwner
	owners        map[string]*agyOwner
	order         []*agyOwner
	calls         map[string]*agyInvocation
	ready, replay bool
	stop          chan struct{}
	events        []map[string]any
}

func nonEmptyPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (s *ACPSession) initAGYSubagents(cfg LaunchConfig, args, env []string) {
	if s.provider != "agy" && s.provider != "antigravity" {
		return
	}
	// A shell, remote transport or container owns its own filesystem namespace.
	command := strings.TrimSuffix(strings.ToLower(filepath.Base(s.cmd.Path)), ".exe")
	switch command {
	case "ssh", "docker", "podman", "wsl", "cmd", "powershell", "pwsh", "sh", "bash", "zsh", "fish":
		return
	}
	base := agyAppData(args, env, cfg.ProviderConfig)
	if base == "" || !agySessionID.MatchString(s.sessionID) {
		return
	}
	s.agy = &agySubagents{session: s, base: base, owners: map[string]*agyOwner{}, calls: map[string]*agyInvocation{}, replay: cfg.SessionHandle != "", stop: make(chan struct{})}
	a := s.agy
	a.root = &agyOwner{id: s.sessionID, reader: agyTranscript{base: base, id: s.sessionID, path: agyTranscriptPath(base, s.sessionID)}}
	a.owners[a.root.id] = a.root
	a.order = append(a.order, a.root)
}
func (s *ACPSession) readyAGYSubagents() {
	s.mu.Lock()
	a := s.agy
	if a == nil {
		s.mu.Unlock()
		return
	}
	if a.replay {
		a.poll(true)
		for _, o := range a.order[1:] {
			if !o.closed && !o.hidden {
				a.cancelPending(o)
				a.finish(o, agyTerminal(o.plannerStatus))
			}
		}
	} else {
		// Baseline topology remains addressable for explicit sends, but cannot leak historical rows.
		for i := 0; i < len(a.order); i++ {
			o := a.order[i]
			o.reader.scan(func(step agyTranscriptStep) { a.step(o, step, false) })
			o.pending = nil
		}
		for _, o := range a.order[1:] {
			o.reader.seekEnd()
		}
	}
	a.replay = false
	a.ready = true
	a.events = nil
	stop := a.stop
	s.mu.Unlock()
	go s.runAGYPoller(stop)
}

func (s *ACPSession) runAGYPoller(stop <-chan struct{}) {
	timer := time.NewTimer(agyPollInterval)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
			s.pollAGYSubagents()
			// A scan can outlast the interval. Schedule from completion rather
			// than immediately consuming a ticker event queued during file I/O.
			timer.Reset(agyPollInterval)
		}
	}
}
func (s *ACPSession) pollAGYSubagents() {
	// Native updates and terminal settlement already drain the observer. A
	// background refresh must not queue another full scan behind those paths.
	if !s.emitMu.TryLock() {
		return
	}
	defer s.emitMu.Unlock()
	if !s.mu.TryLock() {
		return
	}
	a := s.agy
	if a == nil || !a.ready || s.closed {
		s.mu.Unlock()
		return
	}
	active := false
	for _, o := range a.order[1:] {
		if !o.closed && !o.hidden && o.descriptor.Status == "running" {
			active = true
			break
		}
	}
	for _, call := range a.calls {
		if call.name == "invoke_subagent" && (call.finished.IsZero() || time.Since(call.finished) < agyInvokeGrace) {
			active = true
			break
		}
	}
	if active {
		a.poll(false)
	}
	events := a.takeEvents()
	subs := s.copySubscribersLocked()
	s.delivering++
	s.mu.Unlock()
	s.deliverRegisteredEvents(subs, events)
}
func (a *agySubagents) takeEvents() []map[string]any {
	events := a.events
	a.events = nil
	return events
}
func (a *agySubagents) changed(o *agyOwner) {
	if o.hidden {
		return
	}
	o.descriptor.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	a.events = append(a.events, map[string]any{"type": "byspace_provider_subagents", "action": "upsert", "subagent": o.descriptor})
}
func (a *agySubagents) open(o *agyOwner) {
	if o == nil || !o.hidden || o.closed {
		return
	}
	if o.parent != a.root.id {
		a.open(a.owners[o.parent])
	}
	o.hidden = false
	o.descriptor.Status = "completed"
	a.changed(o)
}
func (a *agySubagents) start(o *agyOwner, wake time.Time) {
	if o.closed {
		return
	}
	a.open(o)
	if o.descriptor.Status == "running" {
		if !wake.IsZero() {
			o.wake = wake
		}
		return
	}
	o.turn++
	o.revision++
	o.descriptor.Status = "running"
	o.wake = wake
	o.planner = false
	o.tools = false
	o.received = false
	o.plannerStatus = ""
	o.lastError = ""
	a.changed(o)
}
func (a *agySubagents) finish(o *agyOwner, status string) {
	if o.hidden || o.closed || o.descriptor.Status != "running" {
		return
	}
	o.descriptor.Status = status
	o.revision++
	a.changed(o)
}
func (a *agySubagents) append(o *agyOwner, id string, item sdk.TimelineItem, timestamp string) bool {
	if o.hidden || o.closed {
		return false
	}
	index, seen := o.rowIndex[id]
	if !seen && len(o.rows) >= agyMaxItems {
		return false
	}
	data, _ := json.Marshal(item)
	if o.bytes+len(data) > agyMaxBytes {
		if !seen || item.Type != "tool_call" || item.Status == "running" {
			return false
		}
		item.Detail = map[string]any{"type": "plain_text", "label": item.Name, "text": "Output omitted"}
		if item.Status == "failed" {
			item.Error = map[string]any{"message": "Tool output omitted"}
		}
		data, _ = json.Marshal(item)
	}
	o.bytes += len(data)
	if seen {
		o.rows[index].Item = item
		return true
	}
	if timestamp == "" {
		timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	o.rowIndex[id] = len(o.rows)
	o.rows = append(o.rows, sdk.TimelineEntry{Seq: len(o.rows) + 1, TurnID: fmt.Sprintf("%s:turn:%d", o.id, o.turn), Timestamp: timestamp, Item: item})
	return true
}
func agyTool(call *agyPendingCall, status, output, errText string) sdk.TimelineItem {
	item := sdk.TimelineItem{Type: "tool_call", CallID: call.id, Name: call.name, Status: status, Detail: sdk.BuildToolCallDetail(call.name, call.args, output)}
	if status == "failed" {
		if errText == "" {
			errText = "Tool failed"
		}
		item.Error = map[string]any{"message": errText}
	}
	return item
}
func (a *agySubagents) cancelPending(o *agyOwner) {
	for _, call := range o.pending {
		if call.emitted {
			a.append(o, call.id, agyTool(call, "canceled", "", ""), "")
		}
	}
	o.pending = nil
}
func (a *agySubagents) closeTree(o *agyOwner) {
	if o == nil || o.closed {
		return
	}
	for _, child := range a.order[1:] {
		if child.parent == o.id {
			a.closeTree(child)
		}
	}
	a.cancelPending(o)
	a.finish(o, "canceled")
	o.closed = true
}
func (a *agySubagents) close() {
	if a.stop == nil {
		return
	}
	close(a.stop)
	a.stop = nil
	for _, o := range a.order[1:] {
		if o.parent == a.root.id {
			a.closeTree(o)
		}
	}
}
func (a *agySubagents) poll(replay bool) {
	// Every pass uses a fixed file-size snapshot; do not chase continuously growing files.
	for i := 0; i < len(a.order); i++ {
		o := a.order[i]
		if o.closed || (o != a.root && o.hidden) {
			continue
		}
		a.drain(o, time.Time{}, replay)
	}
	for _, o := range a.order[1:] {
		if o.received && o.planner && !o.tools && len(o.pending) == 0 {
			a.finish(o, agyTerminal(o.plannerStatus))
		}
	}
}
func (a *agySubagents) drain(o *agyOwner, boundary time.Time, replay bool) bool {
	crossed := false
	o.reader.scan(func(step agyTranscriptStep) {
		sender := agySender.FindStringSubmatch(step.Content)
		incoming := step.Type == "SYSTEM_MESSAGE" && len(sender) > 1 && sender[1] != "system"
		at := agyStepTime(step)
		if !crossed && incoming && !boundary.IsZero() && at.After(boundary) {
			a.finish(o, agyTerminal(o.plannerStatus))
			crossed = true
		}
		a.step(o, step, true)
	})
	return crossed
}
func (a *agySubagents) discover(owner *agyOwner, call *agyPendingCall, created agyCreatedChild, emit bool, at string) bool {
	if created.ID == a.root.id || a.owners[created.ID] != nil || owner.depth >= agyMaxDepth {
		return false
	}
	now := at
	if now == "" {
		now = time.Now().UTC().Format(time.RFC3339Nano)
	}
	role := agyString(call.args, "Role")
	if role == "" {
		role = agyString(call.args, "TypeName")
	}
	prompt := agyString(call.args, "Prompt")
	cwd := a.session.cwd
	if owner != a.root && owner.descriptor.Cwd != nil {
		cwd = *owner.descriptor.Cwd
	}
	if len(created.Workspaces) > 0 {
		if path := agyFileURI(created.Workspaces[0]); path != "" {
			cwd = path
		}
	}
	descriptor := sdk.SubagentDescriptor{ID: created.ID, Provider: a.session.provider, Status: "completed", CreatedAt: now, UpdatedAt: now, SessionID: created.ID, Title: nonEmptyPtr(role), Description: nonEmptyPtr(prompt), Cwd: nonEmptyPtr(cwd)}
	if owner != a.root {
		descriptor.ParentSubagentID = nonEmptyPtr(owner.id)
		descriptor.ToolCallID = nonEmptyPtr(call.id)
	}
	path := agyTranscriptPath(a.base, created.ID)
	if uriPath := agyFileURI(created.LogURI); uriPath != "" && agyWithin(filepath.Join(a.base, "brain", created.ID), uriPath) && filepath.Base(uriPath) == "transcript.jsonl" {
		path = uriPath
	}
	child := &agyOwner{id: created.ID, parent: owner.id, depth: owner.depth + 1, hidden: true, reader: agyTranscript{base: a.base, id: created.ID, path: path, files: a.root.reader.files}, descriptor: descriptor, rowIndex: map[string]int{}}
	a.owners[child.id] = child
	a.order = append(a.order, child)
	if emit {
		a.start(child, time.Time{})
	}
	if owner != a.root && emit && call.emitted {
		item := agyTool(call, "completed", "", "")
		item.Detail = agyChildDetail(child)
		a.append(owner, call.id, item, at)
	}
	a.linkNativeCalls(child)
	return true
}
func agyChildDetail(child *agyOwner) map[string]any {
	detail := map[string]any{"type": "sub_agent", "childSessionId": child.id, "log": ""}
	if child.descriptor.Title != nil {
		detail["subAgentType"] = *child.descriptor.Title
	}
	if child.descriptor.Description != nil {
		detail["description"] = *child.descriptor.Description
	}
	return detail
}
func (a *agySubagents) step(o *agyOwner, step agyTranscriptStep, emit bool) {
	index := o.index
	if step.Index != nil {
		index = *step.Index
	}
	o.index = max(o.index, index+1)
	id := fmt.Sprintf("%s:%d", o.id, index)
	isChild := o != a.root
	switch step.Type {
	case "USER_INPUT":
		if !isChild || !emit {
			return
		}
		text := strings.TrimSpace(step.Content)
		if start := strings.Index(text, "<USER_REQUEST>"); start >= 0 {
			text = text[start+14:]
			if end := strings.Index(text, "</USER_REQUEST>"); end >= 0 {
				text = text[:end]
			}
		}
		if text != "" {
			a.append(o, id, sdk.TimelineItem{Type: "user_message", Text: strings.TrimSpace(text)}, step.CreatedAt)
		}
	case "SYSTEM_MESSAGE":
		if !emit {
			return
		}
		match := agySender.FindStringSubmatch(step.Content)
		if len(match) < 2 {
			return
		}
		sender := match[1]
		body := agyBody(step.Content)
		if sender == "system" {
			if idle := agyIdle.FindStringSubmatch(body); len(idle) > 1 {
				target := a.owners[idle[1]]
				if target != nil && target.parent == o.id {
					a.settleIdle(target, agyStepTime(step))
				}
			}
			return
		}
		if child := a.owners[sender]; child != nil && child.parent == o.id && !child.hidden && !child.closed {
			child.received = true
			a.drain(child, time.Time{}, false)
			if child.planner && !child.tools && len(child.pending) == 0 {
				a.finish(child, agyTerminal(child.plannerStatus))
			}
			if isChild {
				a.start(o, agyStepTime(step))
			}
			return
		}
		if isChild && a.ancestor(o, sender) {
			a.start(o, agyStepTime(step))
			if body != "" {
				a.append(o, id, sdk.TimelineItem{Type: "user_message", Text: body}, step.CreatedAt)
			}
		}
	case "ERROR_MESSAGE":
		if isChild && emit {
			o.lastError = step.Error
			if o.lastError == "" {
				o.lastError = step.Content
			}
			a.append(o, id, sdk.TimelineItem{Type: "error", Message: o.lastError}, step.CreatedAt)
		}
	case "PLANNER_RESPONSE":
		for _, call := range o.pending {
			if call.emitted && emit {
				a.append(o, call.id, agyTool(call, "completed", "", ""), step.CreatedAt)
			}
		}
		o.pending = nil
		if isChild {
			o.planner = true
			o.tools = len(step.Calls) > 0
			o.plannerStatus = step.Status
			if step.Error != "" {
				o.lastError = step.Error
			}
		}
		if isChild && emit && strings.TrimSpace(step.Thinking) != "" {
			a.append(o, id+":reason", sdk.TimelineItem{Type: "reasoning", Text: strings.TrimSpace(step.Thinking)}, step.CreatedAt)
		}
		for i, raw := range step.Calls {
			call := &agyPendingCall{id: fmt.Sprintf("%s:call:%d:%d", o.id, index, i), name: raw.Name, args: agyDecodeArgs(raw.Args)}
			if isChild && emit {
				call.emitted = a.append(o, call.id, agyTool(call, "running", "", ""), step.CreatedAt)
			}
			o.pending = append(o.pending, call)
		}
		if isChild && emit && strings.TrimSpace(step.Content) != "" {
			a.append(o, id, sdk.TimelineItem{Type: "assistant_message", Text: step.Content}, step.CreatedAt)
		}
		if isChild && len(step.Calls) == 0 && (step.Status == "ERROR" || step.Status == "CANCELED") {
			a.finish(o, agyTerminal(step.Status))
		}
	case "GENERIC":
		if len(o.pending) == 0 {
			return
		}
		call := o.pending[0]
		o.pending = o.pending[1:]
		output := agyStripHeaders(step.Content)
		status := agyTerminal(step.Status)
		if call.name == "invoke_subagent" && status == "completed" {
			if created, ok := agyParseCreated(output); ok {
				if a.discover(o, call, created, emit, step.CreatedAt) {
					return
				}
				output = "Subagent " + created.ID + " was not expanded"
			}
		}
		if call.name == "manage_subagents" && status == "completed" {
			a.manage(o, call.args, output, emit, agyCompletedTime(step))
		}
		if call.name == "send_message" && status == "completed" && emit && !a.replay {
			a.wakeChild(agyString(call.args, "Recipient"))
		}
		if isChild && emit && call.emitted {
			a.append(o, call.id, agyTool(call, status, output, step.Error), step.CreatedAt)
		}
	}
}
func (a *agySubagents) ancestor(o *agyOwner, id string) bool {
	for o.parent != "" {
		if o.parent == id {
			return true
		}
		o = a.owners[o.parent]
		if o == nil {
			return false
		}
	}
	return false
}
func (a *agySubagents) settleIdle(o *agyOwner, at time.Time) {
	if o.hidden || o.closed {
		return
	}
	crossed := a.drain(o, at, false)
	if crossed || (!at.IsZero() && !o.wake.IsZero() && at.Before(o.wake)) || len(o.pending) > 0 {
		return
	}
	a.finish(o, agyTerminal(o.plannerStatus))
}
func (a *agySubagents) wakeChild(id string) {
	o := a.owners[id]
	if o == nil || o == a.root || o.closed {
		return
	}
	// Open before draining the parent's idle signal. The target's completed reply must not
	// be followed by another empty running turn from this same send.
	revision := o.revision
	if o.hidden {
		a.start(o, time.Time{})
		revision = o.revision
	}
	a.poll(false)
	if o.revision == revision && o.descriptor.Status != "running" {
		a.start(o, time.Time{})
	}
	a.drain(o, time.Time{}, false)
}
func (a *agySubagents) manage(owner *agyOwner, args map[string]any, output string, emit bool, at time.Time) {
	switch agyString(args, "Action") {
	case "kill":
		ids, _ := args["ConversationIds"].([]any)
		for _, raw := range ids {
			id, _ := raw.(string)
			if target := a.owners[id]; target != nil && a.ancestor(target, owner.id) {
				if emit {
					a.drainTree(target)
				}
				a.closeTree(target)
			}
		}
	case "kill_all":
		// Iterate only children existing at this transcript position, never later discoveries.
		targets := append([]*agyOwner(nil), a.order[1:]...)
		for _, target := range targets {
			if target.parent == owner.id {
				if emit {
					a.drainTree(target)
				}
				a.closeTree(target)
			}
		}
	case "list":
		if !emit {
			return
		}
		start := strings.IndexByte(output, '\n')
		if !strings.HasPrefix(output, "You have ") || start < 0 {
			return
		}
		var entries []struct {
			ID    string `json:"conversationId"`
			State string `json:"state"`
		}
		if json.NewDecoder(strings.NewReader(output[start+1:])).Decode(&entries) != nil {
			return
		}
		for _, entry := range entries {
			if target := a.owners[entry.ID]; target != nil && target.parent == owner.id && entry.State == "idle" {
				a.settleIdle(target, at)
			}
		}
	}
}
func (a *agySubagents) drainTree(o *agyOwner) {
	if o.closed || o.hidden {
		return
	}
	a.drain(o, time.Time{}, false)
	for _, child := range a.order[1:] {
		if child.parent == o.id {
			a.drainTree(child)
		}
	}
}

// ACP payloads may explicitly name a native child. Never infer ownership from Role/Prompt
// resemblance: concurrent attempts and retries can be textually identical.
func (a *agySubagents) linkNativeCalls(child *agyOwner) {
	if child.hidden || child.parent != a.root.id {
		return
	}
	for id, call := range a.calls {
		if call.name != "invoke_subagent" || call.item.Status == "failed" || call.item.Status == "canceled" {
			continue
		}
		output, ok := call.output.(string)
		if !ok {
			continue
		}
		created, ok := agyParseCreated(output)
		if !ok || created.ID != child.id {
			continue
		}
		child.descriptor.ToolCallID = nonEmptyPtr(id)
		index, ok := a.session.toolIndexByID[id]
		if !ok {
			continue
		}
		item := a.session.timeline[index].Item
		item.Detail = agyChildDetail(child)
		a.session.timeline[index].Item = item
		a.session.frames.AddToolCall(index, item, a.session.activeTurnID, a.session.sentItemLocked(index))
		a.changed(child)
	}
}
func (a *agySubagents) tool(item sdk.TimelineItem, update map[string]any) {
	call := a.calls[item.CallID]
	name, _ := update["name"].(string)
	if call == nil {
		if name != "invoke_subagent" && name != "send_message" && name != "manage_subagents" {
			return
		}
		call = &agyInvocation{}
		a.calls[item.CallID] = call
	}
	call.item = item
	if name, ok := update["name"].(string); ok && name != "" {
		call.name = name
	}
	if input, ok := update["rawInput"].(map[string]any); ok {
		call.input = input
	}
	if output, ok := update["rawOutput"]; ok {
		call.output = output
	}
	if item.Status != "running" && call.finished.IsZero() {
		call.finished = time.Now()
	}
	if call.name == "invoke_subagent" {
		for _, o := range a.order[1:] {
			a.linkNativeCalls(o)
		}
	}
	if !a.ready || a.replay || call.handled || item.Status != "completed" {
		return
	}
	switch call.name {
	case "send_message":
		id := agyString(call.input, "Recipient")
		if id == "" {
			return
		}
		call.handled = true
		a.wakeChild(id)
	case "manage_subagents":
		action := agyString(call.input, "Action")
		if action == "" {
			return
		}
		call.handled = true
		if action == "kill_all" {
			targets := append([]*agyOwner(nil), a.order[1:]...)
			a.poll(false)
			for _, o := range targets {
				if o.parent == a.root.id {
					a.drainTree(o)
					a.closeTree(o)
				}
			}
		} else {
			a.poll(false)
			a.manage(a.root, call.input, "", true, time.Time{})
		}
	}
}
func (a *agySubagents) turnEnd(outcome string) {
	for id, call := range a.calls {
		if call.finished.IsZero() {
			call.finished = time.Now()
		}
		if call.name != "invoke_subagent" || call.item.Status != "running" {
			continue
		}
		call.item.Status = outcome
		if index, ok := a.session.toolIndexByID[id]; ok {
			item := a.session.timeline[index].Item
			item.Status = outcome
			item.Error = nil
			if outcome == "failed" {
				item.Error = map[string]any{"message": "Turn failed"}
			}
			a.session.timeline[index].Item = item
			a.session.frames.AddToolCall(index, item, a.session.activeTurnID, a.session.sentItemLocked(index))
		}
	}
	if a.ready && !a.session.closed {
		a.poll(false)
	}
}
func (s *ACPSession) ListSubagents(parent string) []sdk.SubagentDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdk.SubagentDescriptor{}
	if s.agy == nil {
		return out
	}
	for _, o := range s.agy.order[1:] {
		if !o.hidden {
			d := o.descriptor
			d.ParentAgentID = parent
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}
func (s *ACPSession) GetSubagent(parent, id string) (sdk.SubagentDescriptor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agy != nil {
		if o := s.agy.owners[id]; o != nil && o != s.agy.root && !o.hidden {
			d := o.descriptor
			d.ParentAgentID = parent
			return d, true
		}
	}
	return sdk.SubagentDescriptor{}, false
}
func (s *ACPSession) SubagentTimeline(_, id string) ([]sdk.TimelineEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agy != nil {
		if o := s.agy.owners[id]; o != nil && !o.hidden {
			return append([]sdk.TimelineEntry(nil), o.rows...), nil
		}
	}
	return []sdk.TimelineEntry{}, nil
}
