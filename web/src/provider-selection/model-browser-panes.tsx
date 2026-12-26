import {
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
} from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { useTranslation } from "react-i18next";
import { AlertTriangle, ChevronDown, ChevronRight, Layers, Pencil, Plus } from "lucide-react";
import type { AgentProvider } from "@/protocol/agent-types";
import { AgentProfileGlyph } from "@/agent-profiles/internal/agent-profile-glyph";
import type { AgentProfile } from "@/protocol/messages";
import type {
  AgentProfilePicker,
  AgentProfilePickerRow,
} from "@/agent-profiles/internal/use-agent-profile-picker";
import type { AgentProfileSeed } from "@/agent-profiles/internal/profile-form-model";
import { SheetSearchField, type SheetHeaderSearch } from "@/widgets/adaptive-modal-sheet";
import { Combobox, type ComboboxDesktopPlacement, type ComboboxOption } from "@/widgets/combobox";
import { focusedModelBrowserControlOwnsEnter } from "@/provider-selection/model-browser-focus";
import {
  createModelPickerState,
  projectModelPicker,
  reduceModelPicker,
  resolveModelPickerHeight,
  resolveModelPickerKey,
  resolveModelPickerLayout,
  type ModelPickerAction,
  type ModelPickerInput,
  type ModelPickerListItem,
  type ModelPickerPane,
  type ModelPickerProjection,
  type ModelPickerRailItem,
} from "@/provider-selection/model-browser-panes-view";
import { groupProfilesByProviderModel } from "@/provider-selection/model-browser-view";
import {
  ModelBrowserLoadingState,
  ModelBrowserRow,
  ModelBrowserSectionHeading,
  ModelProviderGlyph,
  ModelRow,
  ModelSearchNoMatches,
  ProviderErrorEmptyState,
} from "@/provider-selection/model-browser";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { useCurrentOverlayLayer } from "@/lib/overlay-root";
import type { ModelFoldKind } from "@/provider-selection/model-curation";
import type { ProviderSelectorProvider } from "@/provider-selection/provider-selection";
import { useProviderSettingsStore } from "@/settings/provider-settings-store";
import { ICON_SIZE } from "@/styles/theme";

const TWO_PANE_WIDTH = 560;
const SINGLE_PANE_WIDTH = 360;
const NO_OPTIONS: ComboboxOption[] = [];

function noop() {}

export interface ModelPickerActions {
  onSelect: (provider: string, modelId: string) => void;
  onApplyProfile?: (profileId: string) => void;
  onEditProfiles?: () => void;
  onCreateProfile?: (seed: AgentProfileSeed) => Promise<AgentProfile | null> | void;
  onEditProfile?: (profileId: string) => void;
  onRetryProvider?: (provider: AgentProvider) => void;
  isRetryingProvider: boolean;
}

export interface DesktopModelPickerProps extends ModelPickerActions {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  anchorRef: RefObject<HTMLElement | null>;
  desktopPlacement?: ComboboxDesktopPlacement;
  providers: ProviderSelectorProvider[];
  selectedProvider: string;
  selectedModel: string;
  profiles: AgentProfilePicker | null;
  serverId: string | null;
}

/**
 * The model picker on wide layouts: a rail of Profiles and providers beside the open entry's
 * models, or one list when there is a single provider and no profiles. The popover keeps one size
 * for as long as it is open.
 */
