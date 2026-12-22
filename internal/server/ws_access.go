package server

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/pathutil"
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
	s.mu.Lock()
	accountID := s.sinkAccountIDs[sink]
	localIPC := s.sinkTransports[sink] == "local_ipc"
	transport := s.sinkTransports[sink]
	sessionID := ""
	if meta := s.sinkClients[sink]; meta != nil {
		sessionID = meta.SessionID
	}
	var proven *provenDeviceIdentity
	if device, ok := s.sinkProvenDevices[sink]; ok {
		copied := device
		proven = &copied
	}
	s.mu.Unlock()
	return accessCaller{
		AccountID:    accountID,
		Permissions:  s.authorizationForSink(sink).List(),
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
	_ = sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId": requestID, "requestType": requestType, "error": err.message, "code": err.code,
	})
}

func (s *Server) handleAccessStatusGet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	caller := s.callerForSink(sink)
	if caller.AccountID == "" {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.status.get.request", newAccessError("permission_denied", "Authenticated daemon account is required"))
		return
	}
	status, err := s.access.getStatus(caller.AccountID)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.status.get.request", err)
		return
	}
	payload := map[string]any{
		"requestId": req.RequestID, "policy": status["policy"],
		"currentAccount": status["currentAccount"],
	}
	_ = sendSessionMsg(ctx, sink, "access.status.get.response", payload)
}

func (s *Server) handleAccessPolicySet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID         string  `json:"requestId"`
		Mode              *string `json:"mode"`
		RelayRequiresAuth *bool   `json:"relayRequiresAuth"`
	}
	_ = json.Unmarshal(raw, &req)
	caller := s.callerForSink(sink)
	if caller.AccountID == "" {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.policy.set.request", newAccessError("permission_denied", "Authenticated daemon account is required"))
		return
	}
	previous, after, err := s.access.setPolicy(caller, req.Mode, req.RelayRequiresAuth)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.policy.set.request", err)
		return
	}
	enrolledCredentialID := ""
	turnsOnAuth := (after.Mode == "protected" && previous.Mode != "protected") ||
		(after.RelayRequiresAuth && !previous.RelayRequiresAuth)
	if turnsOnAuth && caller.ProvenDevice != nil && caller.AccountID != "" {
		if summary, enrollErr := s.access.enrollDevice(
			caller.AccountID, "ed25519", caller.ProvenDevice.PublicKeyB64,
			caller.ProvenDevice.Label, caller.ProvenDevice.ClientType, false,
		); enrollErr == nil {
			if credentialID, _ := summary["id"].(string); credentialID != "" {
				enrolledCredentialID = credentialID
				s.adoptSinkCredential(sink, credentialID)
			}
		}
	}
	if s.networkTunnel != nil && caller.SessionID != "" {
		if after.Mode == "protected" && previous.Mode != "protected" {
			s.networkTunnel.revokeUnprotected(struct {
				relayOnly       bool
				exceptSessionID string
			}{relayOnly: false, exceptSessionID: caller.SessionID})
		} else if after.RelayRequiresAuth && !previous.RelayRequiresAuth {
			s.networkTunnel.revokeUnprotected(struct {
				relayOnly       bool
				exceptSessionID string
			}{relayOnly: true, exceptSessionID: caller.SessionID})
		}
	}
	evicted := 0
	if after.Mode == "protected" && previous.Mode != "protected" {
		evicted = s.evictAccessSessions(sink, "Authentication required", func(authMethod, _ string, _, _, _ string) bool {
			return authMethod == "unprotected"
		})
	} else if after.RelayRequiresAuth && !previous.RelayRequiresAuth {
		evicted = s.evictAccessSessions(sink, "Authentication required", func(authMethod, transport, _, _, _ string) bool {
			return authMethod == "unprotected" && transport == "relay"
		})
	}
	if evicted > 0 || previous.Mode != after.Mode || previous.RelayRequiresAuth != after.RelayRequiresAuth {
		s.broadcastServerInfoToAdmitted()
		s.notifyConnectedClientsChanged()
	}
	s.notifyAccessAccountsChanged()
	var enrolledCredentialValue any
	if enrolledCredentialID != "" {
		enrolledCredentialValue = enrolledCredentialID
	}
	_ = sendSessionMsg(ctx, sink, "access.policy.set.response", map[string]any{
		"requestId": req.RequestID, "policy": after,
		"enrolledCredentialId":     enrolledCredentialValue,
		"disconnectedSessionCount": evicted,
	})
}

