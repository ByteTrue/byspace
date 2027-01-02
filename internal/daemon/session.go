package daemon

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

func (p *peer) localConnection() bool {
	return p.private || p.ws != nil && p.ws.link == nil && p.ws.Conn != nil && net.ParseIP(sourceIP(p.ws.RemoteAddr().String())).IsLoopback()
}

// Shared with the desktop host packaged in this binary.
const Version = "0.23.2"

// A physical connection, never clientId, owns the writer, liveness and subscriptions.
type peer struct {
	clientID                   string
	pushToken                  string
	renewAfter                 time.Time
	presence                   presence
	notices                    map[string]bool
	voice                      *voiceSession
	dict                       *dictation
	browser                    *browserCall
	boundedTimeline, rewindOps bool
	uploads                    map[string]*pendingFile
	downloads                  map[string]download
	files                      map[string]*fileWatch
	reviews                    map[string]*reviewWatch
	checkoutReads              int
	streams                    map[byte]*terminalStream
	terminalViews              map[string]terminalRequest
	private                    bool
	workspaceViews             map[string]*workspaceView
	archiveViews               map[string]*archiveView
	lastInfo                   result
	proven                     *credential
	events                     map[string][]string
	providerDirs               []string
	id, clientType, version    string
	info                       clientInfo
	connected                  time.Time
	ceiling                    []string
	subscriptions              map[string]string
	ws                         *sessionSocket
	account, credential        string
	flushed                    chan struct{}
	queue                      chan outbound
}

type outbound struct {
	afterWrite func()
	transfer   func() error
	binary     []byte
	stream     *terminalStream
	flushed    chan struct{}
	frame      result
	closeCode  int
}

func (p *peer) offer(msg outbound) {
	select {
	case p.queue <- msg:
	default:
		p.ws.Close()
	}
}

func (p *peer) emit(kind string, payload result) {
	msg := outbound{frame: result{"type": "session", "message": result{"type": kind, "payload": payload}}}
	if kind == "daemon.relay.set.response" || kind == "set_daemon_config_response" {
		msg.flushed = p.flushed
		p.flushed = nil
	}
	p.offer(msg)
}

// Advertise only updates to existing workspaces. The broader entityMetadata
// capability would also promise creation and updates on unrelated entities.
func localWorkspaceMetadataUpdate(p *peer, current account) bool {
	return p.private && p.account == "owner" && current.can("workspace.read") && current.can("workspace.manage")
}

