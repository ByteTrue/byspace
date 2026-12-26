import { useCallback, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Bot } from "lucide-react";
import type { AgentProvider } from "@/protocol/agent-types";
import type { AgentProfile } from "@/protocol/messages";
import type { AgentProfilePicker } from "@/agent-profiles/internal/use-agent-profile-picker";
import type { AgentProfileSeed } from "@/agent-profiles/internal/profile-form-model";
import { SettingsCard, SettingsDetailRow } from "@/components/settings";
import { ComposerToolbarGlyph } from "@/composer/agent-controls/glyph";
import {
  AGENT_SHEET_HOME,
  resolveAgentSheetEscape,
  type AgentSheetPage,
} from "@/composer/agent-controls/model-sheet-flow";
import { ModelProviderGlyph, useSelectedModelLabels } from "@/provider-selection/model-browser";
import type { ModelPickerActions } from "@/provider-selection/model-browser-panes";
import {
  CollapsibleProfilesCard,
  MobileModelPageView,
  SheetSearchDock,
  useMobileModelPage,
} from "@/provider-selection/mobile-model-page";
import type { ProviderSelectorProvider } from "@/provider-selection/provider-selection";
import { shortModelLabel } from "@/composer/agent-controls/utils";
import { ICON_SIZE } from "@/styles/theme";
import {
  AdaptiveModalSheet,
  type SheetHeader,
  type SheetKeyboard,
} from "@/widgets/adaptive-modal-sheet";
import { ComboboxTrigger } from "@/widgets/combobox-trigger";
import { getProviderIcon } from "@/widgets/provider-icons";

const SHEET_SNAP_POINTS = ["80%", "90%"];
const ESCAPE_KEYS = ["Escape"] as const;

interface CompactModelSheetProps {
  providers: ProviderSelectorProvider[];
  selectedProvider: string;
  selectedModel: string;
  thinkingLabel: string | null;
  onSelect: (provider: string, modelId: string) => void;
  isLoading: boolean;
  profiles?: AgentProfilePicker | null;
  onApplyProfile?: (profileId: string) => void;
  onEditProfiles?: () => void;
  onCreateProfile?: (seed: AgentProfileSeed) => Promise<AgentProfile | null> | void;
  onEditProfile?: (profileId: string) => void;
  onOpen?: () => void;
  onClose?: () => void;
  onRetryProvider?: (provider: AgentProvider) => void;
  isRetryingProvider?: boolean;
  disabled?: boolean;
  serverId?: string | null;
  glyphSize: number;
  canSwitchProvider: boolean;
  children: ReactNode;
}

function blurActiveElement() {
  if (typeof document !== "undefined" && document.activeElement instanceof HTMLElement) {
    document.activeElement.blur();
  }
}

