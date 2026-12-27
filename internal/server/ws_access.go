package server

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/pathutil"
	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

func (a *accessService) currentAccount(accountID string) map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	account := a.accountLocked(accountID)
	if account == nil || account.RevokedAt != nil {
		return nil
	}
	summary := accessAccountSummary(account)
	return map[string]any{
		"id": summary["id"], "label": summary["label"], "avatarRevision": summary["avatarRevision"],
	}
}

func (s *Server) callerForSink(sink frameSink) accessCaller {
	return s.callerForSessionContext(sink, s.sessionContextForSink(sink))
}

func (s *Server) callerForRequest(ctx context.Context, sink frameSink) accessCaller {
	return s.callerForSessionContext(sink, s.requestSessionContext(ctx, sink))
}

func (s *Server) callerForSessionContext(sink frameSink, snapshot SessionContext) accessCaller {
	s.mu.Lock()
	accountID := s.sinkAccountIDs[sink]
	localIPC := s.sinkTransports[sink] == "local_ipc"
	transport := s.sinkTransports[sink]
	sessionID := ""
	if meta := s.sinkClients[sink]; meta != nil {
		sessionID = meta.SessionID
	}
	s.mu.Unlock()
	principal := snapshot.Principal()
	permissions := principal.Authorization().List()
	if principal.AccountID() != "" {
		accountID = principal.AccountID()
	}
	proven := principal.ProvenDevice()
	return accessCaller{
		AccountID:    accountID,
		Permissions:  permissions,
		LocalIPC:     localIPC,
		Transport:    transport,
		SessionID:    sessionID,
		ProvenDevice: proven,
	}
}

func (s *Server) clientSessionID(sink frameSink) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if meta := s.sinkClients[sink]; meta != nil {
		return meta.SessionID
	}
	return ""
}

func (s *Server) sendAccessRPCError(ctx context.Context, sink frameSink, requestID, requestType string, err *accessError) {
	_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId": requestID, "requestType": requestType, "error": err.message, "code": err.code,
	})
}

func (s *Server) handleAccessStatusGet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.AccessStatusGetRequest
	_ = json.Unmarshal(raw, &req)
	if !generatedRequestTypeMatches(req.Type, "access.status.get.request") {
		return
	}
	caller := s.callerForRequest(ctx, sink)
	if caller.AccountID == "" {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.status.get.request", newAccessError("permission_denied", "Authenticated daemon account is required"))
		return
	}
	status, err := s.access.getStatus(caller.AccountID)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.status.get.request", err)
		return
	}
	payload := map[string]any{
		"requestId": req.RequestId, "policy": status["policy"],
		"currentAccount": status["currentAccount"],
	}
	_ = s.sendSessionMsg(ctx, sink, "access.status.get.response", payload)
}

func (s *Server) handleAccessPolicySet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.AccessPolicySetRequest
	_ = json.Unmarshal(raw, &req)
	if !generatedRequestTypeMatches(req.Type, "access.policy.set.request") {
		return
	}
	caller := s.callerForRequest(ctx, sink)
	if caller.AccountID == "" {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.policy.set.request", newAccessError("permission_denied", "Authenticated daemon account is required"))
		return
	}
	_, after, enrolledCredentialID, change, err := s.access.setPolicyChange(
		caller, req.Mode, req.RelayRequiresAuth, sink, caller.SessionID,
	)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.policy.set.request", err)
		return
	}
	s.accessControl.apply(change)
	if enrolledCredentialID != "" {
		s.adoptSinkCredential(sink, enrolledCredentialID)
	}
	evicted := change.evicted
	var enrolledCredentialValue any
	if enrolledCredentialID != "" {
		enrolledCredentialValue = enrolledCredentialID
	}
	_ = s.sendSessionMsg(ctx, sink, "access.policy.set.response", map[string]any{
		"requestId": req.RequestId, "policy": after,
		"enrolledCredentialId":     enrolledCredentialValue,
		"disconnectedSessionCount": evicted,
	})
}

