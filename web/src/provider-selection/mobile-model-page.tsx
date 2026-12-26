import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, ChevronDown, Layers } from "lucide-react";
import { cn } from "cn";
import type { AgentProfilePickerRow } from "@/agent-profiles/internal/use-agent-profile-picker";
import { SettingsCard } from "@/components/settings";
import {
  MODEL_PICKER_ROW_HEIGHT,
  ModelBrowserLoadingState,
  ModelBrowserNoProviders,
  ModelBrowserSectionHeading,
  ModelProviderGlyph,
  ModelSearchNoMatches,
  ProviderErrorEmptyState,
} from "@/provider-selection/model-browser";
import {
  CustomizeProviderButton,
  EditProfilesButton,
  ModelPickerItemRow,
  type ModelPickerActions,
} from "@/provider-selection/model-browser-panes";
import type { ModelPickerListItem } from "@/provider-selection/model-browser-panes-view";
import { groupProfilesByProviderModel } from "@/provider-selection/model-browser-view";
import {
  buildMobileProfileListItems,
  createMobileModelPageState,
  projectMobileModelPage,
  reduceMobileModelPage,
  type MobileModelBody,
  type MobileModelPageAction,
  type MobileModelPageInput,
  type MobileModelPageProjection,
  type MobileModelSection,
  type MobileProviderSection,
} from "@/provider-selection/mobile-model-page-view";
import type { ProviderSelectorProvider } from "@/provider-selection/provider-selection";
import { ICON_SIZE } from "@/styles/theme";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { SearchField } from "@/widgets/search-field";

export const MOBILE_EXPANDED_PROVIDER_HEIGHT = 220;

const NO_PROFILES: AgentProfilePickerRow[] = [];

function noop() {}

export interface MobileModelPage {
  projection: MobileModelPageProjection<AgentProfilePickerRow>;
  query: string;
  searchKey: number;
  setQuery: (query: string) => void;
  clearQuery: () => void;
  dispatch: (action: MobileModelPageAction) => void;
  reset: () => void;
}

export function useMobileModelPage(input: {
  providers: readonly ProviderSelectorProvider[];
  profiles?: readonly AgentProfilePickerRow[] | null;
  canCreateProfile?: boolean;
  showProfilesSection?: boolean;
  selectedProvider: string;
  selectedModel: string;
}): MobileModelPage {
  const {
    providers,
    profiles = null,
    canCreateProfile = false,
    showProfilesSection = true,
    selectedProvider,
    selectedModel,
  } = input;
  const pageInput = useMemo<MobileModelPageInput<AgentProfilePickerRow>>(
    () => ({
      providers,
      profiles,
      canCreateProfile,
      showProfilesSection,
      selectedProvider,
      selectedModel,
    }),
    [canCreateProfile, profiles, providers, selectedModel, selectedProvider, showProfilesSection],
  );
  const inputRef = useRef(pageInput);
  inputRef.current = pageInput;
  const [state, setState] = useState(() => createMobileModelPageState(pageInput));
  const [searchKey, setSearchKey] = useState(0);
  const projection = useMemo(() => projectMobileModelPage(pageInput, state), [pageInput, state]);
  const dispatch = useCallback((action: MobileModelPageAction) => {
    setState((current) => reduceMobileModelPage(current, action));
  }, []);
  const setQuery = useCallback((query: string) => dispatch({ kind: "query", query }), [dispatch]);
  const clearQuery = useCallback(() => {
    dispatch({ kind: "query", query: "" });
    setSearchKey((key) => key + 1);
  }, [dispatch]);
  const reset = useCallback(() => {
    setState(createMobileModelPageState(inputRef.current));
    setSearchKey((key) => key + 1);
  }, []);
  return useMemo(
    () => ({ projection, query: state.query, searchKey, setQuery, clearQuery, dispatch, reset }),
    [clearQuery, dispatch, projection, reset, searchKey, setQuery, state.query],
  );
}

/**
 * The search that sits at the bottom of a compact sheet page, in reach of the thumb. It never takes
 * focus by itself, so the keyboard stays down until the user taps it.
 */