func (a *access) serverInfo(p *peer) result {
	current := a.caller(p)
	name, _ := os.Hostname()
	_, gitErr := exec.LookPath("git")
	var credentialID any
	if p.credential != "" {
		credentialID = p.credential
	}
	return result{
		"status": "server_info", "protocolVersion": 1, "version": Version,
		"serverId": a.serverID, "hostname": name, "capabilities": a.speechCapabilities(),
		"permissions": current.Permissions, "currentAccount": current.summary(),
		"currentCredentialId": credentialID,
		"features": result{
			"workspaceMetadataUpdate": localWorkspaceMetadataUpdate(p, current),
			"archiveHeads":            a.localArchiveReader(p),
			"projectSuggestions":      p.private && p.account == "owner" && current.can("workspace.read"),
			"pushTokenRevocation":     true, "pushNotificationPreferences": true, "pushNotificationHidePreviews": true,
			"gitUnavailable": gitErr != nil,
			"commitsList":    true, "commitBaseClassification": true,
			"speechSettings": true, "localTtsUnavailable": !ttsReady(), "mcpServer": true, "mcpServerOAuth": true,
			"liveHeartbeats": true, "backgroundAgents": true, "backgroundWorkspaces": true, "providerSubagents": true, "projectedSubagentTimeline": true, "providerSubagentArchive": true, "agentDetach": true, "daemonToolsConfig": true, "skillManagement": true, "agentProfiles": true,
			"resumeOnStartupSetting": true, "idleRuntimeCleanupSetting": true, "metadataGenerationInstructions": true, "defaultSystemPrompt": true,
			"workspaceScriptTunnels": true, "tunnelProviders": true, "workspaceSetupRun": true, "workspaceSetupObservation": true, "workspaceScriptManagement": true,
			"agentBackgroundWork": true, "agentBackgroundWorkStop": true, "agentConfigApply": true, "rewind": true, "timelineRewindOperations": true, "providerSwitching": true, "imperativeProviderSwitch": true, "agentHistorySearch": true, "archivedAgentsFilter": true, "unarchiveAgent": true,
			"timelineFreshnessCheck": true, "agentTimelinePromptIndex": true, "agentForkContext": true, "agentForkContextCursor": true,
			"canonicalSubmittedPrompts": true, "agentMessageQueue": true, "nonAgentMessageQueue": true, "selectiveAgentTimeline": true, "agentTurnIdentity": true, "wholeTurnTimeline": true,

			"uploadedImageAttachments": true, "projectCustomIcon": true, "workspaceFileEditing": true, "fileByteWrites": true,
			"terminal-grapheme-widths": true, "terminal-input-mode-replay": true,
			"terminalCollection": true, "terminal-restore-modes": true, "terminal-size-ownership": true, "workspaceTerminals": true, "terminalCreateWithId": true, "terminalsSurviveRestart": true,
			"fsEntryOps": current.can("workspace.write"), "fsEntryDuplicate": current.can("workspace.write"),
			"usageSources": true, "providerUsageList": true, "usageReportUpdates": true, "usageSetting": p.localConnection() && p.account == "owner" && current.can("daemon.manage") && current.can("daemon.read"),
			"creationLifecycle": true, "agentRequestReceipts": true, "workspaceRequestReceipts": true,
			"providersSnapshot": true, "providersSnapshotCwd": true, "importSessionSearch": true, "importSessionWorkspaceTarget": true, "providerInstallation": true,
			"checkoutRemoteOps": true, "checkoutRefresh": true, "checkoutDiscardChanges": true, "forgeCheckDetails": true, "forgeProviders": true, "diffSubscription": true, "checkoutDiffAll": true,
			"fxProvider": true, "gooseProvider": true, "hermesProvider": true, "hopliteProvider": true,
			"providerOrder": true, "providerInstances": true, "providerRemoval": true, "providerShownModels": true,
			"checkoutWorktreeList": true, "worktreeBranchActions": true, "workspaceArchiveList": true, "workspaceArchiveCursor": true, "workspaceArchiveUndo": true, "workspaceRecovery": true, "workspaceArchiveWarnings": true,
			"projectRemovalRequiresArchivedWorktrees": true,
			"directorySync": true, "workspaceLabels": true, "workspaceSortTimes": true, "workspaceMultiplicity": true, "projectlessWorkspaces": true, "workspacePinning": true, "workspaceMarkUnread": true, "workspaceBaseBranch": true,
			"projectGithubClone": true, "stableProjectIdentity": true, "projectAdd": true, "projectRemove": true, "projectList": true, "projectCreateDirectory": true,
			"frameCodecs": []string{"deflate-raw"}, "binaryChunkingV1": true,
			"daemonStatusRpc": true, "daemonConfigReload": a.reloadConfig != nil, "relayControls": true, "relayConfig": true, "relayProtectedSecurity": true,
			"connectedClients": true, "daemonAccounts": true, "ownedSubscriptions": true,
			"daemonPasswordManagement": true, "independentHostPassword": true,
		},
		"passwordConfigured": a.password != "", "passwordManagedByEnv": a.envPassword,
		"localCredentialAuth": p.private,
	}
}

// Callers are always resolved against current grants. A client-supplied
// ceiling may narrow this connection, never increase an account's authority.
func (a *access) caller(p *peer) account {
	current := *a.data.account(p.account)
	if p.ceiling != nil {
		current.Permissions = slices.DeleteFunc(slices.Clone(current.Permissions), func(s string) bool { return !slices.Contains(p.ceiling, s) })
	}
	return current
}

func (p *peer) wants(event string) bool {
	for _, events := range p.events {
		if slices.Contains(events, event) {
			return true
		}
	}
	return false
}

// Each SDK observer owns its subscription, including overlapping event sets.
func (p *peer) emitEvent(event, kind string, data result) {
	for id, events := range p.events {
		if slices.Contains(events, event) {
			payload := maps.Clone(data)
			payload["subscriptionId"] = id
			p.emit(kind, payload)
		}
	}
}

func (a *access) notifyInfo(p *peer) {
	if !p.wants("status.server_info") {
		return
	}
	info := a.serverInfo(p)
	if !reflect.DeepEqual(info, p.lastInfo) {
		p.emitEvent("status.server_info", "status", info)
		p.lastInfo = info
	}
}