export function DesktopModelPicker({
  open,
  onOpenChange,
  anchorRef,
  desktopPlacement,
  providers,
  selectedProvider,
  selectedModel,
  profiles,
  serverId,
  ...actions
}: DesktopModelPickerProps) {
  const input = useMemo<ModelPickerInput<AgentProfilePickerRow>>(
    () => ({
      providers,
      profiles: profiles?.rows ?? null,
      canCreateProfile: Boolean(actions.onEditProfiles),
      selectedProvider,
      selectedModel,
    }),
    [actions.onEditProfiles, profiles, providers, selectedModel, selectedProvider],
  );
  const layout = resolveModelPickerLayout(input);
  const height = useMemo(() => resolveModelPickerHeight(input), [input]);

  return (
    <Combobox
      options={NO_OPTIONS}
      value=""
      onSelect={noop}
      open={open}
      onOpenChange={onOpenChange}
      anchorRef={anchorRef}
      desktopPlacement={desktopPlacement}
      desktopMinWidth={layout === "twoPane" ? TWO_PANE_WIDTH : SINGLE_PANE_WIDTH}
      desktopLockWidth
      desktopFixedHeight={height}
      desktopChildrenScrollEnabled={false}
    >
      <ModelPickerBody input={input} serverId={serverId} {...actions} />
    </Combobox>
  );
}

/** Mounted only while the popover is open, so every open starts from the current selection. */
function ModelPickerBody({
  input,
  serverId,
  ...actions
}: ModelPickerActions & {
  input: ModelPickerInput<AgentProfilePickerRow>;
  serverId: string | null;
}) {
  const { t } = useTranslation();
  const { onSelect, onApplyProfile, onEditProfiles, onCreateProfile, onEditProfile } = actions;
  const { onRetryProvider, isRetryingProvider } = actions;
  const stableActions = useMemo<ModelPickerActions>(
    () => ({
      onSelect,
      onApplyProfile,
      onEditProfiles,
      onCreateProfile,
      onEditProfile,
      onRetryProvider,
      isRetryingProvider,
    }),
    [
      isRetryingProvider,
      onApplyProfile,
      onCreateProfile,
      onEditProfile,
      onEditProfiles,
      onRetryProvider,
      onSelect,
    ],
  );
  const [state, setState] = useState(() => createModelPickerState(input));
  const [searchResetKey, bumpSearchResetKey] = useReducer((key: number) => key + 1, 0);
  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const projection = useMemo(() => projectModelPicker(input, state), [input, state]);

  const focusSearch = useCallback(() => {
    searchInputRef.current?.focus();
  }, []);
  const dispatch = useCallback((action: ModelPickerAction) => {
    setState((current) => reduceModelPicker(current, action));
  }, []);

  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      const result = resolveModelPickerKey(input, state, {
        event: {
          key: event.key,
          shiftKey: event.shiftKey,
          metaKey: event.metaKey,
          ctrlKey: event.ctrlKey,
          altKey: event.altKey,
        },
        focusedControlOwnsEnter: focusedModelBrowserControlOwnsEnter(),
      });
      if (!result) return;
      event.preventDefault();
      event.stopPropagation();
      switch (result.kind) {
        case "state":
          if (result.state.query !== state.query) bumpSearchResetKey();
          setState(result.state);
          focusSearch();
          return;
        case "selectModel":
          actions.onSelect(result.provider, result.modelId);
          return;
        case "applyProfile":
          actions.onApplyProfile?.(result.profileId);
          return;
        case "createProfile":
          actions.onEditProfiles?.();
          return;
      }
    },
    [actions, focusSearch, input, state],
  );

  const search = useMemo<SheetHeaderSearch>(
    () => ({
      onChange: (query) => dispatch({ kind: "query", query }),
      placeholder:
        input.profiles && input.profiles.length > 0
          ? t("modelSelector.searchModelsAndProfilesPlaceholder")
          : t("modelSelector.searchPlaceholder"),
      autoFocus: true,
      resetKey: searchResetKey,
      inputRef: searchInputRef,
      testID: "model-search-input",
    }),
    [dispatch, input.profiles, searchResetKey, t],
  );

  const handleSelectRail = useCallback(
    (railKey: string) => {
      setState((current) => ({
        ...reduceModelPicker(current, { kind: "selectRail", railKey }),
        focus: "list",
      }));
      focusSearch();
    },
    [focusSearch],
  );
  const handleToggleFold = useCallback(
    (item: Extract<ModelPickerListItem, { kind: "fold" }>) => {
      setState((current) =>
        reduceModelPicker(reduceModelPicker(current, { kind: "activate", key: item.key }), {
          kind: "toggleFold",
          providerId: item.providerId,
          expanded: !item.expanded,
        }),
      );
      focusSearch();
    },
    [focusSearch],
  );
  const handleActivate = useCallback(
    (key: string) => dispatch({ kind: "activate", key }),
    [dispatch],
  );

  const isSearching = projection.pane.kind === "search" || projection.pane.kind === "noMatches";
  let body: ReactNode;
  if (isSearching || projection.layout === "singlePane") {
    body = (
      <ListPane
        projection={projection}
        query={state.query}
        serverId={serverId}
        input={input}
        onToggleFold={handleToggleFold}
        onActivate={handleActivate}
        actions={stableActions}
      />
    );
  } else {
    body = (
      <div className="flex min-h-0 flex-1 flex-row">
        <Rail projection={projection} serverId={serverId} onSelectRail={handleSelectRail} />
        <ListPane
          projection={projection}
          query={state.query}
          serverId={serverId}
          input={input}
          onToggleFold={handleToggleFold}
          onActivate={handleActivate}
          actions={stableActions}
        />
      </div>
    );
  }

  return (
    <div
      className="flex min-h-0 flex-1 flex-col"
      onKeyDown={handleKeyDown}
      data-testid="model-picker"
    >
      <div className="border-b p-2">
        <SheetSearchField search={search} />
      </div>
      {body}
    </div>
  );
}

