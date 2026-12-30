package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessStatusGetRequest]("access.status.get.request", raw)
	if decodeErr != nil {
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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessPolicySetRequest]("access.policy.set.request", raw)
	if decodeErr != nil {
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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessAccountsListRequest]("access.accounts.list.request", raw)
	if decodeErr != nil {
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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessAccountUpdateRequest]("access.account.update.request", raw)
	if decodeErr != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.account.update.request", newAccessError("invalid_input", "Invalid account update request"))
		return
	}
	input := accountUpdateInput{AccountID: derefString(req.AccountId), Label: req.Label}
	if req.Permissions != nil {
		input.HasPerms = true
		input.Permissions = daemonPermissionStrings(*req.Permissions)
	}
	if req.Metadata != nil {
		input.HasMetadata = true
		input.Metadata = *req.Metadata
	}
	caller := s.callerForRequest(ctx, sink)
	result, change, err := s.access.updateAccountChange(caller, input)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.account.update.request", err)
		return
	}
	s.accessControl.apply(change)
	_ = s.sendSessionMsg(ctx, sink, "access.account.update.response", map[string]any{
		"requestId": req.RequestId, "account": result["account"],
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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessAccountAvatarSetRequest]("access.account.avatar.set.request", raw)
	if decodeErr != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.account.avatar.set.request", newAccessError("invalid_input", "Invalid avatar request"))
		return
	}
	data := ""
	if req.Source.Data.Value != nil {
		data = *req.Source.Data.Value
	}
	result, err := s.access.setAccountAvatar(s.callerForRequest(ctx, sink), derefString(req.AccountId), req.Source.Type, data)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.account.avatar.set.request", err)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "access.account.avatar.set.response", map[string]any{
		"requestId": req.RequestId, "accountId": result["accountId"], "avatarRevision": result["avatarRevision"],
	})
	s.notifyAccessAccountsChanged()
}

func (s *Server) handleAccessAccountAvatarGet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessAccountAvatarGetRequest]("access.account.avatar.get.request", raw)
	if decodeErr != nil {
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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessAccountRevokeRequest]("access.account.revoke.request", raw)
	if decodeErr != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.account.revoke.request", newAccessError("invalid_input", "Invalid account revoke request"))
		return
	}
	revoked, change, err := s.access.revokeAccountChange(s.callerForRequest(ctx, sink), req.AccountId)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.account.revoke.request", err)
		return
	}
	if revoked && change != nil {
		s.accessControl.apply(change)
	}
	_ = s.sendSessionMsg(ctx, sink, "access.account.revoke.response", map[string]any{
		"requestId": req.RequestId, "accountId": req.AccountId, "revoked": revoked,
	})
}

func (s *Server) handleAccessUpsertExternal(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessAccountUpsertExternalRequest]("access.account.upsert_external.request", raw)
	if decodeErr != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.account.upsert_external.request", newAccessError("invalid_input", "Invalid external account request"))
		return
	}
	input := externalAccountInput{
		Provider: req.Provider, Subject: req.Subject, Label: req.Label, Service: derefBool(req.Service),
		Permissions: daemonPermissionStrings(req.Permissions), AllowReactivate: derefBool(req.AllowReactivate),
	}
	if req.Metadata != nil {
		input.HasMetadata = true
		input.Metadata = *req.Metadata
	}
	result, _, change, err := s.access.upsertExternalAccountChange(s.callerForRequest(ctx, sink), input)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.account.upsert_external.request", err)
		return
	}
	if change != nil {
		s.accessControl.apply(change)
	}
	_ = s.sendSessionMsg(ctx, sink, "access.account.upsert_external.response", map[string]any{
		"requestId": req.RequestId, "account": result["account"],
	})
}

func (s *Server) handleAccessCredentialRevoke(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessCredentialRevokeRequest]("access.credential.revoke.request", raw)
	if decodeErr != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.credential.revoke.request", newAccessError("invalid_input", "Invalid credential revoke request"))
		return
	}
	revoked, change, err := s.access.revokeCredentialChange(s.callerForRequest(ctx, sink), req.CredentialId)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.credential.revoke.request", err)
		return
	}
	if revoked && change != nil {
		s.accessControl.apply(change)
	}
	_ = s.sendSessionMsg(ctx, sink, "access.credential.revoke.response", map[string]any{
		"requestId": req.RequestId, "credentialId": req.CredentialId, "revoked": revoked,
	})
}

func (s *Server) handleAccessSessionEvict(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessSessionEvictRequest]("access.session.evict.request", raw)
	if decodeErr != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.session.evict.request", newAccessError("invalid_input", "Invalid session evict request"))
		return
	}
	caller := s.callerForRequest(ctx, sink)
	if err := s.access.requireManage(caller); err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.session.evict.request", err)
		return
	}
	sessionID := strings.TrimSpace(derefString(req.SessionId))
	accountID := strings.TrimSpace(derefString(req.AccountId))
	if (sessionID == "") == (accountID == "") {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.session.evict.request", newAccessError("invalid_input", "Specify exactly one of sessionId or accountId"))
		return
	}
	if accountID != "" {
		if accountID == "owner" && caller.AccountID != "owner" {
			s.sendAccessRPCError(ctx, sink, req.RequestId, "access.session.evict.request", newAccessError("permission_denied", "Only the owner can modify the owner account"))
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
		"requestId": req.RequestId, "evicted": evicted,
	})
}