func (a *access) settings(next result) {
	a.refreshSpeech()
	next["features"] = a.readSpeech()
	next["providers"] = a.providerSettings()
	if reflect.DeepEqual(a.clientSettings, next) {
		return
	}
	a.clientSettings = next
	a.revokeSchedules()
	a.narrowAgentTools()
	for p := range a.peers {
		a.notifyInfo(p)
		if p.wants("status.daemon_config_changed") && a.caller(p).can("daemon.read") {
			p.emitEvent("status.daemon_config_changed", "status", result{"status": "daemon_config_changed", "config": a.profileSettingsFor(p)})
		}
	}
}

func (a *access) changed() {
	for id, idle := range a.sessions.idle {
		if acct := a.data.account(idle.owner); acct == nil || !acct.can("workspace.write") {
			a.releaseIdle(id)
		}
	}
	a.revokeSchedules()
	for p := range a.peers {
		ok := p.private || p.credential == "" && a.password != ""
		for _, c := range a.data.Credentials {
			if c.ID == p.credential && c.AccountID == p.account {
				ok = true
				break
			}
		}
		if !ok {
			p.stopSpeech()
			p.releaseTerminal("")
			a.releaseServices(p)
			delete(a.peers, p)
			p.offer(outbound{closeCode: 4401})
			continue
		}
		caller := a.caller(p)
		if !caller.can("workspace.write") {
			p.stopSpeech()
		}
		if !a.canExpose(p) {
			a.releaseServices(p)
		}
		if !caller.can("workspace.read") {
			p.releaseTerminal("")
		}
		if !caller.active() {
			continue
		}
		a.notifyInfo(p)
		for id, topic := range p.subscriptions {
			if topic == "access.accounts" {
				list := a.data.list(caller)
				list["subscriptionId"] = id
				p.emit("access.accounts.changed", list)
			}
		}
	}
	a.narrowAgentTools()
	a.clientsChanged()
}

func (p *peer) write(done <-chan struct{}) {
	defer p.ws.Close()
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			if p.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(3*time.Second)) != nil {
				return
			}
		case msg := <-p.queue:
			p.ws.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if msg.closeCode != 0 {
				p.ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(msg.closeCode, "Device access revoked"))
				return
			}
			var err error
			if msg.transfer != nil {
				err = msg.transfer()
			} else if msg.binary != nil {
				if msg.stream != nil && msg.stream.closed.Load() {
					continue
				}
				err = p.ws.writeFrame(1, msg.binary)
			} else {
				err = p.ws.writeSession(msg.frame)
			}
			if msg.flushed != nil {
				close(msg.flushed)
			}
			if err != nil {
				return
			}
			if msg.afterWrite != nil {
				msg.afterWrite()
			}
		}
	}
}

func (a *access) serve(p *peer) {
	done := make(chan struct{})
	defer func() {
		close(done)
		a.mu.Lock()
		p.stopSpeech()
		p.finishBrowser("", "Workspace desktop disconnected")
		for _, w := range p.files {
			w.timer.Stop()
		}
		p.files = nil
		p.reviews = nil
		for id := range p.uploads {
			p.discardUpload(id)
		}
		p.releaseTerminal("")
		if a.peers[p] {
			a.releaseServices(p)
			delete(a.peers, p)
			a.clientsChanged()
		}
		a.mu.Unlock()
	}()
	go p.write(done)
	ws := p.ws
	ws.SetReadLimit(editFrameLimit * 3 / 2)
	renew := func(string) error { return ws.SetReadDeadline(time.Now().Add(65 * time.Second)) }
	ws.SetPongHandler(renew)
	for {
		renew("")
		var in struct {
			Type    string
			Message json.RawMessage
		}
		var upload []byte
		if err := ws.readSession(&in, &upload); err != nil {
			if errors.Is(err, badRecord) {
				ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1002, "Invalid session frame"), time.Now().Add(time.Second))
			}
			return
		}
		a.mu.Lock()
		if a.peers[p] {
			if upload != nil {
				a.uploadFrame(p, upload)
				a.mu.Unlock()
				continue
			} else if b := ws.terminalFrame; b != nil {
				ws.terminalFrame = nil
				a.terminalBinary(p, b)
			}
			switch in.Type {
			case "desktop.browser.result":
				p.browserResult(in.Message)
			case "ping":
				p.offer(outbound{frame: result{"type": "pong"}})
			case "session":
				if !a.speechFrame(p, in.Message) && !a.mcpFrame(p, in.Message) && !a.checkoutFrame(p, in.Message) && !a.fileFrame(p, in.Message) && !a.scriptFrame(p, in.Message) && !a.terminalFrame(p, in.Message) && !a.scheduleFrame(p, in.Message) && !a.agentFrame(p, in.Message) && !a.skillFrame(p, in.Message) && !a.childFrame(p, in.Message) && !a.createFrame(p, in.Message) && !a.providerFrame(p, in.Message) && !a.directoryFrame(p, in.Message) {
					var r AccessRequest
					if json.Unmarshal(in.Message, &r) == nil {
						a.dispatch(p, r)
					}
				}
			}
		}
		a.mu.Unlock()
	}
}