func (s *Server) notifyAccessAccountsChanged() {
	if s.accessControl != nil {
		s.accessControl.notifyAccountsChanged()
	}
}

func (s *Server) handleAccessAccountsList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.AccessAccountsListRequest
	_ = json.Unmarshal(raw, &req)
	if !generatedRequestTypeMatches(req.Type, "access.accounts.list.request") {
		return
	}
	caller := s.callerForRequest(ctx, sink)
	snapshot, err := s.access.listAccounts(caller)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.accounts.list.request", err)
		return
	}
	payload := map[string]any{"requestId": req.RequestId, "accounts": snapshot["accounts"]}
	if invitations, ok := snapshot["invitations"]; ok {
		payload["invitations"] = invitations
	}
	if derefBool(req.Observe) {
		subID := newClientSubscriptionID()
		s.mu.Lock()
		if s.connections[sink] {
			if s.accessSubscriptions == nil {
				s.accessSubscriptions = make(map[frameSink]string)
			}
			s.accessSubscriptions[sink] = subID
		} else {
			subID = ""
		}
		s.mu.Unlock()
		if subID != "" {
			payload["subscriptionId"] = subID
		}
	} else {
		s.mu.Lock()
		delete(s.accessSubscriptions, sink)
		s.mu.Unlock()
	}
	_ = s.sendSessionMsg(ctx, sink, "access.accounts.list.response", payload)
}

func (s *Server) handleAccessAccountUpdate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID   string          `json:"requestId"`
		AccountID   string          `json:"accountId"`
		Label       *string         `json:"label"`
		Permissions *[]string       `json:"permissions"`
		Metadata    json.RawMessage `json:"metadata"`
	}
	_ = json.Unmarshal(raw, &req)
	input := accountUpdateInput{AccountID: req.AccountID, Label: req.Label}
	if req.Permissions != nil {
		input.HasPerms = true
		input.Permissions = *req.Permissions
	}
	if len(req.Metadata) > 0 && string(req.Metadata) != "null" {
		input.HasMetadata = true
		_ = json.Unmarshal(req.Metadata, &input.Metadata)
	}
	caller := s.callerForRequest(ctx, sink)
	result, change, err := s.access.updateAccountChange(caller, input)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.update.request", err)
		return
	}
	s.accessControl.apply(change)
	_ = s.sendSessionMsg(ctx, sink, "access.account.update.response", map[string]any{
		"requestId": req.RequestID, "account": result["account"],
	})
}

func samePermissionSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, value := range a {
		set[value] = true
	}
	for _, value := range b {
		if !set[value] {
			return false
		}
	}
	return true
}

type accountSinkUpdate struct {
	sink        frameSink
	permissions []string
	label       string
}