func (s *Server) notifyAccessAccountsChanged() {
	s.mu.Lock()
	observers := make(map[frameSink]string, len(s.accessSubscriptions))
	for sink, subID := range s.accessSubscriptions {
		if s.connections[sink] && subID != "" {
			observers[sink] = subID
		}
	}
	s.mu.Unlock()
	for sink, subID := range observers {
		sink, subID := sink, subID
		caller := s.callerForSink(sink)
		snapshot, err := s.access.listAccounts(caller)
		if err != nil {
			continue
		}
		go func() {
			sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			payload := map[string]any{
				"subscriptionId": subID, "accounts": snapshot["accounts"],
			}
			if invitations, ok := snapshot["invitations"]; ok {
				payload["invitations"] = invitations
			}
			_ = sendSessionMsg(sendCtx, sink, "access.accounts.changed", payload)
		}()
	}
}

func (s *Server) handleAccessAccountsList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Observe   bool   `json:"observe"`
	}
	_ = json.Unmarshal(raw, &req)
	caller := s.callerForSink(sink)
	snapshot, err := s.access.listAccounts(caller)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.accounts.list.request", err)
		return
	}
	payload := map[string]any{"requestId": req.RequestID, "accounts": snapshot["accounts"]}
	if invitations, ok := snapshot["invitations"]; ok {
		payload["invitations"] = invitations
	}
	if req.Observe {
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
	_ = sendSessionMsg(ctx, sink, "access.accounts.list.response", payload)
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
	caller := s.callerForSink(sink)
	targetAccountID := strings.TrimSpace(req.AccountID)
	if targetAccountID == "" {
		targetAccountID = caller.AccountID
	}
	oldPermissions := s.access.accountPermissions(targetAccountID)
	result, err := s.access.updateAccount(caller, input)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.update.request", err)
		return
	}
	entry := result["account"].(map[string]any)
	if accountID, ok := entry["id"].(string); ok && accountID != "" {
		label, _ := entry["label"].(string)
		permissions, _ := entry["permissions"].([]string)
		permissionsChanged := !samePermissionSet(oldPermissions, permissions)
		s.applyAccountDirectoryUpdate(accountID, label, permissions)
		if permissionsChanged {
			s.revokeHostAuthorityForAccount(accountID)
			if !accessContainsString(permissions, "workspace.write") && s.networkTunnel != nil {
				s.networkTunnel.revokePrincipal(accountID)
			}
		}
		s.broadcastServerInfoToAdmitted()
		s.notifyConnectedClientsChanged()
	}
	_ = sendSessionMsg(ctx, sink, "access.account.update.response", map[string]any{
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

func (s *Server) applyAccountDirectoryUpdate(accountID, label string, permissions []string) {
	s.mu.Lock()
	seen := make(map[frameSink]bool)
	var sinks []frameSink
	for target, meta := range s.sinkClients {
		if meta != nil && s.connections[target] && s.sinkAccountIDs[target] == accountID {
			if !seen[target] {
				seen[target] = true
				sinks = append(sinks, target)
			}
			if label != "" {
				meta.AccountLabel = label
			}
		}
	}
	for target, targetAccount := range s.sinkAccountIDs {
		if targetAccount == accountID && s.connections[target] && !seen[target] {
			seen[target] = true
			sinks = append(sinks, target)
		}
	}
	s.mu.Unlock()
	for _, target := range sinks {
		next := append([]string(nil), permissions...)
		s.mu.Lock()
		if ceiling, ok := s.sinkPermissionCeilings[target]; ok && ceiling != nil {
			next = intersectHostPermissions(permissions, ceiling)
		}
		s.mu.Unlock()
		s.SetSinkPermissions(target, next)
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
	result, err := s.access.setAccountAvatar(s.callerForSink(sink), req.AccountID, req.Source.Type, req.Source.Data)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.avatar.set.request", err)
		return
	}
	_ = sendSessionMsg(ctx, sink, "access.account.avatar.set.response", map[string]any{
		"requestId": req.RequestID, "accountId": result["accountId"], "avatarRevision": result["avatarRevision"],
	})
}

func (s *Server) handleAccessAccountAvatarGet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AccountID string `json:"accountId"`
	}
	_ = json.Unmarshal(raw, &req)
	result, err := s.access.getAccountAvatar(req.AccountID)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.avatar.get.request", err)
		return
	}
	payload := map[string]any{
		"requestId": req.RequestID, "accountId": result["accountId"],
		"avatarRevision": result["avatarRevision"], "avatar": result["avatar"],
	}
	_ = sendSessionMsg(ctx, sink, "access.account.avatar.get.response", payload)
}