export function SheetSearchDock({
  query,
  searchKey,
  onChangeText,
  placeholder,
  testID,
}: {
  query: string;
  searchKey: number;
  onChangeText: (query: string) => void;
  placeholder: string;
  testID?: string;
}) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-1 flex-row">
      <SearchField
        key={searchKey}
        value={query}
        onChangeText={onChangeText}
        placeholder={placeholder}
        clearAccessibilityLabel={t("providerCatalog.clearSearch")}
        fullWidth
        variant="card"
        testID={testID}
        clearTestID={testID ? `${testID}-clear` : undefined}
      />
    </div>
  );
}

export interface MobileModelPageViewProps {
  page: MobileModelPage;
  actions: ModelPickerActions;
  selectedProvider: string;
  selectedModel: string;
  serverId: string | null;
  profiles?: readonly AgentProfilePickerRow[] | null;
}

type SearchEntry =
  | { kind: "heading"; key: string; title: string }
  | { kind: "item"; key: string; item: ModelPickerListItem<AgentProfilePickerRow> };

/** The compact model picker's body; its search is a `SheetSearchDock` in the sheet's footer. */
export function MobileModelPageView({
  page,
  selectedProvider,
  selectedModel,
  serverId,
  profiles,
  actions,
}: MobileModelPageViewProps) {
  const { t } = useTranslation();
  const { projection, dispatch } = page;
  const profiledLookup = useMemo(
    () => groupProfilesByProviderModel(profiles ?? NO_PROFILES),
    [profiles],
  );
  const handleToggleFold = useCallback(
    (item: Extract<ModelPickerListItem, { kind: "fold" }>) =>
      dispatch({ kind: "toggleFold", providerId: item.providerId, expanded: !item.expanded }),
    [dispatch],
  );
  const renderItem = useCallback(
    (
      item: ModelPickerListItem<AgentProfilePickerRow>,
      activeItemRef?: React.RefObject<HTMLButtonElement | null>,
    ) => (
      <ModelPickerItemRow
        key={item.key}
        item={item}
        active={false}
        selected={
          item.kind === "model" &&
          item.row.provider === selectedProvider &&
          item.row.modelId === selectedModel
        }
        inSearch={projection.kind === "search"}
        serverId={serverId}
        profiledLookup={profiledLookup}
        activeItemRef={activeItemRef}
        onToggleFold={handleToggleFold}
        onActivate={noop}
        actions={actions}
      />
    ),
    [
      actions,
      handleToggleFold,
      profiledLookup,
      projection.kind,
      selectedModel,
      selectedProvider,
      serverId,
    ],
  );
  const searchEntries = useMemo<SearchEntry[]>(() => {
    if (projection.kind !== "search") return [];
    const toEntry = (item: ModelPickerListItem<AgentProfilePickerRow>): SearchEntry => ({
      kind: "item",
      key: item.key,
      item,
    });
    const entries: SearchEntry[] = [];
    if (projection.profiles.length > 0) {
      entries.push({
        kind: "heading",
        key: "heading:profiles",
        title: t("modelSelector.profiles"),
      });
      entries.push(...projection.profiles.map(toEntry));
      if (projection.models.length > 0) {
        entries.push({
          kind: "heading",
          key: "heading:models",
          title: t("modelSelector.models"),
        });
      }
    }
    entries.push(...projection.models.map(toEntry));
    return entries;
  }, [projection, t]);
  const singleProviderSection =
    projection.kind === "browse" && !projection.showSectionHeaders
      ? projection.sections[0]
      : undefined;
  const singleProviderHeader = useMemo(
    () =>
      singleProviderSection?.kind === "provider" ? (
        <ProviderSectionHeader
          section={singleProviderSection}
          serverId={serverId}
          collapsible={false}
        />
      ) : undefined,
    [serverId, singleProviderSection],
  );

  if (projection.kind === "noProviders") {
    return (
      <div className="min-h-0 flex-1">
        <ModelBrowserNoProviders />
      </div>
    );
  }
  if (projection.kind === "noMatches") {
    return (
      <div className="min-h-0 flex-1">
        <ModelSearchNoMatches query={projection.query} />
      </div>
    );
  }
  if (projection.kind === "search") {
    return (
      <SheetListCard>
        <div
          className="min-h-0 flex-1 overflow-y-auto pb-1"
          data-testid="mobile-model-search-results"
        >
          {searchEntries.map((entry) =>
            entry.kind === "heading" ? (
              <ModelBrowserSectionHeading key={entry.key} title={entry.title} />
            ) : (
              renderItem(entry.item)
            ),
          )}
        </div>
      </SheetListCard>
    );
  }
  if (!projection.showSectionHeaders) {
    return (
      <SheetListCard header={singleProviderHeader} testID="mobile-model-page">
        {projection.body ? (
          <SectionBody
            body={projection.body}
            selectedIndex={projection.selectedIndex}
            renderItem={renderItem}
            fill
            onRetryProvider={actions.onRetryProvider}
            isRetryingProvider={actions.isRetryingProvider}
          />
        ) : null}
      </SheetListCard>
    );
  }
  return (
    <div className="min-h-0 flex-1 overflow-y-auto" data-testid="mobile-model-page">
      <div className="flex flex-col gap-2 px-4 pt-2 pb-4">
        {projection.sections.map((section) => (
          <AccordionSectionCard
            key={section.key}
            section={section}
            body={section.expanded ? projection.body : null}
            selectedIndex={section.expanded ? projection.selectedIndex : null}
            serverId={serverId}
            actions={actions}
            renderItem={renderItem}
            onToggle={dispatch}
          />
        ))}
      </div>
    </div>
  );
}

