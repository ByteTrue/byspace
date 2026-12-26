import { useCallback, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";
import type { AgentProvider } from "@/protocol/agent-types";
import type { AgentProfile } from "@/protocol/messages";
import type { AgentProfilePicker } from "@/agent-profiles/internal/use-agent-profile-picker";
import type { AgentProfileSeed } from "@/agent-profiles/internal/profile-form-model";
import { Button } from "@/ui/button";
import {
  AdaptiveModalSheet,
  type SheetHeader,
  type SheetKeyboard,
} from "@/widgets/adaptive-modal-sheet";
import type { ComboboxProps } from "@/widgets/combobox";
import { ComboboxTrigger } from "@/widgets/combobox-trigger";
import { ModelProviderGlyph, useSelectedModelLabels } from "@/provider-selection/model-browser";
import {
  DesktopModelPicker,
  type ModelPickerActions,
} from "@/provider-selection/model-browser-panes";
import {
  MobileModelPageView,
  SheetSearchDock,
  useMobileModelPage,
} from "@/provider-selection/mobile-model-page";
import { useIsCompactFormFactor } from "@/constants/layout";
import type { ProviderSelectorProvider } from "@/provider-selection/provider-selection";
import { ICON_SIZE } from "@/styles/theme";

const SHEET_SNAP_POINTS = ["80%", "90%"];
const ESCAPE_KEYS = ["Escape"] as const;

export interface CombinedModelSelectorProps {
  providers: ProviderSelectorProvider[];
  selectedProvider: string;
  selectedModel: string;
  onSelect: (provider: AgentProvider, modelId: string) => void;
  isLoading: boolean;
  profiles?: AgentProfilePicker | null;
  onApplyProfile?: (profileId: string) => void;
  onEditProfiles?: () => void;
  onCreateProfile?: (seed: AgentProfileSeed) => Promise<AgentProfile | null> | void;
  onEditProfile?: (profileId: string) => void;
  renderTrigger?: (input: {
    selectedModelLabel: string;
    onPress: () => void;
    disabled: boolean;
    isOpen: boolean;
    hovered: boolean;
    pressed: boolean;
  }) => ReactNode;
  onOpen?: () => void;
  onClose?: () => void;
  onRetryProvider?: (provider: AgentProvider) => void;
  isRetryingProvider?: boolean;
  disabled?: boolean;
  serverId?: string | null;
  desktopPlacement?: ComboboxProps["desktopPlacement"];
  desktopMinWidth?: number;
  /** A caller-drawn trigger fills its container as a form field instead of a toolbar chip. */
  triggerFill?: boolean;
  toolbar?: {
    glyphSize?: number;
    showCaret: boolean;
    tooltip?: ReactNode;
  };
}

export function CombinedModelSelector(props: CombinedModelSelectorProps) {
  const isCompact = useIsCompactFormFactor();
  return isCompact ? (
    <CompactCombinedModelSelector {...props} />
  ) : (
    <DesktopCombinedModelSelector {...props} />
  );
}

function DesktopCombinedModelSelector({
  providers,
  selectedProvider,
  selectedModel,
  onSelect,
  isLoading,
  profiles = null,
  onApplyProfile,
  onEditProfiles,
  onCreateProfile,
  onEditProfile,
  renderTrigger,
  onOpen,
  onClose,
  onRetryProvider,
  isRetryingProvider = false,
  disabled = false,
  serverId = null,
  desktopPlacement,
  triggerFill = false,
  toolbar,
}: CombinedModelSelectorProps) {
  const anchorRef = useRef<HTMLButtonElement | null>(null);
  const [isOpen, setIsOpen] = useState(false);
  const labels = useSelectedModelLabels({ providers, selectedProvider, selectedModel, isLoading });

  const handleOpenChange = useCallback(
    (open: boolean) => {
      setIsOpen(open);
      if (open) onOpen?.();
      else onClose?.();
    },
    [onClose, onOpen],
  );
  const handleTriggerPress = useCallback(() => {
    handleOpenChange(!isOpen);
  }, [handleOpenChange, isOpen]);
  const actions = useModelSelectorActions({
    onOpenChange: handleOpenChange,
    onSelect,
    onApplyProfile,
    onEditProfiles,
    onCreateProfile,
    onEditProfile,
  });

  return (
    <>
      <ModelSelectorTrigger
        anchorRef={anchorRef}
        isOpen={isOpen}
        disabled={disabled}
        onPress={handleTriggerPress}
        labels={labels}
        selectedProvider={selectedProvider}
        serverId={serverId}
        renderTrigger={renderTrigger}
        triggerFill={triggerFill}
        toolbar={toolbar}
      />
      <DesktopModelPicker
        open={isOpen}
        onOpenChange={handleOpenChange}
        anchorRef={anchorRef}
        desktopPlacement={desktopPlacement}
        providers={providers}
        selectedProvider={selectedProvider}
        selectedModel={selectedModel}
        profiles={profiles}
        serverId={serverId}
        onSelect={actions.handleSelect}
        onApplyProfile={actions.handleApplyProfile}
        onEditProfiles={onEditProfiles ? actions.handleEditProfiles : undefined}
        onCreateProfile={onCreateProfile ? actions.handleCreateProfile : undefined}
        onEditProfile={onEditProfile ? actions.handleEditProfile : undefined}
        onRetryProvider={onRetryProvider}
        isRetryingProvider={isRetryingProvider}
      />
    </>
  );
}

function CompactCombinedModelSelector({
  providers,
  selectedProvider,
  selectedModel,
  onSelect,
  isLoading,
  profiles = null,
  onApplyProfile,
  onEditProfiles,
  onCreateProfile,
  onEditProfile,
  renderTrigger,
  onOpen,
  onClose,
  onRetryProvider,
  isRetryingProvider = false,
  disabled = false,
  serverId = null,
  triggerFill = false,
  toolbar,
}: CombinedModelSelectorProps) {
  const { t } = useTranslation();
  const anchorRef = useRef<HTMLButtonElement | null>(null);
  const [isOpen, setIsOpen] = useState(false);
  const labels = useSelectedModelLabels({ providers, selectedProvider, selectedModel, isLoading });
  const page = useMobileModelPage({
    providers,
    profiles: profiles?.rows ?? null,
    canCreateProfile: Boolean(onEditProfiles),
    selectedProvider,
    selectedModel,
  });
  const { reset, clearQuery } = page;

  const handleOpenChange = useCallback(
    (open: boolean) => {
      setIsOpen(open);
      if (open) {
        reset();
        onOpen?.();
        return;
      }
      onClose?.();
    },
    [onClose, onOpen, reset],
  );
  const handleClose = useCallback(() => handleOpenChange(false), [handleOpenChange]);
  const handleTriggerPress = useCallback(() => {
    handleOpenChange(!isOpen);
  }, [handleOpenChange, isOpen]);

  const actions = useModelSelectorActions({
    onOpenChange: handleOpenChange,
    onSelect,
    onApplyProfile,
    onEditProfiles,
    onCreateProfile,
    onEditProfile,
  });
  const pickerActions = useMemo<ModelPickerActions>(
    () => ({
      onSelect: actions.handleSelect,
      onApplyProfile: actions.handleApplyProfile,
      onEditProfiles: onEditProfiles ? actions.handleEditProfiles : undefined,
      onCreateProfile: onCreateProfile ? actions.handleCreateProfile : undefined,
      onEditProfile: onEditProfile ? actions.handleEditProfile : undefined,
      onRetryProvider,
      isRetryingProvider,
    }),
    [actions, isRetryingProvider, onCreateProfile, onEditProfile, onEditProfiles, onRetryProvider],
  );

  const query = page.query;
  const keyboard = useMemo<SheetKeyboard>(
    () => ({
      keys: ESCAPE_KEYS,
      onKeyDown: (event) => {
        if (event.key !== "Escape" || query.trim().length === 0) return false;
        clearQuery();
        return true;
      },
    }),
    [clearQuery, query],
  );
  const header = useMemo<SheetHeader>(() => ({ title: t("modelSelector.selectModel") }), [t]);
  const footer = useMemo(() => {
    let placeholder = t("modelSelector.searchPlaceholder");
    if (profiles && profiles.rows.length > 0) {
      placeholder = t("modelSelector.searchModelsAndProfilesPlaceholder");
    } else if (providers.length > 1) {
      placeholder = t("modelSelector.searchAllPlaceholder");
    }
    return (
      <SheetSearchDock
        query={page.query}
        searchKey={page.searchKey}
        onChangeText={page.setQuery}
        placeholder={placeholder}
        testID="model-search-all-input"
      />
    );
  }, [page.query, page.searchKey, page.setQuery, profiles, providers.length, t]);

  return (
    <>
      <ModelSelectorTrigger
        anchorRef={anchorRef}
        isOpen={isOpen}
        disabled={disabled}
        onPress={handleTriggerPress}
        labels={labels}
        selectedProvider={selectedProvider}
        serverId={serverId}
        renderTrigger={renderTrigger}
        triggerFill={triggerFill}
        toolbar={toolbar}
      />
      <AdaptiveModalSheet
        header={header}
        visible={isOpen}
        onClose={handleClose}
        snapPoints={SHEET_SNAP_POINTS}
        scrollable={false}
        footer={footer}
        keyboard={keyboard}
        contentClassName="gap-0 px-0 py-0"
        testID="model-selector-sheet"
      >
        <MobileModelPageView
          page={page}
          selectedProvider={selectedProvider}
          selectedModel={selectedModel}
          serverId={serverId}
          profiles={profiles?.rows ?? null}
          actions={pickerActions}
        />
      </AdaptiveModalSheet>
    </>
  );
}

function useModelSelectorActions({
  onOpenChange,
  onSelect,
  onApplyProfile,
  onEditProfiles,
  onCreateProfile,
  onEditProfile,
}: Pick<
  CombinedModelSelectorProps,
  "onSelect" | "onApplyProfile" | "onEditProfiles" | "onCreateProfile" | "onEditProfile"
> & { onOpenChange: (open: boolean) => void }) {
  const handleSelect = useCallback(
    (provider: string, modelId: string) => {
      onSelect(provider, modelId);
      onOpenChange(false);
    },
    [onOpenChange, onSelect],
  );
  const handleApplyProfile = useCallback(
    (profileId: string) => {
      onApplyProfile?.(profileId);
      onOpenChange(false);
    },
    [onApplyProfile, onOpenChange],
  );
  const handleEditProfiles = useCallback(() => {
    onOpenChange(false);
    onEditProfiles?.();
  }, [onEditProfiles, onOpenChange]);
  const handleCreateProfile = useCallback(
    (seed: AgentProfileSeed) => {
      if (seed.modelId) {
        onSelect(seed.provider, seed.modelId);
      }
      onOpenChange(false);
      void onCreateProfile?.(seed);
    },
    [onCreateProfile, onOpenChange, onSelect],
  );
  const handleEditProfile = useCallback(
    (profileId: string) => {
      onOpenChange(false);
      onEditProfile?.(profileId);
    },
    [onEditProfile, onOpenChange],
  );
  return {
    handleSelect,
    handleApplyProfile,
    handleEditProfiles,
    handleCreateProfile,
    handleEditProfile,
  };
}

function ModelSelectorTrigger({
  anchorRef,
  isOpen,
  disabled,
  onPress,
  labels,
  selectedProvider,
  serverId,
  renderTrigger,
  triggerFill,
  toolbar,
}: {
  anchorRef: RefObject<HTMLButtonElement | null>;
  isOpen: boolean;
  disabled: boolean;
  onPress: () => void;
  labels: { selectedModelLabel: string; triggerLabel: string };
  selectedProvider: string;
  serverId: string | null;
  renderTrigger: CombinedModelSelectorProps["renderTrigger"];
  triggerFill: boolean;
  toolbar: CombinedModelSelectorProps["toolbar"];
}) {
  const { t } = useTranslation();
  const [hovered, setHovered] = useState(false);
  const [pressed, setPressed] = useState(false);
  const accessibilityLabel = t("modelSelector.selectedModel", {
    model: labels.selectedModelLabel,
  });
  const handleMouseEnter = useCallback(() => setHovered(true), []);
  const handleMouseLeave = useCallback(() => {
    setHovered(false);
    setPressed(false);
  }, []);
  const handleMouseDown = useCallback(() => setPressed(true), []);
  const handleMouseUp = useCallback(() => setPressed(false), []);

  if (renderTrigger) {
    return (
      <Button
        ref={anchorRef}
        type="button"
        variant="outline"
        disabled={disabled}
        onClick={onPress}
        onMouseEnter={handleMouseEnter}
        onMouseLeave={handleMouseLeave}
        onMouseDown={handleMouseDown}
        onMouseUp={handleMouseUp}
        aria-label={accessibilityLabel}
        aria-expanded={isOpen}
        data-testid="combined-model-selector"
        className={cn("min-w-0 justify-start font-normal", triggerFill ? "w-full" : "shrink")}
      >
        {renderTrigger({
          selectedModelLabel: labels.triggerLabel,
          onPress,
          disabled,
          isOpen,
          hovered,
          pressed,
        })}
      </Button>
    );
  }
  return (
    <ComboboxTrigger
      ref={anchorRef}
      disabled={disabled}
      onPress={onPress}
      accessibilityLabel={accessibilityLabel}
      aria-expanded={isOpen}
      testID="combined-model-selector"
      chevron={toolbar?.showCaret === false ? null : undefined}
      className="shrink"
    >
      {selectedProvider.trim().length > 0 ? (
        <span className={cn("flex shrink-0", toolbar?.glyphSize === 20 ? "size-5" : "size-4")}>
          <ModelProviderGlyph
            provider={selectedProvider}
            serverId={serverId}
            size={toolbar?.glyphSize ?? ICON_SIZE.md}
          />
        </span>
      ) : null}
      <span className="min-w-0 shrink truncate text-sm text-muted-foreground">
        {labels.triggerLabel}
      </span>
    </ComboboxTrigger>
  );
}