func (s *Server) applyAccountDirectoryUpdate(accountID, label string, permissions []string) {
	var permsCopy []string
	if permissions != nil {
		permsCopy = append([]string(nil), permissions...)
	}
	updates := make([]accountSinkUpdate, 0)
	s.mu.Lock()
	seen := make(map[frameSink]bool)
	addTarget := func(target frameSink, labelChanged bool) {
		if !s.connections[target] || seen[target] {
			return
		}
		seen[target] = true
		update := accountSinkUpdate{sink: target}
		if labelChanged && label != "" {
			update.label = label
			if meta := s.sinkClients[target]; meta != nil {
				meta.AccountLabel = label
			}
		}
		if permissions != nil {
			next := append([]string(nil), permsCopy...)
			if ceiling, ok := s.sinkPermissionCeilings[target]; ok && ceiling != nil {
				next = intersectHostPermissions(next, ceiling)
			}
			if s.sinkPermissions == nil {
				s.sinkPermissions = make(map[frameSink][]string)
			}
			s.sinkPermissions[target] = next
			update.permissions = next
		}
		if update.permissions != nil || update.label != "" {
			updates = append(updates, update)
		}
	}
	for target, meta := range s.sinkClients {
		if meta != nil && s.sinkAccountIDs[target] == accountID {
			addTarget(target, true)
		}
	}
	for target, targetAccount := range s.sinkAccountIDs {
		if targetAccount == accountID {
			addTarget(target, true)
		}
	}
	for _, session := range s.clientSessions {
		if session.AccountID != accountID {
			continue
		}
		if label != "" {
			session.AccountLabel = label
		}
		if permissions != nil {
			if len(session.Sinks) == 0 {
				session.Permissions = clonePermissionList(permsCopy)
				continue
			}
			next := append([]string(nil), permsCopy...)
			for target := range session.Sinks {
				if ceiling, ok := s.sinkPermissionCeilings[target]; ok && ceiling != nil {
					next = intersectHostPermissions(next, ceiling)
				}
			}
			session.Permissions = clonePermissionList(next)
			s.syncClientSessionPermissionsLocked(session)
		}
	}
	s.mu.Unlock()
	if s.connectionRegistry == nil {
		return
	}
	for _, update := range updates {
		update := update
		s.connectionRegistry.updatePrincipal(update.sink, func(principal Principal) Principal {
			if update.permissions != nil {
				principal = principal.withPermissions(update.permissions)
			}
			if update.label != "" {
				principal = principal.withAccountLabel(update.label)
			}
			return principal
		})
	}
}

func (s *Server) revokeHostAuthorityForAccount(accountID string) {
	s.mu.Lock()
	seen := make(map[frameSink]bool)
	var sinks []frameSink
	for sink, targetAccount := range s.sinkAccountIDs {
		if targetAccount == accountID && !seen[sink] {
			seen[sink] = true
			sinks = append(sinks, sink)
		}
	}
	for sink, meta := range s.sinkClients {
		if meta != nil && meta.AccountID == accountID && !seen[sink] {
			seen[sink] = true
			sinks = append(sinks, sink)
		}
	}
	s.mu.Unlock()
	for _, sink := range sinks {
		s.revokeHostRoutesForSink(sink, "permission_denied", callerAuthorityChangedMessage)
		s.revokeHostLinkChannelsForSink(sink, "Physical link authority or connection changed")
	}
}

func (s *Server) handleAccessAccountAvatarSet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AccountID string `json:"accountId"`
		Source    struct {
			Type string `json:"type"`
			Data string `json:"data"`
		} `json:"source"`
	}
	_ = json.Unmarshal(raw, &req)
	result, err := s.access.setAccountAvatar(s.callerForRequest(ctx, sink), req.AccountID, req.Source.Type, req.Source.Data)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.avatar.set.request", err)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "access.account.avatar.set.response", map[string]any{
		"requestId": req.RequestID, "accountId": result["accountId"], "avatarRevision": result["avatarRevision"],
	})
	s.notifyAccessAccountsChanged()
}

func (s *Server) handleAccessAccountAvatarGet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.AccessAccountAvatarGetRequest
	_ = json.Unmarshal(raw, &req)
	if !generatedRequestTypeMatches(req.Type, "access.account.avatar.get.request") {
		return
	}
	result, err := s.access.getAccountAvatar(req.AccountId)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.account.avatar.get.request", err)
		return
	}
	payload := map[string]any{
		"requestId": req.RequestId, "accountId": result["accountId"],
		"avatarRevision": result["avatarRevision"], "avatar": result["avatar"],
	}
	_ = s.sendSessionMsg(ctx, sink, "access.account.avatar.get.response", payload)
}

func (s *Server) handleAccessAccountRevoke(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AccountID string `json:"accountId"`
	}
	_ = json.Unmarshal(raw, &req)
	revoked, change, err := s.access.revokeAccountChange(s.callerForRequest(ctx, sink), req.AccountID)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.revoke.request", err)
		return
	}
	if revoked && change != nil {
		s.accessControl.apply(change)
	}
	_ = s.sendSessionMsg(ctx, sink, "access.account.revoke.response", map[string]any{
		"requestId": req.RequestID, "accountId": req.AccountID, "revoked": revoked,
	})
}