/**
 * The collapsible Profiles card extracted onto Agent settings Home, using the same header and
 * scrollable list as the Model accordion.
 */
export function CollapsibleProfilesCard({
  profiles,
  expanded,
  onToggle,
  serverId,
  onApplyProfile,
  onEditProfiles,
}: {
  profiles: readonly AgentProfilePickerRow[];
  expanded: boolean;
  onToggle: () => void;
  serverId: string | null;
  onApplyProfile?: (profileId: string) => void;
  onEditProfiles?: () => void;
}) {
  const { t } = useTranslation();
  const items = useMemo(
    () => buildMobileProfileListItems(profiles, Boolean(onEditProfiles)),
    [onEditProfiles, profiles],
  );
  const actions = useMemo<ModelPickerActions>(
    () => ({
      onSelect: noop,
      onApplyProfile,
      onEditProfiles,
      isRetryingProvider: false,
    }),
    [onApplyProfile, onEditProfiles],
  );
  const emptyLookup = useMemo(() => new Map<string, AgentProfilePickerRow[]>(), []);
  const renderItem = useCallback(
    (
      item: ModelPickerListItem<AgentProfilePickerRow>,
      activeItemRef?: React.RefObject<HTMLButtonElement | null>,
    ) => (
      <ModelPickerItemRow
        key={item.key}
        item={item}
        active={false}
        selected={false}
        inSearch={false}
        serverId={serverId}
        profiledLookup={emptyLookup}
        activeItemRef={activeItemRef}
        onToggleFold={noop}
        onActivate={noop}
        actions={actions}
      />
    ),
    [actions, emptyLookup, serverId],
  );
  const leading = useMemo(
    () => <Layers size={ICON_SIZE.sm} className="text-muted-foreground" />,
    [],
  );
  const trailingAction = useMemo(
    () => (expanded && onEditProfiles ? <EditProfilesButton onPress={onEditProfiles} /> : null),
    [expanded, onEditProfiles],
  );
  const viewportHeight = computeBoundedListHeight(items.length);

  return (
    <SettingsCard testID="agent-controls-profiles-card">
      <CollapsibleSectionHeader
        leading={leading}
        title={t("modelSelector.profiles")}
        expanded={expanded}
        trailing={trailingAction}
        onToggle={onToggle}
        testID="agent-controls-profiles"
      />
      {expanded && items.length > 0 ? (
        <SectionItemList
          items={items}
          selectedIndex={null}
          renderItem={renderItem}
          fill={false}
          viewportHeight={viewportHeight}
          testID="agent-controls-profiles-list"
        />
      ) : null}
    </SettingsCard>
  );
}

