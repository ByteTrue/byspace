package providers

import (
	"context"
	"fmt"
	"slices"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/providercommand"
)

type acpSelectFeature struct {
	ID          string
	Category    string
	Label       string
	Description string
	// CopilotAgent normalizes the blank value as the selectable default agent.
	CopilotAgent bool
}

// acpPresetAdapter centralizes the optional behavior of built-in ACP presets.
// A derived alias carries its base preset's adapter, never its public provider id.
type acpPresetAdapter struct {
	modeless                      bool
	delayedCommands               bool
	settleCommandsOnStart         bool
	antigravity                   bool
	reapplySavedSelectionOnResume bool
	allowDefaultMode              bool
	clearsModelWhenOptionEmpty    bool
	usesGooseConfig               bool
	perModelThinking              bool
	suffixModelSelection          bool
	restoreSavedSelection         bool
	emptyCatalogWithoutCwd        bool
	singleModelReadOnly           bool
	probesSelectedModel           bool
	tolerateModelRejection        bool
	hideAutoAccept                bool
	overridesNativeMode           bool
	emitsModeEventOnConfigUpdate  bool
	selectFeature                 *acpSelectFeature

	versionPrefix           func([]string) []string
	initialModel            func(requested, current string) string
	setInitialMode          func(context.Context, *ACPSession, string) error
	setMode                 func(context.Context, *ACPSession, string) error
	selectModel             func(context.Context, *ACPSession, string) (bool, error)
	qualifyModel            func(*ACPSession, string) string
	normalizeCatalog        func(*ACPSession)
	transformToolUpdate     func(*ACPSession, map[string]any) map[string]any
	decorateTool            func(*sdk.TimelineItem, map[string]any, map[string]any)
	commandKind             func(string) string
	rewriteCommands         func([]sdk.SlashCommand)
	handleRequest           func(*ACPSession, string, map[string]any) bool
	modesLocked             func(*ACPSession, []ModeDefinition) []ModeDefinition
	augmentCatalog          func(context.Context, *ACPSession, ProviderCatalog, string) ProviderCatalog
	setupClientCapabilities func(map[string]any)
	reportedModeLocked      func(*ACPSession, string) string
	adjustConfigModeLocked  func(*ACPSession, string) string
	supportsThinking        func(*ACPSession) bool
	validateThinking        func(*ACPSession, string) error
}

var acpPresetAdapters map[string]acpPresetAdapter