func (s *Server) handleAccessSessionSetScope(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessSessionSetScopeRequest]("access.session.set_scope.request", raw)
	if decodeErr != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.session.set_scope.request", newAccessError("invalid_input", "Invalid session scope request"))
		return
	}
	caller := s.callerForRequest(ctx, sink)
	if err := s.access.requireManage(caller); err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.session.set_scope.request", err)
		return
	}
	if strings.TrimSpace(req.SessionId) == "" {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.session.set_scope.request", newAccessError("invalid_input", "sessionId is required"))
		return
	}
	scope := generatedScope(req.Scope.Value)
	s.mu.Lock()
	var targets []frameSink
	var matchedAccounts []string
	var matchedSession *connectedClientSession
	if session := s.clientSessions[req.SessionId]; session != nil {
		matchedSession = session
		matchedAccounts = append(matchedAccounts, session.AccountID)
		for target := range session.Sinks {
			targets = append(targets, target)
		}
	}
	if matchedSession == nil {
		for target, meta := range s.sinkClients {
			if meta != nil && s.connections[target] && meta.SessionID == req.SessionId {
				targets = append(targets, target)
				matchedAccounts = append(matchedAccounts, s.sinkAccountIDs[target])
			}
		}
	}
	s.mu.Unlock()
	for _, accountID := range matchedAccounts {
		if accountID == "owner" && caller.AccountID != "owner" {
			s.sendAccessRPCError(ctx, sink, req.RequestId, "access.session.set_scope.request", newAccessError("permission_denied", "Only the owner can modify the owner account"))
			return
		}
	}
	updated := matchedSession != nil || len(targets) > 0
	if updated {
		s.mu.Lock()
		if matchedSession != nil && s.clientSessions[req.SessionId] == matchedSession {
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
		for _, target := range append(targets, childSinks...) {
			s.startBackgroundTask(func() {
				sendCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				info := s.buildServerInfoPayloadForSink(target)
				info["scopeChanged"] = true
				_ = s.sendSessionMsg(sendCtx, target, "status", info)
			})
		}
		if scope != nil {
			queueErr := s.restrictQueuedSenders(sessionIDs, scope)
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
			if queueErr != nil {
				s.sendAccessRPCError(ctx, sink, req.RequestId, "access.session.set_scope.request", newAccessError("storage_error", "Scope changed but could not save queue revocation"))
				return
			}
		}
	}
	var wireScope any
	if scope != nil {
		wireScope = scope
	}
	_ = s.sendSessionMsg(ctx, sink, "access.session.set_scope.response", map[string]any{
		"requestId": req.RequestId, "sessionId": req.SessionId, "updated": updated, "scope": wireScope,
	})
}

func normalizeAccessScopePath(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	probe, err := filepath.Abs(pathutil.ExpandTilde(raw))
	if err != nil {
		return ""
	}
	// Only a genuinely absent suffix may inherit its nearest existing ancestor.
	// A dangling link or an inaccessible directory cannot establish authority.
	var tail []string
	for {
		resolved, err := pathutil.CanonicalPath(probe)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved)
		}
		if !os.IsNotExist(err) {
			return ""
		}
		if _, err := os.Lstat(probe); !os.IsNotExist(err) {
			return ""
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return ""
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
			if path == "" || seen[path] {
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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessInvitationCreateRequest]("access.invitation.create.request", raw)
	if decodeErr != nil {
		s.sendAccessRPCError(ctx, sink, "", "access.invitation.create.request", newAccessError("invalid_input", "Invalid invitation request"))
		return
	}
	var permissions []string
	if req.TargetPermissions != nil {
		permissions = daemonPermissionStrings(*req.TargetPermissions)
	}
	var expiresInMs *int64
	if req.ExpiresInMs != nil {
		value := int64(*req.ExpiresInMs)
		expiresInMs = &value
	}
	result, accessErr := s.access.createInvitation(s.callerForRequest(ctx, sink), invitationCreateInput{
		TargetKind: string(req.TargetKind), TargetAccountID: derefString(req.TargetAccountId),
		TargetLabel: derefString(req.TargetLabel), TargetPermissions: permissions,
		ExpiresInMs: expiresInMs,
	})
	if accessErr != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestId, "access.invitation.create.request", accessErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "access.invitation.create.response", map[string]any{
		"requestId":  req.RequestId,
		"invitation": result["invitation"],
		"token":      result["token"],
	})
	s.notifyAccessAccountsChanged()
}

func (s *Server) handleAccessInvitationList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessInvitationListRequest]("access.invitation.list.request", raw)
	if decodeErr != nil {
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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AccessInvitationRevokeRequest]("access.invitation.revoke.request", raw)
	if decodeErr != nil {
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