function AccordionSectionCard({
  section,
  body,
  selectedIndex,
  serverId,
  actions,
  renderItem,
  onToggle,
}: {
  section: MobileModelSection;
  body: MobileModelBody<AgentProfilePickerRow> | null;
  selectedIndex: number | null;
  serverId: string | null;
  actions: ModelPickerActions;
  renderItem: ModelItemRenderer;
  onToggle: (action: MobileModelPageAction) => void;
}) {
  const handleToggle = useCallback(
    () => onToggle({ kind: "toggleSection", key: section.key }),
    [onToggle, section.key],
  );
  return (
    <SettingsCard>
      {section.kind === "profiles" ? (
        <ProfilesSectionHeader
          expanded={section.expanded}
          onEditProfiles={actions.onEditProfiles}
          onToggle={handleToggle}
        />
      ) : (
        <ProviderSectionHeader
          section={section}
          serverId={serverId}
          collapsible
          onToggle={handleToggle}
        />
      )}
      {section.expanded && body ? (
        <SectionBody
          body={body}
          selectedIndex={selectedIndex}
          renderItem={renderItem}
          fill={false}
          onRetryProvider={actions.onRetryProvider}
          isRetryingProvider={actions.isRetryingProvider}
        />
      ) : null}
    </SettingsCard>
  );
}

function SheetListCard({
  header,
  children,
  testID,
}: {
  header?: ReactNode;
  children: ReactNode;
  testID?: string;
}) {
  return (
    <div className="flex min-h-0 flex-1 flex-col px-4 py-2" data-testid={testID}>
      <div className="flex min-h-0 shrink flex-col overflow-hidden rounded-lg border border-border bg-card">
        {header ? <div className="shrink-0">{header}</div> : null}
        <div className={cn("flex min-h-0 shrink flex-col", header && "border-t border-border")}>
          {children}
        </div>
      </div>
    </div>
  );
}

function computeBoundedListHeight(itemCount: number): number {
  return Math.min(
    Math.max(itemCount, 1) * MODEL_PICKER_ROW_HEIGHT + 4,
    MOBILE_EXPANDED_PROVIDER_HEIGHT,
  );
}

function CollapsibleSectionHeader({
  leading,
  title,
  expanded,
  trailing,
  onToggle,
  testID,
}: {
  leading: ReactNode;
  title: string;
  expanded: boolean;
  trailing?: ReactNode;
  onToggle?: () => void;
  testID: string;
}) {
  return (
    <div className="relative flex h-11 items-center gap-2 px-4 md:px-3">
      {onToggle ? (
        <Button
          type="button"
          variant="ghost"
          onClick={onToggle}
          aria-label={title}
          aria-expanded={expanded}
          data-testid={testID}
          className="absolute inset-0 h-full w-full rounded-none hover:bg-muted/60"
        />
      ) : null}
      <span className="pointer-events-none relative flex w-4 items-center justify-center">
        {leading}
      </span>
      <span className="pointer-events-none relative min-w-0 flex-1">
        <span
          className="block truncate text-sm font-normal text-foreground"
          data-testid={onToggle ? undefined : testID}
        >
          {title}
        </span>
      </span>
      <span className="pointer-events-none relative flex items-center gap-2">
        {trailing ? <span className="pointer-events-auto">{trailing}</span> : null}
        {onToggle ? (
          <span
            className={cn(
              "-mr-1 flex size-3.5 items-center justify-center transition-transform",
              expanded && "rotate-180",
            )}
          >
            <ChevronDown size={ICON_SIZE.sm} className="text-muted-foreground" />
          </span>
        ) : null}
      </span>
    </div>
  );
}

function ProfilesSectionHeader({
  expanded,
  onEditProfiles,
  onToggle,
}: {
  expanded: boolean;
  onEditProfiles?: () => void;
  onToggle: () => void;
}) {
  const { t } = useTranslation();
  const leading = useMemo(
    () => <Layers size={ICON_SIZE.sm} className="text-muted-foreground" />,
    [],
  );
  const trailing = useMemo(
    () => (expanded && onEditProfiles ? <EditProfilesButton onPress={onEditProfiles} /> : null),
    [expanded, onEditProfiles],
  );
  return (
    <CollapsibleSectionHeader
      leading={leading}
      title={t("modelSelector.profiles")}
      expanded={expanded}
      trailing={trailing}
      onToggle={onToggle}
      testID={expanded ? "model-profiles-section" : "model-picker-rail-profiles"}
    />
  );
}