function Rail({
  projection,
  serverId,
  onSelectRail,
}: {
  projection: ModelPickerProjection<AgentProfilePickerRow>;
  serverId: string | null;
  onSelectRail: (railKey: string) => void;
}) {
  const activeItemRef = useRef<HTMLButtonElement | null>(null);
  useEffect(() => {
    activeItemRef.current?.scrollIntoView?.({ block: "nearest" });
  }, [projection.railKey]);

  return (
    <div
      className="w-[192px] shrink-0 overflow-y-auto border-r py-1"
      data-testid="model-picker-rail"
    >
      {projection.rail.map((item) => (
        <div key={item.key}>
          {item.kind === "provider" && item.startsErrorGroup ? (
            <div className="mx-3 my-1 h-px bg-border" />
          ) : null}
          <RailRow
            item={item}
            serverId={serverId}
            selected={item.key === projection.railKey}
            focused={projection.focus === "rail"}
            activeItemRef={activeItemRef}
            onSelect={onSelectRail}
          />
          {item.kind === "profiles" ? <div className="mx-3 my-1 h-px bg-border" /> : null}
        </div>
      ))}
    </div>
  );
}

function RailRow({
  item,
  serverId,
  selected,
  focused,
  activeItemRef,
  onSelect,
}: {
  item: ModelPickerRailItem;
  serverId: string | null;
  selected: boolean;
  focused: boolean;
  activeItemRef: RefObject<HTMLButtonElement | null>;
  onSelect: (railKey: string) => void;
}) {
  const { t } = useTranslation();
  const handlePress = useCallback(() => onSelect(item.key), [item.key, onSelect]);
  const providerId = item.kind === "provider" ? item.providerId : null;
  const leadingSlot = useMemo(
    () =>
      providerId === null ? (
        <Layers size={ICON_SIZE.sm} className="text-muted-foreground" />
      ) : (
        <ModelProviderGlyph provider={providerId} serverId={serverId} size={ICON_SIZE.sm} />
      ),
    [providerId, serverId],
  );
  const trailingSlot = useMemo(() => <RailRowStatus item={item} />, [item]);
  return (
    <ModelBrowserRow
      label={item.kind === "profiles" ? t("modelSelector.profiles") : item.label}
      labelMuted={item.kind === "provider" && item.status === "error"}
      leadingSlot={leadingSlot}
      trailingSlot={trailingSlot}
      active={selected}
      tone={focused ? "elevated" : "default"}
      spacing="provider"
      activeItemRef={activeItemRef}
      onPress={handlePress}
      testID={
        item.kind === "profiles"
          ? "model-picker-rail-profiles"
          : `model-provider-${item.providerId}`
      }
    />
  );
}

