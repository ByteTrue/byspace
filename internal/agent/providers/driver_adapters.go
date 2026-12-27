package providers

import (
	"context"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

var driverAdapters map[sdk.Protocol]DriverAdapter

func init() {
	driverAdapters = map[sdk.Protocol]DriverAdapter{
		sdk.ProtocolClaudeStream: {
			protocol: sdk.ProtocolClaudeStream,
			launch: func(req DriverLaunch) (ManagedSession, error) {
				session, err := StartClaudeSession(req.Config, req.Command)
				if err != nil {
					return nil, err
				}
				return session, nil
			},
			probeCatalog: probeClaudeCatalog,
			listHistory: func(_ context.Context, req DriverHistory) ([]sdk.ImportableSession, error) {
				return listClaudeHistory(req)
			},
			validateOptions:      validateClaudeProviderOptions,
			featureKeys:          []string{"fast_mode", "ultracode"},
			resolveModelIdentity: newModelIdentityHook(nil, anthropicDefaultModelProvider),
			encodeImages:         imageBlocksForClaude,
			supportsAvailability: true,
		},
		sdk.ProtocolCodexRPC: {
			protocol: sdk.ProtocolCodexRPC,
			launch: func(req DriverLaunch) (ManagedSession, error) {
				session, err := startCodexSessionWithArgs(req.Config, req.Command, req.Args)
				if err != nil {
					return nil, err
				}
				return session, nil
			},
			probeCatalog:     probeCodexCatalog,
			listHistory:      listCodexHistory,
			archiveNative:    archiveCodexNative,
			normalizeOptions: func(options map[string]any) map[string]any { return normalizeCodexOptions(options) },
			validateOptions:  validateCodexProviderOptions,
			featureKeys:      []string{"service_tier", "plan_mode", "fast_mode"},
			normalizeFeatureValues: func(values map[string]any) map[string]any {
				return resetCodexControls(values)
			},
			resolveModelIdentity: newModelIdentityHook(codexModelPrefix, codexDefaultModelProvider),
			encodeImages:         imageBlocksForCodex,
			supportsAvailability: true,
		},
		sdk.ProtocolOpenCodeHTTP: {
			protocol: sdk.ProtocolOpenCodeHTTP,
			launch: func(req DriverLaunch) (ManagedSession, error) {
				session, err := startOpenCodeSessionWithArgs(req.Config, req.Command, req.Args)
				if err != nil {
					return nil, err
				}
				return session, nil
			},
			probeCatalog:         probeOpenCodeDriverCatalog,
			listHistory:          listOpenCodeHistory,
			archiveNative:        archiveOpenCodeNative,
			validateOptions:      validateOpenCodeProviderOptions,
			resolveModelIdentity: newModelIdentityHook(splitAnyModelPrefix, selectionDefaultModelProvider),
			encodeImages:         imageBlocksForOpenCode,
			supportsAvailability: true,
			prepareAvailability: func(command string) (string, error) {
				command = strings.TrimSuffix(command, " acp")
				if strings.HasPrefix(command, "http://") || strings.HasPrefix(command, "https://") {
					return "", fmt.Errorf("availability of a remote OpenCode server requires a connection check")
				}
				return command, nil
			},
		},
		sdk.ProtocolPiRPC: {
			protocol:     sdk.ProtocolPiRPC,
			launch:       launchPiDriver,
			probeCatalog: probePiCatalog,
			listHistory: func(_ context.Context, req DriverHistory) ([]sdk.ImportableSession, error) {
				return listPiHistory(req, req.Limit)
			},
			validateOptions:      validatePiProviderOptions,
			resolveModelIdentity: newModelIdentityHook(splitAnyModelPrefix, anthropicDefaultModelProvider),
			resolveMetadataModel: piMetadataModel,
			supportsAvailability: true,
		},
		sdk.ProtocolOMPRPC: {
			protocol: sdk.ProtocolOMPRPC,
			launch: func(req DriverLaunch) (ManagedSession, error) {
				session, err := StartOMPSession(req.Config, req.Command, req.Args)
				if err != nil {
					return nil, err
				}
				return session, nil
			},
			probeCatalog: func(ctx context.Context, req DriverProbe) (ProviderCatalog, error) {
				return ProbeOMPCatalog(ctx, req.Launch), nil
			},
			listHistory: func(_ context.Context, req DriverHistory) ([]sdk.ImportableSession, error) {
				return listOMPHistory(req)
			},
			validateOptions:      validateOMPProviderOptions,
			featureKeys:          []string{"fast_mode"},
			resolveModelIdentity: newModelIdentityHook(splitAnyModelPrefix, selectionDefaultModelProvider),
			supportsAvailability: true,
			versionPrefix: func(req DriverVersion) []string {
				args := append([]string(nil), req.Args...)
				n := len(args)
				if n >= 2 && args[n-2] == "--mode" && (args[n-1] == "rpc" || args[n-1] == "rpc-ui") {
					return args[:n-2]
				}
				if n > 0 && (args[n-1] == "--mode=rpc" || args[n-1] == "--mode=rpc-ui") {
					return args[:n-1]
				}
				return args
			},
		},
		sdk.ProtocolMSP: {
			protocol: sdk.ProtocolMSP,
			launch: func(req DriverLaunch) (ManagedSession, error) {
				session, err := StartMuseSession(req.Config, req.Command, req.Args)
				if err != nil {
					return nil, err
				}
				return session, nil
			},
			probeCatalog: func(ctx context.Context, req DriverProbe) (ProviderCatalog, error) {
				return ProbeMuseCatalog(ctx, req.Launch), nil
			},
			listHistory:          listMuseHistory,
			validateOptions:      validateMuseProviderOptions,
			resolveModelIdentity: newModelIdentityHook(splitAnyModelPrefix, selectionDefaultModelProvider),
			supportsAvailability: true,
		},
		sdk.ProtocolACP: {
			protocol: sdk.ProtocolACP,
			launch: func(req DriverLaunch) (ManagedSession, error) {
				session, err := StartACPSession(req.Config, req.Spec, req.Command)
				if err != nil {
					return nil, err
				}
				return session, nil
			},
			probeCatalog: func(ctx context.Context, req DriverProbe) (ProviderCatalog, error) {
				return FetchACPProviderCatalog(ctx, req.Launch.Provider, req.Launch.ProviderConfig, req.Launch.Cwd)
			},
			listHistory:          listACPHistory,
			resolveModelIdentity: newModelIdentityHook(nil, selectionDefaultModelProvider),
			encodeImages:         imageBlocksForACP,
			supportsAvailability: true,
			versionPrefix: func(req DriverVersion) []string {
				return acpProviderVersionArgs(req.Spec, req.Args)
			},
		},
		sdk.ProtocolMockNative: {
			protocol: sdk.ProtocolMockNative,
			launch: func(req DriverLaunch) (ManagedSession, error) {
				return StartMockSession(MockLaunchOptions{
					Cwd:           req.Config.Cwd,
					Model:         req.Config.Model,
					ModeID:        req.Config.ModeID,
					ThinkingID:    req.Config.ThinkingOptionID,
					SessionID:     req.Config.SessionHandle,
					FeatureValues: req.Config.FeatureValues,
				}), nil
			},
			probeCatalog: func(context.Context, DriverProbe) (ProviderCatalog, error) {
				return ProviderCatalog{Models: MockModels(), ModelsProvided: true}, nil
			},
			resolveModelIdentity: newModelIdentityHook(nil, selectionDefaultModelProvider),
			resolveMetadataModel: mockMetadataModel,
		},
	}
}

func acpProviderVersionArgs(spec ProviderSpec, args []string) []string {
	return acpPresetVersionPrefix(spec.acpPreset, append([]string(nil), args...))
}