function ProviderSectionHeader({
  section,
  serverId,
  collapsible,
  onToggle,
}: {
  section: MobileProviderSection;
  serverId: string | null;
  collapsible: boolean;
  onToggle?: () => void;
}) {
  const leading = useMemo(
    () => (
      <ModelProviderGlyph provider={section.providerId} serverId={serverId} size={ICON_SIZE.sm} />
    ),
    [section.providerId, serverId],
  );
  const trailing = useMemo(() => {
    if (section.expanded) {
      return serverId ? (
        <CustomizeProviderButton
          serverId={serverId}
          providerId={section.providerId}
          providerLabel={section.label}
        />
      ) : null;
    }
    if (section.status === "loading") {
      return <Spinner className="size-3 text-muted-foreground" />;
    }
    if (section.status === "error") {
      return <AlertTriangle size={ICON_SIZE.sm} className="text-muted-foreground" />;
    }
    return null;
  }, [section.expanded, section.label, section.providerId, section.status, serverId]);

  return (
    <CollapsibleSectionHeader
      leading={leading}
      title={section.label}
      expanded={section.expanded}
      trailing={trailing}
      onToggle={collapsible ? onToggle : undefined}
      testID={
        section.expanded
          ? `model-provider-section-${section.providerId}`
          : `model-provider-${section.providerId}`
      }
    />
  );
}

type ModelItemRenderer = (
  item: ModelPickerListItem<AgentProfilePickerRow>,
  activeItemRef?: React.RefObject<HTMLButtonElement | null>,
) => ReactElement;

function SectionBody({
  body,
  selectedIndex,
  renderItem,
  fill,
  onRetryProvider,
  isRetryingProvider,
}: {
  body: MobileModelBody<AgentProfilePickerRow>;
  selectedIndex: number | null;
  renderItem: ModelItemRenderer;
  fill: boolean;
  onRetryProvider: ModelPickerActions["onRetryProvider"];
  isRetryingProvider: boolean;
}) {
  const frameClass = fill ? "min-h-[220px]" : "h-[220px]";
  if (body.kind === "providerLoading") {
    return (
      <div className={cn("flex items-center justify-center", frameClass)}>
        <ModelBrowserLoadingState />
      </div>
    );
  }
  if (body.kind === "providerError") {
    return (
      <div className={cn("flex items-center justify-center", frameClass)}>
        <ProviderErrorEmptyState
          providerId={body.providerId}
          message={body.message}
          onRetryProvider={onRetryProvider}
          isRetryingProvider={isRetryingProvider}
        />
      </div>
    );
  }
  const listKey = body.kind === "profiles" ? "profiles" : body.providerId;
  const viewportHeight =
    body.kind === "profiles"
      ? computeBoundedListHeight(body.items.length)
      : MOBILE_EXPANDED_PROVIDER_HEIGHT;
  return (
    <SectionItemList
      key={listKey}
      items={body.items}
      selectedIndex={selectedIndex}
      renderItem={renderItem}
      fill={fill}
      viewportHeight={viewportHeight}
    />
  );
}

function SectionItemList({
  items,
  selectedIndex,
  renderItem,
  fill,
  viewportHeight,
  testID = "compact-model-list",
}: {
  items: ModelPickerListItem<AgentProfilePickerRow>[];
  selectedIndex: number | null;
  renderItem: ModelItemRenderer;
  fill: boolean;
  viewportHeight: number;
  testID?: string;
}) {
  const selectedRef = useRef<HTMLButtonElement | null>(null);
  useEffect(() => {
    selectedRef.current?.scrollIntoView?.({ block: "nearest" });
  }, [selectedIndex]);
  const containerStyle = useMemo(
    () => (fill ? undefined : { height: viewportHeight }),
    [fill, viewportHeight],
  );

  return (
    <div
      style={containerStyle}
      className={cn("overflow-y-auto pb-1", fill && "min-h-0 flex-1")}
      data-testid={testID}
    >
      {items.map((item, index) =>
        renderItem(item, index === selectedIndex ? selectedRef : undefined),
      )}
    </div>
  );
}