function RailRowStatus({ item }: { item: ModelPickerRailItem }) {
  if (item.kind === "provider" && item.status === "loading") {
    return <Spinner className="size-3 text-muted-foreground" />;
  }
  if (item.kind === "provider" && item.status === "error") {
    return <AlertTriangle size={ICON_SIZE.xs} className="text-muted-foreground" />;
  }
  return null;
}

type ListEntry =
  | {
      kind: "heading";
      key: string;
      title: string;
      action?:
        | { kind: "editProfiles" }
        | { kind: "customizeProvider"; providerId: string; providerLabel: string };
    }
  | { kind: "item"; key: string; item: ModelPickerListItem<AgentProfilePickerRow> };

function paneHasInlineProfiles(pane: ModelPickerPane<AgentProfilePickerRow>): boolean {
  return (
    (pane.kind === "provider" ||
      pane.kind === "providerLoading" ||
      pane.kind === "providerError") &&
    pane.profiles.length > 0
  );
}

/** Search results and single-pane profiles+models carry section headings; every other pane is flat. */
function useListEntries(pane: ModelPickerPane<AgentProfilePickerRow>): ListEntry[] {
  const { t } = useTranslation();
  return useMemo(() => {
    const toEntry = (item: ModelPickerListItem<AgentProfilePickerRow>): ListEntry => ({
      kind: "item",
      key: item.key,
      item,
    });
    if (paneHasInlineProfiles(pane)) {
      if (
        pane.kind !== "provider" &&
        pane.kind !== "providerLoading" &&
        pane.kind !== "providerError"
      ) {
        return [];
      }
      return [
        {
          kind: "heading",
          key: "heading:profiles",
          title: t("modelSelector.profiles"),
          action: { kind: "editProfiles" },
        },
        ...pane.profiles.map(toEntry),
        {
          kind: "heading",
          key: `heading:provider:${pane.providerId}`,
          title: pane.label,
          action: {
            kind: "customizeProvider",
            providerId: pane.providerId,
            providerLabel: pane.label,
          },
        },
        ...(pane.kind === "provider" ? pane.models.map(toEntry) : []),
      ];
    }
    if (pane.kind !== "search") return pane.items.map(toEntry);
    const entries: ListEntry[] = [];
    if (pane.profiles.length > 0) {
      entries.push({
        kind: "heading",
        key: "heading:profiles",
        title: t("modelSelector.profiles"),
      });
      entries.push(...pane.profiles.map(toEntry));
      if (pane.models.length > 0) {
        entries.push({ kind: "heading", key: "heading:models", title: t("modelSelector.models") });
      }
    }
    entries.push(...pane.models.map(toEntry));
    return entries;
  }, [pane, t]);
}

function paneShowsHeader(pane: ModelPickerPane<AgentProfilePickerRow>): boolean {
  if (pane.kind === "search" || pane.kind === "noMatches") return false;
  if (paneHasInlineProfiles(pane)) return false;
  return true;
}