func (s *Server) handleAccessAccountRevoke(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AccountID string `json:"accountId"`
	}
	_ = json.Unmarshal(raw, &req)
	revoked, err := s.access.revokeAccount(s.callerForSink(sink), req.AccountID)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.revoke.request", err)
		return
	}
	if revoked {
		if s.networkTunnel != nil {
			s.networkTunnel.revokePrincipal(req.AccountID)
		}
		s.evictAccessSessionsByAccount(req.AccountID)
		s.broadcastServerInfoToAdmitted()
		s.notifyConnectedClientsChanged()
	}
	_ = sendSessionMsg(ctx, sink, "access.account.revoke.response", map[string]any{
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
	_, oldPermissions, existed := s.access.externalAccountSummary(strings.TrimSpace(req.Provider), strings.TrimSpace(req.Subject))
	result, _, err := s.access.upsertExternalAccount(s.callerForSink(sink), input)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.account.upsert_external.request", err)
		return
	}
	if entry, ok := result["account"].(map[string]any); ok {
		if accountID, _ := entry["id"].(string); accountID != "" {
			label, _ := entry["label"].(string)
			permissions, _ := entry["permissions"].([]string)
			permissionsChanged := existed && !samePermissionSet(oldPermissions, permissions)
			s.applyAccountDirectoryUpdate(accountID, label, permissions)
			if permissionsChanged {
				s.revokeHostAuthorityForAccount(accountID)
				if !accessContainsString(permissions, "workspace.write") && s.networkTunnel != nil {
					s.networkTunnel.revokePrincipal(accountID)
				}
				s.broadcastServerInfoToAdmitted()
				s.notifyConnectedClientsChanged()
			}
		}
	}
	_ = sendSessionMsg(ctx, sink, "access.account.upsert_external.response", map[string]any{
		"requestId": req.RequestID, "account": result["account"],
	})
}