func (s *Server) handleAccessUpsertExternal(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID       string          `json:"requestId"`
		Provider        string          `json:"provider"`
		Subject         string          `json:"subject"`
		Label           string          `json:"label"`
		Service         bool            `json:"service"`
		Permissions     []string        `json:"permissions"`
		Metadata        json.RawMessage `json:"metadata"`
		AllowReactivate bool            `json:"allowReactivate"`
	}
	_ = json.Unmarshal(raw, &req)
	input := externalAccountInput{
		Provider: req.Provider, Subject: req.Subject, Label: req.Label, Service: req.Service,
		Permissions: req.Permissions, AllowReactivate: req.AllowReactivate,
	}
	if len(req.Metadata) > 0 && string(req.Metadata) != "null" {
		input.HasMetadata = true
		_ = json.Unmarshal(req.Metadata, &input.Metadata)
	}
	result, _, change, err := s.access.upsertExternalAccountChange(s.callerForRequest(ctx, sink), input)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.upsert_external.request", err)
		return
	}
	if change != nil {
		s.accessControl.apply(change)
	}
	_ = s.sendSessionMsg(ctx, sink, "access.account.upsert_external.response", map[string]any{
		"requestId": req.RequestID, "account": result["account"],
	})
}

func (s *Server) handleAccessCredentialRevoke(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID    string `json:"requestId"`
		CredentialID string `json:"credentialId"`
	}
	_ = json.Unmarshal(raw, &req)
	revoked, change, err := s.access.revokeCredentialChange(s.callerForRequest(ctx, sink), req.CredentialID)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.credential.revoke.request", err)
		return
	}
	if revoked && change != nil {
		s.accessControl.apply(change)
	}
	_ = s.sendSessionMsg(ctx, sink, "access.credential.revoke.response", map[string]any{
		"requestId": req.RequestID, "credentialId": req.CredentialID, "revoked": revoked,
	})
}

func (s *Server) handleAccessSessionEvict(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		SessionID string `json:"sessionId"`
		AccountID string `json:"accountId"`
	}
	_ = json.Unmarshal(raw, &req)
	caller := s.callerForRequest(ctx, sink)
	if err := s.access.requireManage(caller); err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.evict.request", err)
		return
	}
	sessionID := strings.TrimSpace(req.SessionID)
	accountID := strings.TrimSpace(req.AccountID)
	if (sessionID == "") == (accountID == "") {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.evict.request", newAccessError("invalid_input", "Specify exactly one of sessionId or accountId"))
		return
	}
	if accountID != "" {
		if accountID == "owner" && caller.AccountID != "owner" {
			s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.evict.request", newAccessError("permission_denied", "Only the owner can modify the owner account"))
			return
		}
	}
	evicted := 0
	s.accessControl.withApplyLock(func() {
		evicted = s.evictAccessSessions(nil, "Session evicted", func(_, _, targetAccount, _, targetSession string) bool {
			if accountID != "" {
				return targetAccount == accountID
			}
			return targetSession == sessionID
		})
	})
	if evicted > 0 {
		s.broadcastServerInfoToAdmitted()
		s.notifyConnectedClientsChanged()
	}
	_ = s.sendSessionMsg(ctx, sink, "access.session.evict.response", map[string]any{
		"requestId": req.RequestID, "evicted": evicted,
	})
}