function ListPane({
  projection,
  query,
  input,
  serverId,
  onToggleFold,
  onActivate,
  actions,
}: {
  projection: ModelPickerProjection<AgentProfilePickerRow>;
  /** Each query is a new result list, which opens at its top. */
  query: string;
  input: ModelPickerInput<AgentProfilePickerRow>;
  serverId: string | null;
  onToggleFold: (item: Extract<ModelPickerListItem, { kind: "fold" }>) => void;
  onActivate: (key: string) => void;
  actions: ModelPickerActions;
}) {
  const { pane, activeKey } = projection;
  const entries = useListEntries(pane);
  const profiledLookup = useMemo(
    () => groupProfilesByProviderModel(input.profiles ?? []),
    [input.profiles],
  );
  const inSearch = pane.kind === "search";
  const { selectedProvider, selectedModel } = input;
  const paneListKey = inSearch ? `search:${query}` : `${pane.kind}:${projection.railKey}`;

  const inlineStateFooter = useMemo(
    () => (entries.length > 0 ? <PaneState pane={pane} actions={actions} /> : null),
    [actions, entries.length, pane],
  );
  const renderEntry = useCallback(
    (entry: ListEntry): ReactNode => {
      if (entry.kind === "heading") {
        let headingAction: ReactNode = null;
        if (entry.action?.kind === "editProfiles" && actions.onEditProfiles) {
          headingAction = <EditProfilesButton onPress={actions.onEditProfiles} />;
        } else if (entry.action?.kind === "customizeProvider" && serverId) {
          headingAction = (
            <CustomizeProviderButton
              serverId={serverId}
              providerId={entry.action.providerId}
              providerLabel={entry.action.providerLabel}
            />
          );
        }
        return <ModelBrowserSectionHeading title={entry.title} action={headingAction} />;
      }
      const { item } = entry;
      return (
        <ModelPickerItemRow
          item={item}
          active={item.key === activeKey}
          selected={
            item.kind === "model" &&
            item.row.provider === selectedProvider &&
            item.row.modelId === selectedModel
          }
          inSearch={inSearch}
          serverId={serverId}
          profiledLookup={profiledLookup}
          onToggleFold={onToggleFold}
          onActivate={onActivate}
          actions={actions}
        />
      );
    },
    [
      actions,
      activeKey,
      inSearch,
      onActivate,
      onToggleFold,
      profiledLookup,
      selectedModel,
      selectedProvider,
      serverId,
    ],
  );

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col" data-testid="model-picker-list">
      <ListPaneHeader pane={pane} serverId={serverId} onEditProfiles={actions.onEditProfiles} />
      {entries.length > 0 ? (
        <VirtualizedListEntries
          key={paneListKey}
          entries={entries}
          activeKey={activeKey}
          renderEntry={renderEntry}
          footer={inlineStateFooter}
        />
      ) : (
        <PaneState pane={pane} actions={actions} />
      )}
    </div>
  );
}

const ESTIMATED_LIST_ENTRY_HEIGHT = 36;

/** Keep large host-wide searches and catalogs to the visible window plus overscan. */
function VirtualizedListEntries({
  entries,
  activeKey,
  renderEntry,
  footer,
}: {
  entries: ListEntry[];
  activeKey: string | null;
  renderEntry: (entry: ListEntry) => ReactNode;
  footer: ReactNode;
}) {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const getScrollElement = useCallback(() => scrollRef.current, []);
  const estimateSize = useCallback(() => ESTIMATED_LIST_ENTRY_HEIGHT, []);
  const getItemKey = useCallback((index: number) => entries[index]?.key ?? index, [entries]);
  const virtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement,
    estimateSize,
    getItemKey,
    overscan: 10,
  });
  const activeIndex = activeKey ? entries.findIndex((entry) => entry.key === activeKey) : -1;

  useEffect(() => {
    if (activeIndex >= 0) {
      virtualizer.scrollToIndex(activeIndex, { align: "auto" });
    }
  }, [activeIndex, virtualizer]);

  const totalSize = virtualizer.getTotalSize();
  const listStyle = useMemo(() => ({ height: totalSize }), [totalSize]);
  return (
    <div
      ref={scrollRef}
      className="min-h-0 flex-1 overflow-y-auto pb-2"
      data-testid="model-picker-model-list"
    >
      <div className="relative" style={listStyle}>
        {virtualizer.getVirtualItems().map((virtualEntry) => {
          const entry = entries[virtualEntry.index];
          if (!entry) return null;
          return (
            <VirtualizedListEntry
              key={virtualEntry.key}
              index={virtualEntry.index}
              offset={virtualEntry.start}
              measure={virtualizer.measureElement}
            >
              {renderEntry(entry)}
            </VirtualizedListEntry>
          );
        })}
      </div>
      {footer}
    </div>
  );
}