func (s *Server) handleAccessCredentialRevoke(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID    string `json:"requestId"`
		CredentialID string `json:"credentialId"`
	}
	_ = json.Unmarshal(raw, &req)
	revoked, err := s.access.revokeCredential(s.callerForSink(sink), req.CredentialID)
	if err != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.credential.revoke.request", err)
		return
	}
	if revoked {
		if s.networkTunnel != nil {
			s.networkTunnel.revokeCredential(req.CredentialID)
		}
		s.evictAccessSessionsByCredential(req.CredentialID)
		s.broadcastServerInfoToAdmitted()
		s.notifyConnectedClientsChanged()
	}
	_ = sendSessionMsg(ctx, sink, "access.credential.revoke.response", map[string]any{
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
	caller := s.callerForSink(sink)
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
	evicted := s.evictAccessSessions(nil, "Session evicted", func(_, _, targetAccount, _, targetSession string) bool {
		if accountID != "" {
			return targetAccount == accountID
		}
		return targetSession == sessionID
	})
	if evicted > 0 {
		s.broadcastServerInfoToAdmitted()
		s.notifyConnectedClientsChanged()
	}
	_ = sendSessionMsg(ctx, sink, "access.session.evict.response", map[string]any{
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
	caller := s.callerForSink(sink)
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
	for target, meta := range s.sinkClients {
		if meta != nil && s.connections[target] && meta.SessionID == req.SessionID {
			targets = append(targets, target)
			matchedAccounts = append(matchedAccounts, s.sinkAccountIDs[target])
		}
	}
	s.mu.Unlock()
	for _, accountID := range matchedAccounts {
		if accountID == "owner" && caller.AccountID != "owner" {
			s.sendAccessRPCError(ctx, sink, req.RequestID, "access.session.set_scope.request", newAccessError("permission_denied", "Only the owner can modify the owner account"))
			return
		}
	}
	updated := len(targets) > 0
	if updated {
		s.mu.Lock()
		if s.sinkScopes == nil {
			s.sinkScopes = make(map[frameSink]*sessionAccessScope)
		}
		for _, target := range targets {
			s.sinkScopes[target] = scope
		}
		s.mu.Unlock()
	}
	var wireScope any
	if scope != nil {
		wireScope = scope
	}
	_ = sendSessionMsg(ctx, sink, "access.session.set_scope.response", map[string]any{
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
	result, accessErr := s.access.createInvitation(s.callerForSink(sink), invitationCreateInput{
		TargetKind: req.TargetKind, TargetAccountID: req.TargetAccountID,
		TargetLabel: req.TargetLabel, TargetPermissions: req.TargetPermissions,
		ExpiresInMs: req.ExpiresInMs,
	})
	if accessErr != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.invitation.create.request", accessErr)
		return
	}
	_ = sendSessionMsg(ctx, sink, "access.invitation.create.response", map[string]any{
		"requestId":  req.RequestID,
		"invitation": result["invitation"],
		"token":      result["token"],
	})
	s.notifyAccessAccountsChanged()
}

func (s *Server) handleAccessInvitationList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	invitations, accessErr := s.access.listInvitations(s.callerForSink(sink))
	if accessErr != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.invitation.list.request", accessErr)
		return
	}
	_ = sendSessionMsg(ctx, sink, "access.invitation.list.response", map[string]any{
		"requestId": req.RequestID, "invitations": invitations,
	})
}

func (s *Server) handleAccessInvitationRevoke(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID    string `json:"requestId"`
		InvitationID string `json:"invitationId"`
	}
	_ = json.Unmarshal(raw, &req)
	if strings.TrimSpace(req.InvitationID) == "" {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.invitation.revoke.request", newAccessError("invalid_input", "invitationId is required"))
		return
	}
	revoked, accessErr := s.access.revokeInvitation(s.callerForSink(sink), req.InvitationID)
	if accessErr != nil {
		s.sendAccessRPCError(ctx, sink, req.RequestID, "access.invitation.revoke.request", accessErr)
		return
	}
	_ = sendSessionMsg(ctx, sink, "access.invitation.revoke.response", map[string]any{
		"requestId": req.RequestID, "invitationId": req.InvitationID, "revoked": revoked,
	})
	s.notifyAccessAccountsChanged()
}

func (s *Server) sinkProvenDeviceOf(sink frameSink) (provenDeviceIdentity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	device, ok := s.sinkProvenDevices[sink]
	return device, ok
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
	if s.connections[sink] {
		s.sinkCredentialIDs[sink] = credentialID
	}
	if meta := s.sinkClients[sink]; meta != nil {
		meta.CredentialID = credentialID
		if meta.AuthMethod == "unprotected" {
			meta.AuthMethod = "device_key"
		}
	}
	if s.sinkAuthMethods[sink] == "unprotected" {
		s.sinkAuthMethods[sink] = "device_key"
	}
	var sessionID string
	if meta := s.sinkClients[sink]; meta != nil {
		sessionID = meta.SessionID
	}
	s.mu.Unlock()
	if sessionID != "" && s.networkTunnel != nil {
		s.networkTunnel.bindSessionToCredential(sessionID, credentialID)
	}
	s.notifyConnectedClientsChanged()
}

func (s *Server) evictAccessSessions(exceptSink frameSink, closeReason string, filter func(authMethod, transport, accountID, credentialID, sessionID string) bool) int {
	s.mu.Lock()
	var targets []frameSink
	var revokedSessionIDs []string
	for sink, admitted := range s.connections {
		if !admitted || (exceptSink != nil && sink == exceptSink) {
			continue
		}
		authMethod := s.sinkAuthMethods[sink]
		if authMethod == "local_credential" || authMethod == "agent_credential" {
			continue
		}
		sessionID := ""
		if meta := s.sinkClients[sink]; meta != nil {
			sessionID = meta.SessionID
		}
		if !filter(authMethod, s.sinkTransports[sink], s.sinkAccountIDs[sink], s.sinkCredentialIDs[sink], sessionID) {
			continue
		}
		targets = append(targets, sink)
		if sessionID != "" {
			revokedSessionIDs = append(revokedSessionIDs, sessionID)
		}
		delete(s.connections, sink)
		delete(s.sinkClients, sink)
		delete(s.clientSubscriptions, sink)
		delete(s.accessSubscriptions, sink)
		delete(s.sinkScopes, sink)
		delete(s.sinkPermissions, sink)
		delete(s.sinkAuthMethods, sink)
		delete(s.sinkAgentIDs, sink)
		delete(s.sinkAccountIDs, sink)
		delete(s.sinkCredentialIDs, sink)
		delete(s.sinkProvenDevices, sink)
		delete(s.sinkProducers, sink)
		delete(s.sinkSourceIDs, sink)
		delete(s.sinkPermissionCeilings, sink)
		delete(s.timelineViews, sink)
		delete(s.connectionPresence, sink)
	}
	s.mu.Unlock()
	for _, sink := range targets {
		s.revokeHostRoutesForSink(sink, "permission_denied", callerAuthorityChangedMessage)
		s.revokeHostLinkChannelsForSink(sink, "Physical link authority or connection changed")
	}
	if s.networkTunnel != nil {
		for _, sessionID := range revokedSessionIDs {
			s.networkTunnel.revokeSession(sessionID)
		}
	}
	for _, sink := range targets {
		s.relayAuthForget(sink)
		go func(sk frameSink) { _ = sk.Close(wsCloseAuthFailed, closeReason) }(sink)
	}
	return len(targets)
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

func (s *Server) sinkScopeAllows(sink frameSink, msgType string, raw json.RawMessage) (bool, string) {
	s.mu.Lock()
	scope := s.sinkScopes[sink]
	s.mu.Unlock()
	if scope == nil {
		return true, ""
	}
	if scopeMessageUnrestricted(msgType) {
		return true, ""
	}
	if msgType == "file.upload.request" {
		return false, "Operation is not allowed under a scoped session"
	}
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return true, ""
	}
	allowsProject := func(id string) bool {
		if id == "" {
			return true
		}
		if scope.ProjectIDs != nil && !accessContainsString(scope.ProjectIDs, id) {
			return false
		}
		projects, _ := s.store.ListProjects()
		var root string
		for _, project := range projects {
			if project.ProjectID == id {
				root = project.RootPath
				break
			}
		}
		if root == "" {
			return scope.WorkspaceIDs == nil && scope.PathPrefixes == nil
		}
		if scope.PathPrefixes != nil && !pathAllowedByPrefixes(scope.PathPrefixes, root) {
			return false
		}
		if scope.WorkspaceIDs != nil {
			workspaces, _ := s.store.ListWorkspaces()
			for _, ws := range workspaces {
				if ws.ProjectID == id && accessContainsString(scope.WorkspaceIDs, ws.WorkspaceID) {
					return true
				}
			}
			return false
		}
		return true
	}
	allowsWorkspace := func(id string) bool {
		if id == "" {
			return true
		}
		if scope.WorkspaceIDs != nil && !accessContainsString(scope.WorkspaceIDs, id) {
			return false
		}
		workspaces, _ := s.store.ListWorkspaces()
		for _, workspace := range workspaces {
			if workspace.WorkspaceID != id {
				continue
			}
			if scope.ProjectIDs != nil && workspace.ProjectID != "" && !accessContainsString(scope.ProjectIDs, workspace.ProjectID) {
				return false
			}
			if scope.PathPrefixes != nil && !pathAllowedByPrefixes(scope.PathPrefixes, workspace.Cwd) {
				return false
			}
			return true
		}
		return scope.WorkspaceIDs == nil && scope.ProjectIDs == nil && scope.PathPrefixes == nil
	}
	allowsPath := func(candidate string) bool {
		if candidate == "" {
			return true
		}
		cleaned := normalizeAccessScopePath(candidate)
		if scope.PathPrefixes != nil && !pathAllowedByPrefixes(scope.PathPrefixes, cleaned) {
			return false
		}
		if scope.WorkspaceIDs != nil || scope.ProjectIDs != nil {
			allowed := false
			if workspaces, err := s.store.ListWorkspaces(); err == nil {
				for _, ws := range workspaces {
					root := normalizeAccessScopePath(ws.Cwd)
					if !pathutil.IsWithin(root, cleaned) {
						continue
					}
					if scope.WorkspaceIDs != nil && !accessContainsString(scope.WorkspaceIDs, ws.WorkspaceID) {
						continue
					}
					if scope.ProjectIDs != nil && ws.ProjectID != "" && !accessContainsString(scope.ProjectIDs, ws.ProjectID) {
						continue
					}
					allowed = true
					break
				}
			}
			if !allowed && scope.ProjectIDs != nil {
				projects, _ := s.store.ListProjects()
				for _, project := range projects {
					if !accessContainsString(scope.ProjectIDs, project.ProjectID) {
						continue
					}
					if pathutil.IsWithin(normalizeAccessScopePath(project.RootPath), cleaned) {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				return false
			}
		}
		return true
	}
	allowsWorkspaceLocation := func(workspaceID, cwd string) bool {
		if workspaceID != "" && !allowsWorkspace(workspaceID) {
			return false
		}
		if cwd != "" && !allowsPath(cwd) {
			return false
		}
		return true
	}
	allowsAgent := func(id string) bool {
		if id == "" {
			return true
		}
		rec, err := s.store.GetAgent(id)
		if err != nil || rec == nil || rec.ID == "" {
			return false
		}
		if rec.WorkspaceID != "" && !allowsWorkspace(rec.WorkspaceID) {
			return false
		}
		if rec.Cwd != "" && !allowsPath(rec.Cwd) {
			return false
		}
		if rec.WorkspaceID == "" && rec.Cwd == "" && (scope.ProjectIDs != nil || scope.WorkspaceIDs != nil || scope.PathPrefixes != nil) {
			return false
		}
		return true
	}
	allowsTerminal := func(id string) bool {
		if id == "" {
			return true
		}
		s.mu.Lock()
		var found *terminalScopeLocation
		for _, term := range s.terminals {
			if term != nil && term.ID == id {
				found = &terminalScopeLocation{workspaceID: term.WorkspaceID, cwd: term.Cwd}
				break
			}
		}
		s.mu.Unlock()
		if found == nil {
			return false
		}
		return allowsWorkspaceLocation(found.workspaceID, found.cwd)
	}
	checkString := func(key, value string, allow func(string) bool, label string) (bool, string) {
		if strings.TrimSpace(value) == "" {
			return true, ""
		}
		if allow(strings.TrimSpace(value)) {
			return true, ""
		}
		return false, label + " " + value + " is outside session scope"
	}
	checkList := func(key string, allow func(string) bool, label string) (bool, bool) {
		rawValue, ok := fields[key]
		if !ok {
			return true, false
		}
		items, ok := rawValue.([]any)
		if !ok {
			return true, false
		}
		for _, item := range items {
			value, ok := item.(string)
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			if !allow(strings.TrimSpace(value)) {
				return false, true
			}
		}
		return true, true
	}
	cwdValue, _ := fields["cwd"].(string)
	allowed := true
	reason := ""
	hasTarget := false
	for _, spec := range []struct {
		key   string
		allow func(string) bool
		label string
	}{
		{"projectId", allowsProject, "Project"},
		{"workspaceId", allowsWorkspace, "Workspace"},
		{"agentId", allowsAgent, "Agent"},
		{"parentAgentId", allowsAgent, "Agent"},
		{"callerAgentId", allowsAgent, "Agent"},
		{"terminalId", allowsTerminal, "Terminal"},
	} {
		rawValue, present := fields[spec.key]
		if !present {
			continue
		}
		if spec.key == "agentId" {
			if list, ok := rawValue.([]any); ok {
				for _, item := range list {
					value, _ := item.(string)
					if strings.TrimSpace(value) == "" {
						continue
					}
					hasTarget = true
					if !spec.allow(strings.TrimSpace(value)) {
						allowed, reason = false, spec.label+" "+value+" is outside session scope"
						break
					}
				}
				continue
			}
		}
		value, ok := rawValue.(string)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		hasTarget = true
		if ok, nextReason := checkString(spec.key, value, spec.allow, spec.label); !ok {
			allowed, reason = false, nextReason
			break
		}
	}
	if allowed {
		for _, spec := range []struct {
			key   string
			allow func(string) bool
			label string
		}{
			{"agentIds", allowsAgent, "Agent"},
			{"terminalIds", allowsTerminal, "Terminal"},
			{"workspaceIds", allowsWorkspace, "Workspace"},
		} {
			if ok, existed := checkList(spec.key, spec.allow, spec.label); !ok {
				allowed, reason = false, spec.label+" is outside session scope"
				break
			} else if existed {
				hasTarget = true
			}
		}
	}
	if allowed {
		for _, key := range []string{"cwd", "repoRoot", "worktreePath", "path"} {
			rawValue, ok := fields[key]
			if !ok {
				continue
			}
			value, ok := rawValue.(string)
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			hasTarget = true
			candidate := strings.TrimSpace(value)
			if key == "path" && cwdValue != "" && !filepath.IsAbs(candidate) {
				candidate = filepath.Join(cwdValue, candidate)
			}
			if !allowsPath(candidate) {
				allowed, reason = false, key+" "+value+" is outside session scope"
				break
			}
		}
	}
	if allowed {
		for _, nestedKey := range []string{"config", "overrides", "source"} {
			nested, ok := fields[nestedKey].(map[string]any)
			if !ok {
				continue
			}
			if value, ok := nested["cwd"].(string); ok && strings.TrimSpace(value) != "" {
				hasTarget = true
				if !allowsPath(value) {
					allowed, reason = false, "Path "+value+" is outside session scope"
					break
				}
			}
			if value, ok := nested["path"].(string); ok && strings.TrimSpace(value) != "" {
				hasTarget = true
				if !allowsPath(value) {
					allowed, reason = false, "Path "+value+" is outside session scope"
					break
				}
			}
			if value, ok := nested["projectId"].(string); ok && strings.TrimSpace(value) != "" {
				hasTarget = true
				if !allowsProject(strings.TrimSpace(value)) {
					allowed, reason = false, "Project "+value+" is outside session scope"
					break
				}
			}
			if value, ok := nested["workspaceId"].(string); ok && strings.TrimSpace(value) != "" {
				hasTarget = true
				if !allowsWorkspace(strings.TrimSpace(value)) {
					allowed, reason = false, "Workspace "+value+" is outside session scope"
					break
				}
			}
			if nestedKey == "source" && nested["kind"] == "managed_directory" {
				allowed, reason = false, "Managed directory workspace creation is not allowed under a scoped session"
				break
			}
		}
	}
	if allowed && msgType == "resume_agent_request" {
		handle, _ := fields["handle"].(map[string]any)
		provider, _ := handle["provider"].(string)
		sessionID, _ := handle["sessionId"].(string)
		if provider == "" || sessionID == "" {
			allowed, reason = false, "Agent persistence handle is outside session scope"
		} else {
			agents, _ := s.store.ListAgents()
			matched := false
			for _, agent := range agents {
				if agent.Persistence == nil || agent.Persistence.Provider != provider || agent.Persistence.SessionID != sessionID {
					continue
				}
				matched = true
				if !allowsAgent(agent.ID) {
					allowed, reason = false, "Agent persistence handle is outside session scope"
					break
				}
			}
			if allowed && !matched {
				allowed, reason = false, "Agent persistence handle is outside session scope"
			}
		}
	}
	if allowed && msgType == "project.remove.request" {
		projectID, _ := fields["projectId"].(string)
		if projectID != "" {
			workspaces, _ := s.store.ListWorkspaces()
			for _, ws := range workspaces {
				if ws.ProjectID == projectID && !allowsWorkspace(ws.WorkspaceID) {
					allowed, reason = false, "Workspace "+ws.WorkspaceID+" is outside session scope"
					break
				}
			}
		}
	}
	if allowed && scopeRequiresTarget(msgType) && !hasTarget {
		allowed, reason = false, "Target is outside session scope"
	}
	if !allowed {
		return false, reason
	}
	return true, ""
}

type terminalScopeLocation struct {
	workspaceID string
	cwd         string
}

func scopeMessageUnrestricted(msgType string) bool {
	if strings.HasPrefix(msgType, "access.") || strings.HasPrefix(msgType, "daemon.") {
		return true
	}
	switch msgType {
	case "ping", "connection_heartbeat", "client_heartbeat",
		"fetch_agent_history_request", "fetch_agents_request", "fetch_workspaces_request",
		"project.list.request", "project.suggestions.request",
		"list_available_providers_request", "list_commands_request", "list_provider_features_request",
		"list_provider_models_request", "list_provider_modes_request",
		"get_daemon_config_request", "get_providers_snapshot_request", "diagnostics.request",
		"project.icon.get.request", "workspace.label.list.request", "schedule/list",
		"agent.skills.get_status.request", "unsubscribe_terminal_request",
		"unsubscribe_checkout_diff_request", "diff.unsubscribe.request",
		"fs.file.unsubscribe.request":
		return true
	default:
		return false
	}
}

func scopeRequiresTarget(msgType string) bool {
	switch msgType {
	case "create_agent_request", "agent.create.request", "create_terminal_request",
		"workspace.create.request", "import_agent_request":
		return true
	default:
		return false
	}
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
	cleaned := filepath.Clean(candidate)
	for _, prefix := range prefixes {
		if pathutil.IsWithin(filepath.Clean(prefix), cleaned) {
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
