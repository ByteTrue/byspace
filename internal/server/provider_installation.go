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
	entry, _ := configured[id].(map[string]any)
	builtin := false
	for _, spec := range providers.BuiltinProviders {
		if spec.ID == id {
			builtin = true
			break
		}
	}
	if !builtin && entry == nil {
		return providerinstallation.Launch{}, fmt.Errorf("provider %s is not configured", id)
	}
	if entry["enabled"] == false {
		return providerinstallation.Launch{}, fmt.Errorf("provider %s is disabled", id)
	}
	base, _ := entry["extends"].(string)
	base = strings.TrimSpace(base)
	launch := providers.LaunchConfig{Provider: id, ProviderConfig: entry}
	if id == "pi" && base != "acp" {
		launch.CommandOverride = s.piCommand
	}
	_, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return providerinstallation.Launch{}, err
	}
	kind := id
	if base != "" && base != "acp" {
		kind = base
	} else if base == "acp" && providers.GetProviderSpec(id).Protocol != "acp" {
		// An explicit ACP override of a native provider is not evidence that its
		// configured launcher implements the native CLI's installation contract.
		// Named ACP presets keep their separately established updater policies.
		kind = "acp"
	}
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
	if err == nil {
		switch request.Type {
		case "provider.installation.inspect.request":
			response["installation"], err = s.installations.Inspect(ctx, request.Provider, request.Refresh)
		case "provider.installation.check.request":
			response["check"], err = s.installations.Check(ctx, request.Provider, request.Refresh)
		case "provider.installation.update.request":
			response["operation"], err = s.installations.Update(request.Provider)
		case "provider.installation.get_update.request":
			response["operation"] = s.installations.Snapshot(request.Provider)
		case "provider.installation.cancel_update.request":
			err = s.installations.Cancel(request.Provider, request.OperationID)
			response["operation"] = s.installations.Snapshot(request.Provider)
		}
	}
	if err != nil {
		response["error"] = err.Error()
		delete(response, "installation")
		delete(response, "check")
		delete(response, "operation")
	}
	_ = sendSessionMsg(ctx, sink, strings.TrimSuffix(request.Type, ".request")+".response", response)
}