func init() {
	antigravity := acpPresetAdapter{
		antigravity:                   true,
		reapplySavedSelectionOnResume: true,
		perModelThinking:              true,
		suffixModelSelection:          true,
		restoreSavedSelection:         true,
		hideAutoAccept:                true,
		versionPrefix: func(args []string) []string {
			return providercommand.BeforeSubcommand(args, "acp", "--profile")
		},
		setInitialMode: func(ctx context.Context, s *ACPSession, modeID string) error {
			return s.setAgyInitialMode(ctx, modeID)
		},
		setMode: func(ctx context.Context, s *ACPSession, modeID string) error {
			return s.setAgyMode(ctx, modeID)
		},
		reportedModeLocked: func(s *ACPSession, modeID string) string {
			return s.agyReportedModeLocked(modeID)
		},
		adjustConfigModeLocked: func(s *ACPSession, modeID string) string {
			return s.agyReportedModeLocked(modeID)
		},
		modesLocked: func(_ *ACPSession, modes []ModeDefinition) []ModeDefinition {
			return agyModes(modes)
		},
		rewriteCommands: func(commands []sdk.SlashCommand) {
			for index := range commands {
				commands[index].Kind = agyCommandKind(commands[index].Name)
			}
		},
	}
	acpPresetAdapters = map[string]acpPresetAdapter{
		"copilot": {
			hideAutoAccept: true,
			versionPrefix: func(args []string) []string {
				if n := len(args); n > 0 && args[n-1] == "--acp" {
					return args[:n-1]
				}
				return args
			},
			selectFeature: &acpSelectFeature{
				ID: "agent", Category: "_agent", Label: "Agent", Description: "Use a Copilot custom agent profile",
				CopilotAgent: true,
			},
			initialModel: func(requested, current string) string { return copilotInitialModel(requested, current) },
			setMode: func(ctx context.Context, s *ACPSession, modeID string) error {
				return s.setCopilotMode(ctx, modeID)
			},
			normalizeCatalog: func(s *ACPSession) { s.normalizeCopilotCatalogLocked() },
			transformToolUpdate: func(s *ACPSession, update map[string]any) map[string]any {
				return s.transformCopilotToolUpdate(update)
			},
			reportedModeLocked:           func(_ *ACPSession, modeID string) string { return copilotModeID(modeID) },
			emitsModeEventOnConfigUpdate: true,
		},
		"cursor": {
			delayedCommands: true,
			hideAutoAccept:  true,
			selectFeature: &acpSelectFeature{
				ID: "fast", Category: "fast", Label: "Cursor Fast Mode", Description: "Select Cursor fast mode",
			},
			setupClientCapabilities: func(caps map[string]any) {
				caps["_meta"] = map[string]any{"parameterizedModelPicker": true}
			},
			augmentCatalog: func(ctx context.Context, s *ACPSession, catalog ProviderCatalog, defaultModelID string) ProviderCatalog {
				models, err := fetchCursorACPModels(ctx, s, defaultModelID)
				if err != nil {
					catalog.Error = cursorCatalogError(err).Error()
				} else if len(models) > 0 {
					catalog.Models = models
				} else {
					catalog.Error = "Cursor model catalog returned no models. Check that the Cursor CLI is installed and signed in."
				}
				return catalog
			},
		},
		"goose": {
			clearsModelWhenOptionEmpty: true,
			usesGooseConfig:            true,
			selectModel: func(ctx context.Context, s *ACPSession, modelID string) (bool, error) {
				return s.setGooseModel(ctx, modelID)
			},
			qualifyModel: func(s *ACPSession, model string) string { return s.gooseModelIDLocked(model) },
			augmentCatalog: func(ctx context.Context, s *ACPSession, catalog ProviderCatalog, _ string) ProviderCatalog {
				return s.gooseCatalog(ctx, catalog)
			},
		},
		"kimi": {
			perModelThinking:       true,
			singleModelReadOnly:    true,
			probesSelectedModel:    true,
			tolerateModelRejection: true,
		},
		"fx": {
			modeless: true,
			decorateTool: func(item *sdk.TimelineItem, _, _ map[string]any) {
				decorateFXTool(item)
			},
		},
		"hermes": {
			modeless:                      true,
			hideAutoAccept:                true,
			reapplySavedSelectionOnResume: true,
			allowDefaultMode:              true,
			overridesNativeMode:           true,
			normalizeCatalog:              func(s *ACPSession) { s.normalizeHermesModeLocked() },
			adjustConfigModeLocked: func(s *ACPSession, modeID string) string {
				if s.hermesFullAccess && modeID == "ask" {
					return hermesFullAccessMode
				}
				return modeID
			},
			setMode: func(ctx context.Context, s *ACPSession, modeID string) error {
				return s.setHermesMode(ctx, modeID)
			},
			decorateTool: func(item *sdk.TimelineItem, previous, _ map[string]any) {
				decorateHermesTool(item, previous)
			},
			reportedModeLocked: func(s *ACPSession, modeID string) string {
				s.modeID = modeID
				s.normalizeHermesModeLocked()
				return s.modeID
			},
			modesLocked: func(s *ACPSession, _ []ModeDefinition) []ModeDefinition {
				return s.hermesModesLocked()
			},
		},
		"hoplite": {
			modeless:               true,
			emptyCatalogWithoutCwd: true,
			handleRequest:          (*ACPSession).handleHopliteRunPhase,
			versionPrefix: func(args []string) []string {
				return providercommand.BeforeSubcommand(args, "acp", "--profile")
			},
		},
		"mistral-vibe": {
			modeless:              true,
			delayedCommands:       true,
			settleCommandsOnStart: true,
			commandKind: func(name string) string {
				if !vibeCommands[name] {
					return "skill"
				}
				return "command"
			},
			decorateTool: func(item *sdk.TimelineItem, previous, update map[string]any) {
				decorateVibeTool(item, previous, update)
			},
			modesLocked: func(_ *ACPSession, modes []ModeDefinition) []ModeDefinition {
				decorateVibeModes(modes)
				return modes
			},
			supportsThinking: func(s *ACPSession) bool { return len(s.vibeThinkingLocked()) > 0 },
			validateThinking: func(s *ACPSession, level string) error {
				s.mu.Lock()
				available := s.vibeSupportsThinkingLocked(level)
				s.mu.Unlock()
				if !available {
					return fmt.Errorf("Vibe thinking level %q is not available for the selected model", level)
				}
				return nil
			},
		},
		"kiro":        {delayedCommands: true},
		"trae":        {delayedCommands: true},
		"traecli":     {delayedCommands: true},
		"agy":         antigravity,
		"antigravity": antigravity,
	}
}