func (s *Server) handleAccessSessionSetScope(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.session.set_scope.request", newAccessError("invalid_input", "Invalid session scope request"))
		return
	}
	var req struct {
		RequestID string          `json:"requestId"`
		SessionID string          `json:"sessionId"`
		Scope     json.RawMessage `json:"scope"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("invalid_input", "Invalid session scope request"))
		return
	}
	caller := s.callerForRequest(ctx, sink)
	if err := s.access.requireManage(caller); err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", err)
		return
	}
	if strings.TrimSpace(req.SessionID) == "" {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("invalid_input", "sessionId is required"))
		return
	}
	if _, present := fields["scope"]; !present {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("invalid_input", "scope is required"))
		return
	}
	var scope *sessionAccessScope
	if len(req.Scope) > 0 && string(req.Scope) != "null" {
		var rawScope map[string]json.RawMessage
		if err := json.Unmarshal(req.Scope, &rawScope); err != nil {
			s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("invalid_input", "Invalid session scope"))
			return
		}
		parsed := sessionAccessScope{}
		if value, ok := rawScope["projectIds"]; ok {
			ids, err := decodeScopeIDList(value)
			if err != nil {
				s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("invalid_input", "Invalid projectIds in session scope"))
				return
			}
			parsed.ProjectIDs = ids
		}
		if value, ok := rawScope["workspaceIds"]; ok {
			ids, err := decodeScopeIDList(value)
			if err != nil {
				s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("invalid_input", "Invalid workspaceIds in session scope"))
				return
			}
			parsed.WorkspaceIDs = ids
		}
		if value, ok := rawScope["pathPrefixes"]; ok {
			prefixes, err := decodeScopeIDList(value)
			if err != nil {
				s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("invalid_input", "Invalid pathPrefixes in session scope"))
				return
			}
			parsed.PathPrefixes = prefixes
		}
		scope = normalizeAccessSessionScope(&parsed)
	}
	s.mu.Lock()
	var targets []frameSink
	var matchedAccounts []string
	var matchedSession *connectedClientSession
	if session := s.clientSessions[req.SessionID]; session != nil {
		matchedSession = session
		matchedAccounts = append(matchedAccounts, session.AccountID)
		for target := range session.Sinks {
			targets = append(targets, target)
		}
	}
	if matchedSession == nil {
		for target, meta := range s.sinkClients {
			if meta != nil && s.connections[target] && meta.SessionID == req.SessionID {
				targets = append(targets, target)
				matchedAccounts = append(matchedAccounts, s.sinkAccountIDs[target])
			}
		}
	}
	s.mu.Unlock()
	for _, accountID := range matchedAccounts {
		if accountID == "owner" && caller.AccountID != "owner" {
			s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("permission_denied", "Only the owner can modify the owner account"))
			return
		}
	}
	updated := matchedSession != nil || len(targets) > 0
	if updated {
		s.mu.Lock()
		if matchedSession != nil && s.clientSessions[req.SessionID] == matchedSession {
			matchedSession.Scope = cloneSessionAccessScope(scope)
		}
		if s.sinkScopes == nil {
			s.sinkScopes = make(map[frameSink]*sessionAccessScope)
		}
		targetSet := make(map[frameSink]bool, len(targets))
		for _, target := range targets {
			targetSet[target] = true
			if scope != nil {
				s.sinkScopes[target] = cloneSessionAccessScope(scope)
			} else {
				delete(s.sinkScopes, target)
			}
		}
		affectedSessions := map[string]bool{}
		if matchedSession != nil && matchedSession.SessionID != "" {
			affectedSessions[matchedSession.SessionID] = true
		}
		for _, target := range targets {
			if meta := s.sinkClients[target]; meta != nil {
				meta.Scope = cloneSessionAccessScope(scope)
				if meta.SessionID != "" {
					affectedSessions[meta.SessionID] = true
				}
			}
		}
		var childSinks []frameSink
		for _, channel := range s.hostLinkChannels {
			if !targetSet[channel.parentSink] {
				continue
			}
			channel.mu.Lock()
			channel.parentScope = cloneSessionAccessScope(scope)
			virtualSink := channel.virtualSink
			channel.mu.Unlock()
			if virtualSink == nil {
				continue
			}
			childSinks = append(childSinks, virtualSink)
			if scope != nil {
				s.sinkScopes[virtualSink] = cloneSessionAccessScope(scope)
			} else {
				delete(s.sinkScopes, virtualSink)
			}
			if meta := s.sinkClients[virtualSink]; meta != nil {
				meta.Scope = cloneSessionAccessScope(scope)
				if meta.SessionID != "" {
					affectedSessions[meta.SessionID] = true
				}
			}
		}
		sessionIDs := make([]string, 0, len(affectedSessions))
		for sessionID := range affectedSessions {
			sessionIDs = append(sessionIDs, sessionID)
		}
		s.mu.Unlock()
		if s.connectionRegistry != nil {
			for _, target := range targets {
				target := target
				s.connectionRegistry.updatePrincipal(target, func(principal Principal) Principal {
					return principal.withScope(scope)
				})
			}
			for _, child := range childSinks {
				child := child
				s.connectionRegistry.updatePrincipal(child, func(principal Principal) Principal {
					return principal.withScope(scope)
				})
			}
		}
		if scope != nil {
			affectedSinks := make([]frameSink, 0, len(targets)+len(childSinks))
			affectedSinks = append(affectedSinks, targets...)
			affectedSinks = append(affectedSinks, childSinks...)
			for _, target := range affectedSinks {
				s.revokeHostRoutesForSink(target, "permission_denied", "Session scope changed")
			}
			s.closeTunnelSessionsOnSinks(affectedSinks, 4401, "Session scope changed")
			if s.networkTunnel != nil {
				for _, sessionID := range sessionIDs {
					s.networkTunnel.revokeSession(sessionID)
				}
			}
		}
	}
	var wireScope any
	if scope != nil {
		wireScope = scope
	}
	_ = s.sendSessionMsg(ctx, sink, "access.session.set_scope.response", map[string]any{
		"requestId": req.RequestID, "sessionId": req.SessionID, "updated": updated, "scope": wireScope,
	})
}

func decodeScopeIDList(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("expected array")
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	for _, value := range values {
		if len(value) == 0 {
			return nil, fmt.Errorf("empty string")
		}
	}
	return values, nil
}

func normalizeAccessScopePath(raw string) string {
	expanded := pathutil.ExpandTilde(raw)
	abs := expanded
	if !filepath.IsAbs(abs) {
		if resolved, err := filepath.Abs(abs); err == nil {
			abs = resolved
		}
	}
	abs = filepath.Clean(abs)
	// Resolve symlinks through the deepest existing ancestor, matching pathutil identity rules.
	probe := abs
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(probe); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return abs
		}
		tail = append(tail, filepath.Base(probe))
		probe = parent
	}
}

func normalizeAccessSessionScope(scope *sessionAccessScope) *sessionAccessScope {
	if scope == nil {
		return nil
	}
	dedupe := func(values []string) []string {
		if values == nil {
			return nil
		}
		seen := map[string]bool{}
		out := make([]string, 0, len(values))
		for _, value := range values {
			if seen[value] {
				continue
			}
			seen[value] = true
			out = append(out, value)
		}
		return out
	}
	normalizePrefixes := func(values []string) []string {
		if values == nil {
			return nil
		}
		seen := map[string]bool{}
		normalized := make([]string, 0, len(values))
		for _, value := range values {
			path := normalizeAccessScopePath(value)
			if seen[path] {
				continue
			}
			seen[path] = true
			normalized = append(normalized, path)
		}
		sort.Strings(normalized)
		kept := make([]string, 0, len(normalized))
		for _, candidate := range normalized {
			nested := false
			for _, existing := range kept {
				if pathutil.IsWithin(existing, candidate) {
					nested = true
					break
				}
			}
			if !nested {
				kept = append(kept, candidate)
			}
		}
		return kept
	}
	next := &sessionAccessScope{
		ProjectIDs:   dedupe(scope.ProjectIDs),
		WorkspaceIDs: dedupe(scope.WorkspaceIDs),
		PathPrefixes: normalizePrefixes(scope.PathPrefixes),
	}
	if next.ProjectIDs == nil && next.WorkspaceIDs == nil && next.PathPrefixes == nil {
		return nil
	}
	return next
}

func (s *Server) handleAccessInvitationCreate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID         string   `json:"requestId"`
		TargetKind        string   `json:"targetKind"`
		TargetAccountID   string   `json:"targetAccountId"`
		TargetLabel       string   `json:"targetLabel"`
		TargetPermissions []string `json:"targetPermissions"`
		ExpiresInMs       *int64   `json:"expiresInMs"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.invitation.create.request", newAccessError("invalid_input", "Invalid invitation request"))
		return
	}
	result, accessErr := s.access.createInvitation(s.callerForRequest(ctx, sink), invitationCreateInput{
		TargetKind: req.TargetKind, TargetAccountID: req.TargetAccountID,
		TargetLabel: req.TargetLabel, TargetPermissions: req.TargetPermissions,
		ExpiresInMs: req.ExpiresInMs,
	})
	if accessErr != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.invitation.create.request", accessErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "access.invitation.create.response", map[string]any{
		"requestId":  req.RequestID,
		"invitation": result["invitation"],
		"token":      result["token"],
	})
	s.notifyAccessAccountsChanged()
}