func (a *access) dispatch(p *peer, r AccessRequest) {
	if r.Type == "register_push_token" {
		a.registerPhone(p, r)
		return
	}
	if r.Type == "client_heartbeat" {
		a.renewPhone(p)
		at, err := time.Parse(time.RFC3339Nano, r.LastActivityAt)
		if err == nil {
			if now := time.Now(); at.After(now) {
				at = now
			}
			p.presence = presence{at, r.AppVisible, r.FocusedAgentID, r.FocusedTerminalID}
			if r.AppVisible && r.FocusedTerminalID != "" && a.caller(p).can("workspace.read") {
				if h := a.terminals[r.FocusedTerminalID]; h != nil && h.Acknowledge() {
					a.terminalsChanged()
				}
			}
		}
		return
	}
	if r.RequestID == "" {
		return
	}
	caller := a.caller(p)
	before := a.revision
	var data result
	var err error
	response := strings.TrimSuffix(r.Type, ".request") + ".response"
	switch r.Type {
	case "push.unregister.request":
		data = result{}
		err = a.unregisterPhone(p, strings.TrimSpace(r.Token))
	case "hosts.list.request":
		if !caller.can("daemon.read") {
			err = denied
			break
		}
		var dir result
		dir, err = a.hostDirectory()
		data = result{"directory": dir}
		if r.Observe {
			p.subscribe(data, "hosts")
		}
	case "hosts.local.request":
		if !p.private || !caller.can("access.manage") || !caller.can("tunnel.manage") {
			err = denied
			break
		}
		data, err = a.hostCommand(r.HostArgs)
	case "provider.usage.list.request":
		a.providerUsageList(p, r.RequestID)
		return
	case "usage.list_reports.request":
		a.usageFrame(p, r)
		return
	case "ping":
		if !caller.can("daemon.read") {
			err = denied
			break
		}
		response = "pong"
		now := time.Now().UnixMilli()
		data = result{"serverReceivedAt": now, "serverSentAt": now}
		if r.ClientSentAt != nil {
			data["clientSentAt"] = *r.ClientSentAt
		}
	case "access.session.evict.request":
		if !caller.can("access.manage") {
			err = denied
			break
		}
		if (r.AccountID == "") == (r.SessionID == "") {
			err = invalid
			break
		}
		targets := []*peer{}
		for other := range a.peers {
			if other.id != r.SessionID && other.account != r.AccountID {
				continue
			}
			if other.account == "owner" && caller.ID != "owner" {
				err = denied
				break
			}
			targets = append(targets, other)
		}
		if err != nil {
			break
		}
		if err = a.evictPhones(caller, r); err != nil {
			break
		}
		p.emit(response, result{"requestId": r.RequestID, "evicted": len(targets)})
		for _, other := range targets {
			other.stopSpeech()
			other.releaseTerminal("")
			a.releaseServices(other)
			delete(a.peers, other)
			other.offer(outbound{closeCode: 4401})
		}
		a.clientsChanged()
		return
	case "daemon.config.reload.request":
		if !caller.can("daemon.manage") {
			err = denied
			break
		}
		if a.reloadConfig == nil {
			err = invalid
			break
		}
		data, err = a.reloadConfig()
		if err != nil {
			err = errors.New("handler_error: Cannot reload daemon configuration. Check the configuration on the host.")
			break
		}
		// The CLI restart command includes the owner's private data path.
		delete(data, "restartCommand")
	case "daemon.auth.password.set.request":
		data, err = a.changePassword(p, r)
		before = a.revision
		if err == nil && data["enrolledCredentialId"] != nil {
			before--
		}
	case "restart_server_request":
		if !caller.can("daemon.manage") {
			err = denied
			break
		}
		if a.workerInstance == "" {
			err = errors.New("unsupported: Restart requires a managed daemon")
			break
		}
		payload := result{"status": "restart_requested", "clientId": p.clientID, "requestId": r.RequestID}
		if strings.TrimSpace(r.Reason) != "" {
			payload["reason"] = r.Reason
		}
		// Only a successful write of the correlated acknowledgement may trigger restart.
		p.offer(outbound{frame: result{"type": "session", "message": result{"type": "status", "payload": payload}}, afterWrite: func() { go a.restartLocalWorker(r.KillTerminals) }})
		return
	case "daemon.get_status.request":
		if !caller.can("daemon.read") {
			err = denied
			break
		}
		exe, _ := os.Executable()
		data = result{"serverId": a.serverID, "pid": os.Getpid(), "nodePath": exe, "listen": a.relay.listen, "relay": a.relayStatus(p), "providers": []result{}, "passwordConfigured": a.password != "", "passwordManagedByEnv": a.envPassword}
		if len(a.terminalCleanupUnconfirmed) > 0 {
			data["terminalCleanupUnconfirmed"] = a.terminalCleanupUnconfirmed
		}
	case "daemon.get_pairing_offer.request":
		if !caller.can("access.manage") {
			err = denied
			break
		}
		data, err = a.pairingOffer("")
	case "daemon.relay.set.request", "set_daemon_config_request":
		if !caller.can("daemon.manage") {
			err = denied
			break
		}
		patch := r.Type == "set_daemon_config_request"
		if patch {
			response = "set_daemon_config_response"
			// Profiles persist executable commands. Only accept edits from the
			// local owner over private IPC, never based on a loopback address.
			if _, changesProfiles := r.Config["terminalProfiles"]; changesProfiles && (!p.private || p.account != "owner") {
				err = errors.New("LOCAL_CONFIGURATION_REQUIRED: Edit terminal profiles in the desktop app on the host or set daemon.terminalProfiles locally.")
				break
			}
			if _, changesUsage := r.Config["usage"]; changesUsage && (!p.localConnection() || p.account != "owner" || !caller.can("daemon.read")) {
				err = denied
				break
			}
			if r.Config["features"] != nil && p.account != "owner" {
				err = denied
				break
			}
			if _, changesArchive := r.Config["autoArchiveAfterMerge"]; changesArchive && p.account != "owner" {
				err = denied
				break
			}
			if _, relay := r.Config["relay"]; !relay && r.Config["providers"] == nil && r.Config["removeProviders"] == nil {
				data, err = a.agentPreferences(r.Config)
				break
			}
		}
		data, err = a.changeRelay(p, r.relayChange, patch)
	case "get_daemon_config_request":
		if !caller.can("daemon.read") {
			err = denied
			break
		}
		response = "get_daemon_config_response"
		data = result{"config": a.clientSettings}
	case "daemon.clients.list.request":
		if !caller.can("access.manage") {
			err = denied
			break
		}
		data = result{"sessions": a.clients(p, r.IncludeInternal)}
		if r.Observe {
			topic := "clients"
			if r.IncludeInternal {
				topic = "clients.all"
			}
			p.subscribe(data, topic)
		}
	case "subscription.release.request":
		if r.SubscriptionID != "" {
			p.releaseTerminal(r.SubscriptionID)
		}
		delete(p.subscriptions, r.SubscriptionID)
		delete(p.reviews, r.SubscriptionID)
		delete(p.events, r.SubscriptionID)
		delete(p.notices, r.SubscriptionID)
		delete(p.workspaceViews, r.SubscriptionID)
		data = result{"subscriptionId": r.SubscriptionID}
	case "session.events.set_subscription.request":
		if !caller.can("workspace.read") && !caller.can("daemon.read") {
			err = denied
			break
		}
		data = result{}
		p.subscribe(data, "events")
		id := data["subscriptionId"].(string)
		p.events[id] = r.Events
		if r.Notifications {
			if p.notices == nil {
				p.notices = make(map[string]bool)
			}
			p.notices[id] = true
		}
	default:
		data, err = a.command(caller, r)
		if err == nil && r.Type == "access.accounts.list.request" && r.Observe {
			p.subscribe(data, "access.accounts")
		}
	}
	if err != nil {
		code, msg, ok := strings.Cut(err.Error(), ": ")
		if !ok || strings.ContainsAny(code, " /\\") {
			code, msg = "access_error", "Access request failed"
		}
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": strings.ToLower(code), "error": msg})
		return
	}
	if response == "get_daemon_config_response" || response == "set_daemon_config_response" {
		data["config"] = a.profileSettingsFor(p)
	}
	data["requestId"] = r.RequestID
	p.emit(response, data)
	// A device signing itself out must receive its acknowledgement before close.
	if before != a.revision {
		a.changed()
	}
}

func (p *peer) subscribe(data result, kind string) {
	id := "sub_" + rand.Text()
	p.subscriptions[id] = kind
	data["subscriptionId"] = id
}