func acpPresetFor(name string) acpPresetAdapter {
	if preset, ok := acpPresetAdapters[name]; ok {
		return preset
	}
	return acpPresetAdapter{}
}

func (s *ACPSession) presetAdapter() acpPresetAdapter {
	return acpPresetFor(s.preset)
}

func (s *ACPSession) normalizePresetCatalogLocked() {
	if normalize := s.presetAdapter().normalizeCatalog; normalize != nil {
		normalize(s)
	}
}

func (s *ACPSession) publicModelIDLocked(model string) string {
	if qualify := s.presetAdapter().qualifyModel; qualify != nil {
		return qualify(s, model)
	}
	return model
}

func (s *ACPSession) presetReportedModeLocked(modeID string) string {
	if reported := s.presetAdapter().reportedModeLocked; reported != nil {
		return reported(s, modeID)
	}
	return modeID
}

func (s *ACPSession) presetConfigModeLocked(modeID string) string {
	if adjust := s.presetAdapter().adjustConfigModeLocked; adjust != nil {
		return adjust(s, modeID)
	}
	return modeID
}

func (s *ACPSession) presetToolUpdate(update map[string]any) map[string]any {
	if transform := s.presetAdapter().transformToolUpdate; transform != nil {
		return transform(s, update)
	}
	return update
}

func (s *ACPSession) executePresetRequest(method string, params map[string]any) bool {
	if handle := s.presetAdapter().handleRequest; handle != nil {
		return handle(s, method, params)
	}
	return false
}

func (s *ACPSession) applyPresetToolDecoration(item *sdk.TimelineItem, previous, update map[string]any) {
	if decorate := s.presetAdapter().decorateTool; decorate != nil {
		decorate(item, previous, update)
	}
}

func (s *ACPSession) presetModesLocked(modes []ModeDefinition) []ModeDefinition {
	if modesFor := s.presetAdapter().modesLocked; modesFor != nil {
		return modesFor(s, modes)
	}
	return modes
}

func acpPresetCommandKind(provider, name string) string {
	if kind := acpPresetFor(provider).commandKind; kind != nil {
		return kind(name)
	}
	return "command"
}

func acpPresetPerModelThinking(provider string) bool {
	return acpPresetFor(provider).perModelThinking
}

func acpPresetSupportsAutoAccept(provider string) bool {
	return !acpPresetFor(provider).hideAutoAccept
}

func acpPresetSelectFeature(provider string) *acpSelectFeature {
	feature := acpPresetFor(provider).selectFeature
	if feature == nil {
		return nil
	}
	cloned := *feature
	return &cloned
}

func acpPresetIsModeless(name string) bool { return acpPresetFor(name).modeless }

func acpPresetIsAntigravity(name string) bool { return acpPresetFor(name).antigravity }

func acpPresetVersionPrefix(provider string, args []string) []string {
	if prefix := acpPresetFor(provider).versionPrefix; prefix != nil {
		return prefix(slices.Clone(args))
	}
	return args
}