func (s *Server) handleAccessInvitationList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.AccessInvitationListRequest
	_ = json.Unmarshal(raw, &req)
	if !generatedRequestTypeMatches(req.Type, "access.invitation.list.request") {
		return
	}
	invitations, accessErr := s.access.listInvitations(s.callerForRequest(ctx, sink))
	if accessErr != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.invitation.list.request", accessErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "access.invitation.list.response", map[string]any{
		"requestId": req.RequestId, "invitations": invitations,
	})
}

func (s *Server) handleAccessInvitationRevoke(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.AccessInvitationRevokeRequest
	_ = json.Unmarshal(raw, &req)
	if !generatedRequestTypeMatches(req.Type, "access.invitation.revoke.request") {
		return
	}
	if strings.TrimSpace(req.InvitationId) == "" {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.invitation.revoke.request", newAccessError("invalid_input", "invitationId is required"))
		return
	}
	revoked, accessErr := s.access.revokeInvitation(s.callerForRequest(ctx, sink), req.InvitationId)
	if accessErr != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.invitation.revoke.request", accessErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "access.invitation.revoke.response", map[string]any{
		"requestId": req.RequestId, "invitationId": req.InvitationId, "revoked": revoked,
	})
	s.notifyAccessAccountsChanged()
}