export function CompactModelSheet({
  providers,
  selectedProvider,
  selectedModel,
  thinkingLabel,
  onSelect,
  isLoading,
  profiles = null,
  onApplyProfile,
  onEditProfiles,
  onCreateProfile,
  onEditProfile,
  onOpen,
  onClose,
  onRetryProvider,
  isRetryingProvider = false,
  disabled = false,
  serverId = null,
  glyphSize,
  canSwitchProvider,
  children,
}: CompactModelSheetProps) {
  const { t } = useTranslation();
  const [isOpen, setIsOpen] = useState(false);
  const [page, setPage] = useState<AgentSheetPage>(AGENT_SHEET_HOME);
  const [profilesExpanded, setProfilesExpanded] = useState(false);

  const availableProviders = useMemo(() => {
    if (canSwitchProvider) return providers;
    const fixedProvider =
      providers.find((entry) => entry.id === selectedProvider) ?? providers[0] ?? null;
    return fixedProvider ? [fixedProvider] : [];
  }, [canSwitchProvider, providers, selectedProvider]);

  const labels = useSelectedModelLabels({
    providers: availableProviders,
    selectedProvider,
    selectedModel,
    isLoading,
  });

  const modelPage = useMobileModelPage({
    providers: availableProviders,
    profiles: profiles?.rows ?? null,
    canCreateProfile: Boolean(onEditProfiles),
    showProfilesSection: false,
    selectedProvider,
    selectedModel,
  });
  const { reset: resetModelPage, clearQuery } = modelPage;

  const ProviderIcon =
    selectedProvider.trim().length > 0 ? getProviderIcon(selectedProvider, serverId) : null;
  const modelLeadingIcon = useMemo(
    () =>
      selectedProvider.trim().length > 0 ? (
        <ModelProviderGlyph provider={selectedProvider} serverId={serverId} size={ICON_SIZE.sm} />
      ) : (
        <Bot size={ICON_SIZE.sm} className="text-muted-foreground" />
      ),
    [selectedProvider, serverId],
  );

  const open = useCallback(() => {
    blurActiveElement();
    setPage(AGENT_SHEET_HOME);
    setProfilesExpanded(false);
    resetModelPage();
    setIsOpen(true);
    onOpen?.();
  }, [onOpen, resetModelPage]);

  const close = useCallback(() => {
    setPage(AGENT_SHEET_HOME);
    setProfilesExpanded(false);
    setIsOpen(false);
    onClose?.();
  }, [onClose]);

  const toggle = useCallback(() => {
    if (isOpen) close();
    else open();
  }, [close, isOpen, open]);

  const goHome = useCallback(() => {
    blurActiveElement();
    setPage(AGENT_SHEET_HOME);
  }, []);

  const openModelPage = useCallback(() => {
    blurActiveElement();
    resetModelPage();
    setPage({ kind: "model" });
  }, [resetModelPage]);

  const toggleProfiles = useCallback(() => {
    setProfilesExpanded((current) => !current);
  }, []);

  const handleModelSelect = useCallback(
    (provider: string, modelId: string) => {
      onSelect(provider, modelId);
      setPage(AGENT_SHEET_HOME);
    },
    [onSelect],
  );
  const handleApplyProfile = useCallback(
    (profileId: string) => {
      onApplyProfile?.(profileId);
      close();
    },
    [close, onApplyProfile],
  );
  const handleEditProfiles = useCallback(() => {
    close();
    onEditProfiles?.();
  }, [close, onEditProfiles]);
  const handleCreateProfile = useCallback(
    (seed: AgentProfileSeed) => {
      if (seed.modelId) {
        onSelect(seed.provider, seed.modelId);
      }
      setPage(AGENT_SHEET_HOME);
      void onCreateProfile?.(seed);
    },
    [onCreateProfile, onSelect],
  );
  const handleEditProfile = useCallback(
    (profileId: string) => {
      close();
      onEditProfile?.(profileId);
    },
    [close, onEditProfile],
  );

  const pickerActions = useMemo<ModelPickerActions>(
    () => ({
      onSelect: handleModelSelect,
      onApplyProfile: handleApplyProfile,
      onEditProfiles: onEditProfiles ? handleEditProfiles : undefined,
      onCreateProfile: onCreateProfile ? handleCreateProfile : undefined,
      onEditProfile: onEditProfile ? handleEditProfile : undefined,
      onRetryProvider,
      isRetryingProvider,
    }),
    [
      handleApplyProfile,
      handleCreateProfile,
      handleEditProfile,
      handleEditProfiles,
      handleModelSelect,
      isRetryingProvider,
      onCreateProfile,
      onEditProfile,
      onEditProfiles,
      onRetryProvider,
    ],
  );

  const query = modelPage.query;
  const keyboard = useMemo<SheetKeyboard>(
    () => ({
      keys: ESCAPE_KEYS,
      onKeyDown: (event) => {
        if (event.key !== "Escape") return false;
        const outcome = resolveAgentSheetEscape({ page, query });
        if (outcome === "clearQuery") {
          clearQuery();
          return true;
        }
        if (outcome === "home") {
          goHome();
          return true;
        }
        return false;
      },
    }),
    [clearQuery, goHome, page, query],
  );

  const header = useMemo<SheetHeader>(() => {
    if (page.kind === "model") {
      return {
        title: t("modelSelector.selectModel"),
        back: {
          accessibilityLabel: t("modelSelector.backToProviders"),
          onPress: goHome,
          testID: "model-browser-back",
        },
      };
    }
    return { title: t("agentControls.settings.title") };
  }, [goHome, page.kind, t]);

  const footer = useMemo(() => {
    if (page.kind !== "model") return undefined;
    let placeholder = t("modelSelector.searchPlaceholder");
    if (profiles && profiles.rows.length > 0) {
      placeholder = t("modelSelector.searchModelsAndProfilesPlaceholder");
    } else if (availableProviders.length > 1) {
      placeholder = t("modelSelector.searchAllPlaceholder");
    }
    return (
      <SheetSearchDock
        query={modelPage.query}
        searchKey={modelPage.searchKey}
        onChangeText={modelPage.setQuery}
        placeholder={placeholder}
        testID="model-search-all-input"
      />
    );
  }, [
    availableProviders.length,
    modelPage.query,
    modelPage.searchKey,
    modelPage.setQuery,
    page.kind,
    profiles,
    t,
  ]);

  return (
    <>
      <ComboboxTrigger
        disabled={disabled}
        onPress={toggle}
        accessibilityLabel={t("modelSelector.selectedModel", {
          model: labels.selectedModelLabel,
        })}
        aria-expanded={isOpen}
        testID="combined-model-selector"
        chevron={null}
        className="shrink"
      >
        {ProviderIcon ? (
          <ComposerToolbarGlyph size={glyphSize}>
            <span className="flex text-muted-foreground">
              <ProviderIcon size={glyphSize} color="currentColor" />
            </span>
          </ComposerToolbarGlyph>
        ) : null}
        <span className="flex min-w-0 shrink items-center gap-1 text-sm">
          <span className="min-w-0 shrink truncate text-muted-foreground">
            {shortModelLabel(labels.triggerLabel)}
          </span>
          {thinkingLabel ? (
            <span className="shrink-0 text-muted-foreground">{thinkingLabel}</span>
          ) : null}
        </span>
      </ComboboxTrigger>

      <AdaptiveModalSheet
        header={header}
        visible={isOpen}
        onClose={close}
        snapPoints={SHEET_SNAP_POINTS}
        scrollable={false}
        footer={footer}
        keyboard={keyboard}
        contentClassName="gap-0 p-0"
        testID="agent-controls-model-sheet"
      >
        {page.kind === "model" ? (
          <MobileModelPageView
            page={modelPage}
            selectedProvider={selectedProvider}
            selectedModel={selectedModel}
            serverId={serverId}
            profiles={profiles?.rows ?? null}
            actions={pickerActions}
          />
        ) : (
          <div
            className="min-h-0 flex-1 overflow-y-auto px-4 pt-2 pb-4"
            data-testid="agent-controls-settings-list"
          >
            <div className="flex flex-col gap-3">
              {profiles ? (
                <CollapsibleProfilesCard
                  profiles={profiles.rows}
                  expanded={profilesExpanded}
                  onToggle={toggleProfiles}
                  serverId={serverId}
                  onApplyProfile={handleApplyProfile}
                  onEditProfiles={onEditProfiles ? handleEditProfiles : undefined}
                />
              ) : null}
              <SettingsCard>
                <SettingsDetailRow
                  leading={modelLeadingIcon}
                  label={t("modelSelector.model")}
                  value={labels.selectedModelLabel}
                  onPress={openModelPage}
                  disabled={disabled}
                  testID="agent-controls-model"
                />
              </SettingsCard>
              <div className="flex flex-col gap-1">{children}</div>
            </div>
          </div>
        )}
      </AdaptiveModalSheet>
    </>
  );
}
