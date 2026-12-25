package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/providerinstallation"
	"github.com/ByteTrue/byspace/internal/store"
)

func (s *Server) installationLaunch(id string) (providerinstallation.Launch, error) {
	config := s.store.LoadDaemonConfig()
	configured, _ := config["providers"].(map[string]any)
	resolved, err := providers.ResolveProvider(id, configured)
	if err != nil {
		return providerinstallation.Launch{}, err
	}
	entry := resolved.Config()
	if !providers.IsKnownProvider(id) && entry == nil {
		return providerinstallation.Launch{}, fmt.Errorf("provider %s is not configured", id)
	}
	if entry["enabled"] == false {
		return providerinstallation.Launch{}, fmt.Errorf("provider %s is disabled", id)
	}
	launch := providerCatalogLaunch(id, entry, s.piCommand)
	_, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return providerinstallation.Launch{}, err
	}
	kind := resolved.BaseID()
	args := append([]string(nil), argv[min(1, len(argv)):]...)
	// These suffixes select the session protocol, not the underlying CLI command.
	if kind == "copilot" && len(args) > 0 && args[len(args)-1] == "--acp" {
		args = args[:len(args)-1]
	}
	if kind == "opencode" {
		command = strings.TrimSuffix(command, " acp")
	}
	env := execres.AppendStandardDirs(s.agentEnv(store.AgentRecord{Provider: id}))
	return providerinstallation.Launch{Kind: kind, Command: command, Args: args, Env: env, Cwd: s.homeDir, ChecksDisabled: config["providerUpdateChecks"] == false}, nil
}

func providerInstallationInspectionPayload(inspection providerinstallation.Inspection) map[string]any {
	return map[string]any{
		"status":     inspection.Status,
		"version":    inspection.Version,
		"installUrl": inspection.InstallURL,
		"updateUrl":  inspection.UpdateURL,
		"canUpdate":  inspection.CanUpdate,
		"message":    inspection.Message,
	}
}

func providerInstallationCheckPayload(check providerinstallation.Check) map[string]any {
	versions := check.Versions
	if versions == nil {
		versions = []string{}
	}
	return map[string]any{
		"status":   check.Status,
		"versions": versions,
		"message":  check.Message,
	}
}

func providerInstallationOperationPayload(op *providerinstallation.Operation) any {
	if op == nil {
		return nil
	}
	return map[string]any{
		"id":         op.ID,
		"status":     op.Status,
		"output":     op.Output,
		"truncated":  op.Truncated,
		"message":    op.Message,
		"startedAt":  op.StartedAt,
		"finishedAt": op.FinishedAt,
	}
}

func (s *Server) handleProviderInstallation(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var request struct {
		Type        string `json:"type"`
		RequestID   string `json:"requestId"`
		Provider    string `json:"provider"`
		Refresh     bool   `json:"refresh"`
		OperationID string `json:"operationId"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&request)
	response := map[string]any{"requestId": request.RequestID, "provider": request.Provider, "error": nil}
	responseType := strings.TrimSuffix(request.Type, ".request") + ".response"
	if err == nil {
		switch request.Type {
		case "provider.installation.inspect.request":
			responseType = "provider.installation.inspect.response"
			installation, inspectErr := s.installations.Inspect(ctx, request.Provider, request.Refresh)
			response["installation"] = providerInstallationInspectionPayload(installation)
			err = inspectErr
		case "provider.installation.check.request":
			responseType = "provider.installation.check.response"
			check, checkErr := s.installations.Check(ctx, request.Provider, request.Refresh)
			response["check"] = providerInstallationCheckPayload(check)
			err = checkErr
		case "provider.installation.update.request":
			responseType = "provider.installation.update.response"
			operation, updateErr := s.installations.Update(request.Provider)
			response["operation"] = providerInstallationOperationPayload(operation)
			err = updateErr
		case "provider.installation.get_update.request":
			responseType = "provider.installation.get_update.response"
			response["operation"] = providerInstallationOperationPayload(s.installations.Snapshot(request.Provider))
		case "provider.installation.cancel_update.request":
			responseType = "provider.installation.cancel_update.response"
			err = s.installations.Cancel(request.Provider, request.OperationID)
			response["operation"] = providerInstallationOperationPayload(s.installations.Snapshot(request.Provider))
		}
	}
	if err != nil {
		response["error"] = err.Error()
		delete(response, "installation")
		delete(response, "check")
		delete(response, "operation")
	}
	switch request.Type {
	case "provider.installation.inspect.request":
		_ = s.sendSessionMsg(ctx, sink, "provider.installation.inspect.response", response)
	case "provider.installation.check.request":
		_ = s.sendSessionMsg(ctx, sink, "provider.installation.check.response", response)
	case "provider.installation.update.request":
		_ = s.sendSessionMsg(ctx, sink, "provider.installation.update.response", response)
	case "provider.installation.get_update.request":
		_ = s.sendSessionMsg(ctx, sink, "provider.installation.get_update.response", response)
	case "provider.installation.cancel_update.request":
		_ = s.sendSessionMsg(ctx, sink, "provider.installation.cancel_update.response", response)
	default:
		_ = s.sendSessionMsg(ctx, sink, responseType, response)
	}
}