func (s *Server) sinkProvenDeviceOf(sink frameSink) (provenDeviceIdentity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	device, ok := s.sinkProvenDevices[sink]
	return device, ok
}

type sinkCredentialUpdate struct {
	sink       frameSink
	credential string
	authMethod string
}

// adoptSinkCredential records that a live session now authenticates on an enrolled device key.
func (s *Server) adoptSinkCredential(sink frameSink, credentialID string) {
	if credentialID == "" {
		return
	}
	s.mu.Lock()
	if s.sinkCredentialIDs == nil {
		s.sinkCredentialIDs = make(map[frameSink]string)
	}
	if s.sinkAuthMethods == nil {
		s.sinkAuthMethods = make(map[frameSink]string)
	}
	if s.connections[sink] {
		s.sinkCredentialIDs[sink] = credentialID
	}
	var sessionID string
	var targets []frameSink
	targetSeen := make(map[frameSink]bool)
	addTarget := func(target frameSink) {
		if targetSeen[target] {
			return
		}
		targetSeen[target] = true
		targets = append(targets, target)
	}
	if meta := s.sinkClients[sink]; meta != nil {
		meta.CredentialID = credentialID
		if meta.AuthMethod == "unprotected" {
			meta.AuthMethod = "device_key"
		}
		for target := range meta.Sinks {
			addTarget(target)
			if s.sinkCredentialIDs[target] != "" || target == sink {
				s.sinkCredentialIDs[target] = credentialID
			}
			if s.sinkAuthMethods[target] == "unprotected" {
				s.sinkAuthMethods[target] = "device_key"
			}
		}
		s.rekeyClientSessionLocked(meta)
		sessionID = meta.SessionID
	}
	if s.sinkAuthMethods[sink] == "unprotected" {
		s.sinkAuthMethods[sink] = "device_key"
	}
	addTarget(sink)
	childSessionIDs := make([]string, 0)
	for _, channel := range s.hostLinkChannels {
		if !targetSeen[channel.parentSink] {
			continue
		}
		channel.mu.Lock()
		channel.parentCredentialID = credentialID
		if channel.parentAuthMethod == "unprotected" {
			channel.parentAuthMethod = "device_key"
		}
		virtualSink := channel.virtualSink
		channel.mu.Unlock()
		if virtualSink == nil {
			continue
		}
		addTarget(virtualSink)
		s.sinkCredentialIDs[virtualSink] = credentialID
		if s.sinkAuthMethods[virtualSink] == "unprotected" || s.sinkAuthMethods[virtualSink] == "" {
			s.sinkAuthMethods[virtualSink] = "device_key"
		}
		if meta := s.sinkClients[virtualSink]; meta != nil {
			meta.CredentialID = credentialID
			if meta.AuthMethod == "unprotected" {
				meta.AuthMethod = "device_key"
			}
			s.rekeyClientSessionLocked(meta)
			if meta.SessionID != "" {
				childSessionIDs = append(childSessionIDs, meta.SessionID)
			}
		}
	}
	updates := make([]sinkCredentialUpdate, 0, len(targets))
	for _, target := range targets {
		updates = append(updates, sinkCredentialUpdate{
			sink: target, credential: s.sinkCredentialIDs[target], authMethod: s.sinkAuthMethods[target],
		})
	}
	s.mu.Unlock()
	if s.connectionRegistry != nil {
		for _, update := range updates {
			s.connectionRegistry.updatePrincipal(update.sink, func(principal Principal) Principal {
				return principal.withCredential(update.credential, update.authMethod)
			})
		}
	}
	if sessionID != "" && s.networkTunnel != nil {
		s.networkTunnel.bindSessionToCredential(sessionID, credentialID)
	}
	if s.networkTunnel != nil {
		for _, childSessionID := range childSessionIDs {
			s.networkTunnel.bindSessionToCredential(childSessionID, credentialID)
		}
	}
	s.notifyConnectedClientsChanged()
}