function VirtualizedListEntry({
  index,
  offset,
  measure,
  children,
}: {
  index: number;
  offset: number;
  measure: (node: Element | null) => void;
  children: ReactNode;
}) {
  const style = useMemo(() => ({ transform: `translateY(${offset}px)` }), [offset]);
  return (
    <div data-index={index} ref={measure} className="absolute top-0 left-0 w-full" style={style}>
      {children}
    </div>
  );
}

function ListPaneHeader({
  pane,
  serverId,
  onEditProfiles,
}: {
  pane: ModelPickerPane<AgentProfilePickerRow>;
  serverId: string | null;
  onEditProfiles?: () => void;
}) {
  const { t } = useTranslation();
  if (!paneShowsHeader(pane)) return null;
  if (pane.kind === "profiles") {
    return (
      <div className="flex h-9 shrink-0 items-center gap-2 pr-1 pl-3">
        <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
          {t("modelSelector.profiles")}
        </span>
        {onEditProfiles ? <EditProfilesButton onPress={onEditProfiles} /> : null}
      </div>
    );
  }
  if (pane.kind === "search" || pane.kind === "noMatches") return null;
  return (
    <div className="flex h-9 shrink-0 items-center gap-2 pr-1 pl-3">
      <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
        {pane.label}
      </span>
      {serverId ? (
        <CustomizeProviderButton
          serverId={serverId}
          providerId={pane.providerId}
          providerLabel={pane.label}
        />
      ) : null}
    </div>
  );
}

export function EditProfilesButton({ onPress }: { onPress: () => void }) {
  const { t } = useTranslation();
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size="icon-xs"
          type="button"
          onClick={onPress}
          aria-label={t("modelSelector.editProfilesLabel")}
          data-testid="model-profiles-edit"
        >
          <Pencil size={ICON_SIZE.xs} />
        </Button>
      </TooltipTrigger>
      <TooltipContent side="top" align="center">
        {t("modelSelector.editProfilesLabel")}
      </TooltipContent>
    </Tooltip>
  );
}

export function CustomizeProviderButton({
  serverId,
  providerId,
  providerLabel,
}: {
  serverId: string;
  providerId: string;
  providerLabel: string;
}) {
  const { t } = useTranslation();
  const overlayParentLayer = useCurrentOverlayLayer();
  const handlePress = useCallback(() => {
    useProviderSettingsStore
      .getState()
      .open({ serverId, provider: providerId, overlayParentLayer });
  }, [overlayParentLayer, providerId, serverId]);
  return (
    <Button
      variant="ghost"
      size="icon-xs"
      type="button"
      onClick={handlePress}
      aria-label={t("modelSelector.openProviderSettings", { provider: providerLabel })}
      data-testid={`selector-header-settings-${providerId}`}
    >
      <Pencil size={ICON_SIZE.xs} />
    </Button>
  );
}

function PaneState({
  pane,
  actions,
}: {
  pane: ModelPickerPane<AgentProfilePickerRow>;
  actions: ModelPickerActions;
}) {
  const { onRetryProvider, isRetryingProvider } = actions;
  if (pane.kind === "providerLoading") return <ModelBrowserLoadingState />;
  if (pane.kind === "providerError") {
    return (
      <ProviderErrorEmptyState
        providerId={pane.providerId}
        message={pane.message}
        onRetryProvider={onRetryProvider}
        isRetryingProvider={isRetryingProvider}
      />
    );
  }
  if (pane.kind === "noMatches") return <ModelSearchNoMatches query={pane.query} />;
  return null;
}

function useFoldTag(tag: ModelFoldKind): string | undefined {
  const { t } = useTranslation();
  if (tag === "older") return t("modelSelector.olderTag");
  if (tag === "all") return t("modelSelector.allModelsTag");
  return undefined;
}

/** One row of a picker list: a model, a fold, a profile, or the create-profile entry. */
const EMPTY_PROFILED_ROWS: AgentProfilePickerRow[] = [];