func (s *Server) evictAccessSessions(exceptSink frameSink, closeReason string, filter func(authMethod, transport, accountID, credentialID, sessionID string) bool) int {
	return s.evictClientSessionsMatching(exceptSink, closeReason, func(session *connectedClientSession) bool {
		if session.AuthMethod == "owner_ipc" || session.AuthMethod == "agent_credential" {
			return false
		}
		return filter(
			session.AuthMethod,
			s.sessionCurrentTransportLocked(session),
			session.AccountID,
			session.CredentialID,
			session.SessionID,
		)
	})
}

func (s *Server) evictAccessSessionsByAccount(accountID string) int {
	return s.evictAccessSessions(nil, "Account revoked", func(_, _, targetAccount, _, _ string) bool {
		return targetAccount != "" && targetAccount == accountID
	})
}

func (s *Server) evictAccessSessionsByCredential(credentialID string) int {
	return s.evictAccessSessions(nil, "Credential revoked", func(_, _, _, targetCredential, _ string) bool {
		return targetCredential != "" && targetCredential == credentialID
	})
}

func accessContainsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func pathAllowedByPrefixes(prefixes []string, candidate string) bool {
	cleaned := normalizeAccessScopePath(candidate)
	for _, prefix := range prefixes {
		if pathutil.IsWithin(normalizeAccessScopePath(prefix), cleaned) {
			return true
		}
	}
	return false
}

func isPathInsideRoot(root, candidate string) bool {
	if root == "" || candidate == "" {
		return false
	}
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)))
}