export function ModelPickerItemRow({
  item,
  active,
  selected,
  inSearch,
  serverId,
  profiledLookup,
  activeItemRef,
  onToggleFold,
  onActivate,
  actions,
}: {
  item: ModelPickerListItem<AgentProfilePickerRow>;
  active: boolean;
  selected: boolean;
  inSearch: boolean;
  serverId: string | null;
  profiledLookup: Map<string, AgentProfilePickerRow[]>;
  activeItemRef?: RefObject<HTMLButtonElement | null>;
  onToggleFold: (item: Extract<ModelPickerListItem, { kind: "fold" }>) => void;
  onActivate: (key: string) => void;
  actions: ModelPickerActions;
}) {
  const { onSelect, onApplyProfile, onEditProfiles, onCreateProfile, onEditProfile } = actions;
  const { t } = useTranslation();
  const tag = useFoldTag(item.kind === "model" ? item.tag : null);
  const leadingSlot = useMemo(() => {
    switch (item.kind) {
      case "profile":
        return (
          <AgentProfileGlyph
            icon={item.profile.icon}
            color={item.profile.color}
            provider={item.profile.provider}
            serverId={serverId}
            size={ICON_SIZE.sm}
          />
        );
      case "createProfile":
        return <Plus size={ICON_SIZE.sm} className="text-muted-foreground" />;
      case "fold": {
        const Chevron = item.expanded ? ChevronDown : ChevronRight;
        return <Chevron size={ICON_SIZE.sm} className="text-muted-foreground" />;
      }
      case "model":
        return null;
    }
  }, [item, serverId]);
  const handleFocus = useCallback(() => onActivate(item.key), [item.key, onActivate]);
  const handlePress = useCallback(() => {
    switch (item.kind) {
      case "model":
        onSelect(item.row.provider, item.row.modelId);
        return;
      case "profile":
        onApplyProfile?.(item.profile.id);
        return;
      case "createProfile":
        onEditProfiles?.();
        return;
      case "fold":
        onToggleFold(item);
    }
  }, [item, onApplyProfile, onEditProfiles, onSelect, onToggleFold]);

  if (item.kind === "model") {
    return (
      <ModelRow
        row={item.row}
        serverId={serverId}
        isSelected={selected}
        isActive={active}
        showProviderLabel={inSearch}
        tag={tag}
        onPress={handlePress}
        onFocus={handleFocus}
        activeItemRef={activeItemRef}
        profiledRows={
          profiledLookup.get(`${item.row.provider}:${item.row.modelId}`) ?? EMPTY_PROFILED_ROWS
        }
        onCreateProfile={onCreateProfile}
        onEditProfile={onEditProfile}
        onEditProfiles={onEditProfiles}
      />
    );
  }
  if (item.kind === "profile") {
    return (
      <ModelBrowserRow
        label={item.profile.name}
        description={item.profile.summary}
        active={active}
        onPress={handlePress}
        onFocus={handleFocus}
        activeItemRef={activeItemRef}
        leadingSlot={leadingSlot}
        testID={`model-profile-row-${item.profile.id}`}
      />
    );
  }
  if (item.kind === "createProfile") {
    return (
      <ModelBrowserRow
        label={t("modelSelector.createProfile")}
        labelMuted
        active={active}
        onPress={handlePress}
        onFocus={handleFocus}
        activeItemRef={activeItemRef}
        leadingSlot={leadingSlot}
        testID="model-profiles-empty"
      />
    );
  }
  return (
    <ModelBrowserRow
      label={t(
        item.foldKind === "older" ? "modelSelector.olderModels" : "modelSelector.allModels",
        {
          count: item.count,
        },
      )}
      labelMuted
      active={active}
      onPress={handlePress}
      onFocus={handleFocus}
      activeItemRef={activeItemRef}
      leadingSlot={leadingSlot}
      testID={`model-fold-${item.providerId}`}
    />
  );
}
