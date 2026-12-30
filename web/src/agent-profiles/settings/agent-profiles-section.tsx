import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type ReactElement,
  type ReactNode,
} from "react";
import equal from "fast-deep-equal/es6";
import { Plus, Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { AgentProfile } from "@/protocol/messages";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { SettingsCard, SettingsSection } from "@/components/settings";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useToast } from "@/contexts/toast-context";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { Button } from "@/ui/button";
import { toErrorMessage } from "@/lib/error-messages";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/ui/empty";
import { SearchField } from "@/widgets/search-field";
import { moveArrayItem, SortableList, type SortableItemProps } from "@/widgets/sortable-list";
import { generateAgentProfileId } from "@/agent-profiles/internal/profile-id";
import {
  confirmProfileAction,
  ProfileRouteGuard,
  useProfileTransition,
  type ProfileModelRef,
} from "./profile-route-guard";
import type {
  AgentProfileFormModel,
  AgentProfileValue,
} from "@/agent-profiles/internal/profile-form-model";
import { buildAgentProfileSummary } from "@/agent-profiles/internal/profile-summary";
import {
  removeAgentProfileById,
  useAgentProfiles,
  type AgentProfileListUpdater,
} from "@/agent-profiles/internal/use-agent-profiles";
import { AGENT_PROFILE_DRAWER_WIDTH, AgentProfileDrawer } from "./agent-profile-drawer";
import { AgentProfileModal } from "./agent-profile-edit-modal";
import { useAgentProfileFormSession } from "@/agent-profiles/internal/use-profile-form-model";
import { AgentProfileRow } from "./agent-profile-row";

const DOCKED_DRAWER_MIN_PAGE_WIDTH = 960;
const EMPTY_PROFILES: AgentProfile[] = [];

type ActiveEdit = { mode: "create"; id: string } | { mode: "edit"; profile: AgentProfile };

function findProfile(profiles: readonly AgentProfile[], id: string) {
  return profiles.find((entry) => entry.id === id);
}

function buildDuplicateName(
  name: string,
  existing: readonly AgentProfile[],
  suffix: string,
): string {
  const names = new Set(existing.map((entry) => entry.name.trim().toLowerCase()));
  const base = `${name.trim()} ${suffix}`.trim();
  if (!names.has(base.toLowerCase())) {
    return base;
  }
  let counter = 2;
  while (names.has(`${base} ${counter}`.toLowerCase())) {
    counter += 1;
  }
  return `${base} ${counter}`;
}

function matchesProfileQuery(
  profile: AgentProfile,
  entries: readonly ProviderSnapshotEntry[] | undefined,
  rawQuery: string,
): boolean {
  const query = rawQuery.trim().toLowerCase();
  if (!query) {
    return true;
  }
  const summary = buildAgentProfileSummary(profile, entries);
  const haystack = [
    profile.name,
    profile.provider,
    profile.model ?? "",
    profile.modeId ?? "",
    profile.thinkingOptionId ?? "",
    profile.systemPrompt ?? "",
    profile.notes ?? "",
    summary.subtitle,
    ...summary.tags,
  ]
    .join(" ")
    .toLowerCase();
  return haystack.includes(query);
}

function AgentProfilesTableHeader({ isFiltering }: { isFiltering: boolean }): ReactElement {
  const { t } = useTranslation();
  return (
    <div
      className="flex flex-row items-center gap-3 border-b border-border bg-muted/40 px-3 py-2"
      data-testid="agent-profiles-roster-header"
    >
      {!isFiltering ? <div className="size-5 shrink-0" /> : null}
      <div className="min-w-[160px] flex-[1.25]">
        <span className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
          {t("settings.host.agentProfiles.columns.profile")}
        </span>
      </div>
      <div className="min-w-[140px] flex-1">
        <span className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
          {t("settings.host.agentProfiles.columns.runtime")}
        </span>
      </div>
      <div className="min-w-[140px] flex-[1.1]">
        <span className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
          {t("settings.host.agentProfiles.columns.whenToUse")}
        </span>
      </div>
      <div className="w-7 shrink-0" />
    </div>
  );
}

interface AgentProfilesBodyProps {
  profiles: AgentProfile[];
  filteredProfiles: AgentProfile[];
  isFiltering: boolean;
  isCompact: boolean;
  isMutating: boolean;
  searchQuery: string;
  getKey: (entry: AgentProfile) => string;
  onReorder: (nextItems: AgentProfile[]) => void;
  renderSortableItem: (entry: AgentProfile, sortable: SortableItemProps) => ReactElement;
  renderProfileRow: (
    entry: AgentProfile,
    index: number,
    listLength: number,
    sortable?: SortableItemProps,
  ) => ReactElement;
  onAdd: () => void;
}

function AgentProfilesBody({
  profiles,
  filteredProfiles,
  isFiltering,
  isCompact,
  isMutating,
  searchQuery,
  getKey,
  onReorder,
  renderSortableItem,
  renderProfileRow,
  onAdd,
}: AgentProfilesBodyProps): ReactElement {
  const { t } = useTranslation();

  if (profiles.length === 0) {
    return (
      <SettingsCard testID="agent-profiles-card">
        <Empty data-testid="agent-profiles-empty">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <Sparkles />
            </EmptyMedia>
            <EmptyTitle>{t("settings.host.agentProfiles.emptyState")}</EmptyTitle>
            <EmptyDescription>{t("settings.host.agentProfiles.emptyStateHint")}</EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button
              size="sm"
              onClick={onAdd}
              disabled={isMutating}
              data-testid="agent-profiles-empty-add-button"
            >
              <Plus />
              {t("settings.host.agentProfiles.newProfile")}
            </Button>
          </EmptyContent>
        </Empty>
      </SettingsCard>
    );
  }

  if (isFiltering && filteredProfiles.length === 0) {
    return (
      <SettingsCard testID="agent-profiles-card">
        <div className="px-4 py-6" data-testid="agent-profiles-no-matches">
          <span className="text-sm text-muted-foreground">
            {t("settings.host.agentProfiles.noSearchMatches", { query: searchQuery.trim() })}
          </span>
        </div>
      </SettingsCard>
    );
  }

  if (!isCompact && !isFiltering) {
    return (
      <SettingsCard testID="agent-profiles-card">
        {!isCompact ? <AgentProfilesTableHeader isFiltering={isFiltering} /> : null}
        <SortableList
          items={profiles}
          getId={getKey}
          onReorder={onReorder}
          render={renderSortableItem}
        />
      </SettingsCard>
    );
  }

  const rows = isFiltering ? filteredProfiles : profiles;
  return (
    <SettingsCard testID="agent-profiles-card">
      {!isCompact ? <AgentProfilesTableHeader isFiltering={isFiltering} /> : null}
      {rows.map((entry, index) => renderProfileRow(entry, index, rows.length))}
    </SettingsCard>
  );
}

function getRosterStatus(
  settings: ReturnType<typeof useAgentProfiles>["settings"],
  unavailableLabel: string,
  t: ReturnType<typeof useTranslation>["t"],
): string {
  if (settings.inaccessible) {
    return t("settings.host.agentProfiles.inaccessible", {
      defaultValue: "You do not have access to this host’s agent profiles.",
    });
  }
  if (settings.loading) return t("settings.host.configRead.loading");
  if (settings.readError) return t("settings.host.configRead.loadErrorTitle");
  return unavailableLabel;
}

function getEditorStatus(
  settings: ReturnType<typeof useAgentProfiles>["settings"],
  source: AgentProfile | undefined,
  savedSource: AgentProfile | undefined,
  labels: { removed: string; changed: string; unavailable: string; readOnly: string },
) {
  if (!settings.ready) return { canSave: false, message: labels.unavailable };
  if (!settings.canManage) return { canSave: false, message: labels.readOnly };
  if (source && !savedSource) return { canSave: false, message: labels.removed };
  if (source && !equal(source, savedSource)) return { canSave: false, message: labels.changed };
  return { canSave: true, message: undefined };
}

interface ProfileRosterProps {
  settings: ReturnType<typeof useAgentProfiles>["settings"];
  unavailableLabel: string;
  readOnlyLabel: string;
  showSearch: boolean;
  searchQuery: string;
  onSearchChange: (value: string) => void;
  children: ReactNode;
}

function ProfileRoster({
  settings,
  unavailableLabel,
  readOnlyLabel,
  showSearch,
  searchQuery,
  onSearchChange,
  children,
}: ProfileRosterProps) {
  const { t } = useTranslation();
  const handleRetry = useCallback(() => void settings.retry(), [settings]);
  if (!settings.ready) {
    return (
      <SettingsSection testID="agent-profiles-section">
        <div className="flex items-center gap-2 text-sm">
          <span role="status">{getRosterStatus(settings, unavailableLabel, t)}</span>
          {settings.readError && !settings.inaccessible ? (
            <Button variant="outline" size="sm" onClick={handleRetry}>
              {t("settings.host.configRead.retry")}
            </Button>
          ) : null}
        </div>
      </SettingsSection>
    );
  }
  return (
    <SettingsSection testID="agent-profiles-section">
      {settings.canManage ? null : <p role="status">{readOnlyLabel}</p>}
      {showSearch ? (
        <div className="max-w-[320px]" data-testid="agent-profiles-toolbar">
          <SearchField
            value={searchQuery}
            onChangeText={onSearchChange}
            placeholder={t("settings.host.agentProfiles.searchPlaceholder")}
            size="sm"
            clearOnEscape
            clearAccessibilityLabel={t("settings.host.agentProfiles.clearSearch")}
            testID="agent-profiles-search-input"
          />
        </div>
      ) : null}
      {children}
    </SettingsSection>
  );
}

/**
 * The open form owns a snapshot of its source. The roster can update independently without
 * replacing the draft, including when the source disappears or the presentation changes.
 */
export function AgentProfilesPage({ serverId }: { serverId: string }): ReactElement {
  const { t } = useTranslation();
  const isCompact = useIsCompactFormFactor();
  const toast = useToast();
  const { profiles: entries, settings, mutateSettingsProfiles } = useAgentProfiles(serverId);
  const { entries: providerEntries } = useProvidersSnapshot(serverId, { cwd: null });
  const profiles = entries ?? EMPTY_PROFILES;
  const modelRef = useRef<AgentProfileFormModel | null>(null);
  const transition = useProfileTransition(modelRef);
  const [activeEdit, setActiveEdit] = useState<ActiveEdit | null>(null);
  const [searchQuery, setSearchQuery] = useState("");
  const [isMutating, setIsMutating] = useState(false);
  const writeInProgress = useRef(false);
  const pageContainerRef = useRef<HTMLDivElement | null>(null);
  const returnFocusRef = useRef<HTMLElement | null>(null);
  const [pageWidth, setPageWidth] = useState(DOCKED_DRAWER_MIN_PAGE_WIDTH);

  useEffect(() => {
    const element = pageContainerRef.current;
    if (!element) return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry) setPageWidth(entry.contentRect.width);
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  // Keep drafts through transport loss. A refused or revoked read clears the form and the roster.
  useEffect(() => {
    if (settings.inaccessible) {
      setActiveEdit(null);
      setSearchQuery("");
    }
  }, [settings.inaccessible]);

  const openEdit = settings.inaccessible ? null : activeEdit;
  const mode = openEdit?.mode;
  const source = openEdit?.mode === "edit" ? openEdit.profile : undefined;
  const sourceId = source?.id;
  const editingIndex = profiles.findIndex((entry) => entry.id === sourceId);
  const canWrite = settings.ready && settings.canManage;
  const unavailableLabel = t("settings.host.agentProfiles.unavailable");
  const readOnlyLabel = t("settings.host.agentProfiles.readOnly", {
    defaultValue: "You have read-only access to these profiles.",
  });
  const removedLabel = t("settings.host.agentProfiles.sourceRemoved", {
    defaultValue: "This profile was removed on the host. Your draft is still here.",
  });
  const changedLabel = t("settings.host.agentProfiles.sourceChanged", {
    defaultValue: "This profile changed on the host. Your draft is still here.",
  });
  const editorStatus = getEditorStatus(settings, source, profiles[editingIndex], {
    removed: removedLabel,
    changed: changedLabel,
    unavailable: unavailableLabel,
    readOnly: readOnlyLabel,
  });

  const restoreFocus = useCallback((profileId?: string) => {
    const returnTo = returnFocusRef.current;
    window.requestAnimationFrame(() => {
      const page = pageContainerRef.current;
      if (!page) return;
      const row = profileId
        ? page.querySelector<HTMLElement>(
            `[data-testid="agent-profile-row-${CSS.escape(profileId)}"]`,
          )
        : null;
      const add = page.querySelector<HTMLElement>('[data-testid="agent-profiles-add-button"]');
      const target = row ?? (returnTo?.isConnected ? returnTo : add);
      target?.focus({ preventScroll: true });
    });
  }, []);

  const closeEditor = useCallback(
    (profileId = sourceId) => {
      setActiveEdit(null);
      restoreFocus(profileId);
    },
    [restoreFocus, sourceId],
  );

  const showDraft = useCallback(
    (edit: ActiveEdit) => {
      if (!openEdit) {
        const focused = document.activeElement;
        returnFocusRef.current = focused instanceof HTMLElement ? focused : null;
      }
      setActiveEdit(edit);
    },
    [openEdit],
  );

  const handleOpenEdit = useCallback(
    (profile: AgentProfile) => {
      if (writeInProgress.current || sourceId === profile.id) return;
      void transition(() => showDraft({ mode: "edit", profile }));
    },
    [showDraft, sourceId, transition],
  );

  const handleOpenAdd = useCallback(() => {
    if (!canWrite || writeInProgress.current || mode === "create") return;
    void transition(() => showDraft({ mode: "create", id: generateAgentProfileId() }));
  }, [canWrite, mode, showDraft, transition]);

  const handleClose = useCallback(() => {
    if (!writeInProgress.current) void transition(() => closeEditor());
  }, [closeEditor, transition]);

  const persist = useCallback(
    async (update: AgentProfileListUpdater) => {
      const result = await mutateSettingsProfiles(update);
      if (!result) throw new Error(unavailableLabel);
      return result;
    },
    [mutateSettingsProfiles, unavailableLabel],
  );

  const writeRoster = useCallback(
    async (update: AgentProfileListUpdater, onWritten?: (written: AgentProfile[]) => void) => {
      if (!canWrite || writeInProgress.current) return;
      writeInProgress.current = true;
      setIsMutating(true);
      const model = modelRef.current;
      model?.setSubmitting(true);
      try {
        const written = await persist(update);
        onWritten?.(written);
      } catch (error) {
        const detail = toErrorMessage(error);
        const title = t("common.errors.unableToSave");
        toast.error(detail ? `${title}: ${detail}` : title);
      } finally {
        model?.setSubmitting(false);
        writeInProgress.current = false;
        setIsMutating(false);
      }
    },
    [canWrite, persist, t, toast],
  );

  // The queue calls this with the authoritative list available at the moment of the write.
  const requireSource = useCallback(
    (current: readonly AgentProfile[], expected: AgentProfile) => {
      const index = current.findIndex((entry) => entry.id === expected.id);
      if (index < 0) throw new Error(removedLabel);
      if (!equal(current[index], expected)) throw new Error(changedLabel);
      return index;
    },
    [changedLabel, removedLabel],
  );

  const handleSave = useCallback(
    async (value: AgentProfileValue) => {
      if (!editorStatus.canSave || writeInProgress.current) {
        throw new Error(editorStatus.message ?? unavailableLabel);
      }
      const id = openEdit?.mode === "create" ? openEdit.id : sourceId;
      if (!id) throw new Error(unavailableLabel);

      let alreadySaved = false;
      const written = await mutateSettingsProfiles((current) => {
        if (!source) {
          const created = { id, ...value };
          const existing = findProfile(current, id);
          if (!existing) return [...current, created];
          // A disconnected client might lose the acknowledgement after creation persisted.
          // An explicit retry reuses the draft's ID, so it cannot create a second entry.
          if (!equal(existing, created)) throw new Error(changedLabel);
          alreadySaved = true;
          return null;
        }
        const index = requireSource(current, source);
        const next = [...current];
        // Spread the authoritative entry to keep opaque values. Explicitly replace optional
        // fields owned by the form so clearing one still clears it on disk.
        next[index] = {
          ...source,
          ...value,
          icon: value.icon,
          color: value.color,
          model: value.model,
          modeId: value.modeId,
          thinkingOptionId: value.thinkingOptionId,
          featureValues: value.featureValues,
          notes: value.notes,
          systemPrompt: value.systemPrompt,
        };
        return next;
      });
      if (!written && !alreadySaved) throw new Error(unavailableLabel);
      closeEditor(id);
    },
    [
      changedLabel,
      closeEditor,
      editorStatus,
      mutateSettingsProfiles,
      openEdit,
      requireSource,
      source,
      sourceId,
      unavailableLabel,
    ],
  );

  const handleDuplicate = useCallback(
    (profile: AgentProfile) => {
      if (!canWrite || writeInProgress.current) return;
      void transition((unchanged) => {
        const id = generateAgentProfileId();
        const model = modelRef.current;
        const revision = model?.getState().draftRevision;
        const sameDraft = () =>
          modelRef.current === model && model?.getState().draftRevision === revision;
        if (!unchanged()) return;
        void writeRoster(
          (current) => {
            if (!sameDraft()) return null;
            const index = requireSource(current, profile);
            const name = buildDuplicateName(
              profile.name,
              current,
              t("settings.host.agentProfiles.copySuffix"),
            );
            const next = [...current];
            next.splice(index + 1, 0, { ...profile, id, name });
            return next;
          },
          (written) => {
            const copy = findProfile(written, id);
            if (copy && sameDraft()) showDraft({ mode: "edit", profile: copy });
          },
        );
      });
    },
    [canWrite, requireSource, showDraft, t, transition, writeRoster],
  );

  const handleRemove = useCallback(
    async (profile: AgentProfile) => {
      if (!canWrite || writeInProgress.current || modelRef.current?.getState().isSubmitting) return;
      const model = modelRef.current;
      const revision = model?.getState().draftRevision;
      const confirmed = await confirmProfileAction({
        title: t("settings.host.agentProfiles.removeConfirmTitle"),
        message: t("settings.host.agentProfiles.removeConfirmMessage", { name: profile.name }),
        confirmLabel: t("settings.host.agentProfiles.remove"),
        cancelLabel: t("common.actions.cancel"),
        destructive: true,
      });
      if (!confirmed || modelRef.current !== model || model?.getState().draftRevision !== revision)
        return;
      let removedIndex = -1;
      await writeRoster(
        (current) => {
          removedIndex = requireSource(current, profile);
          return removeAgentProfileById(current, profile.id);
        },
        (written) => {
          const surviving = written[removedIndex] ?? written[removedIndex - 1];
          if (sourceId === profile.id) closeEditor(surviving?.id);
          else if (!openEdit) restoreFocus(surviving?.id);
        },
      );
    },
    [canWrite, closeEditor, openEdit, requireSource, restoreFocus, sourceId, t, writeRoster],
  );

  const handleMove = useCallback(
    (index: number, offset: number | "top") => {
      const id = profiles[index]?.id;
      if (!id) return;
      void writeRoster((current) => {
        const position = current.findIndex((entry) => entry.id === id);
        if (position < 0) return null;
        const destination = offset === "top" ? 0 : position + offset;
        if (destination < 0 || destination >= current.length || destination === position)
          return null;
        return moveArrayItem(current, position, destination);
      });
    },
    [profiles, writeRoster],
  );

  const handleReorder = useCallback(
    (ordered: AgentProfile[]) => {
      void writeRoster((current) => {
        // Reorder the fresh entries. A different remote roster/order requires a fresh drag.
        if (
          !equal(
            current.map((entry) => entry.id),
            profiles.map((entry) => entry.id),
          )
        ) {
          throw new Error(changedLabel);
        }
        const byId = new Map(current.map((entry) => [entry.id, entry]));
        return ordered.map((entry) => byId.get(entry.id) ?? entry);
      });
    },
    [changedLabel, profiles, writeRoster],
  );

  const filteredProfiles = useMemo(
    () => profiles.filter((profile) => matchesProfileQuery(profile, providerEntries, searchQuery)),
    [profiles, providerEntries, searchQuery],
  );
  const isFiltering = searchQuery.trim().length > 0;
  const useDrawer = !isCompact;
  const disabled = !canWrite || isMutating;
  const drawerOverlay = useDrawer && Boolean(openEdit) && pageWidth < DOCKED_DRAWER_MIN_PAGE_WIDTH;

  const handleMoveTop = useCallback((index: number) => handleMove(index, "top"), [handleMove]);
  const handleMoveUp = useCallback((index: number) => handleMove(index, -1), [handleMove]);
  const handleMoveDown = useCallback((index: number) => handleMove(index, 1), [handleMove]);

  const renderProfileRow = useCallback(
    (entry: AgentProfile, index: number, listLength: number, sortable?: SortableItemProps) => {
      const masterIndex = profiles.findIndex((profile) => profile.id === entry.id);
      return (
        <AgentProfileRow
          key={entry.id}
          profile={entry}
          serverId={serverId}
          entries={providerEntries}
          index={masterIndex}
          count={profiles.length}
          isFirst={masterIndex === 0}
          isLast={masterIndex === profiles.length - 1 || index === listLength - 1}
          disabled={disabled}
          variant={isCompact ? "stacked" : "table"}
          selected={useDrawer && sourceId === entry.id}
          sortable={disabled ? undefined : sortable}
          onEdit={handleOpenEdit}
          onDuplicate={handleDuplicate}
          onMoveToTop={handleMoveTop}
          onMoveUp={handleMoveUp}
          onMoveDown={handleMoveDown}
          onRemove={handleRemove}
        />
      );
    },
    [
      disabled,
      handleDuplicate,
      handleMoveDown,
      handleMoveTop,
      handleMoveUp,
      handleOpenEdit,
      handleRemove,
      isCompact,
      profiles,
      providerEntries,
      serverId,
      sourceId,
      useDrawer,
    ],
  );

  const getProfileId = useCallback((entry: AgentProfile) => entry.id, []);
  const renderSortableItem = useCallback(
    (entry: AgentProfile, sortable: SortableItemProps) =>
      renderProfileRow(entry, profiles.indexOf(entry), profiles.length, sortable),
    [profiles, renderProfileRow],
  );
  const handleDuplicateFromEditor = useCallback(() => {
    if (source) handleDuplicate(source);
  }, [handleDuplicate, source]);
  const handleRemoveFromEditor = useCallback(() => {
    if (source) void handleRemove(source);
  }, [handleRemove, source]);
  const handleSelectPrev = useCallback(() => {
    const prev = profiles[editingIndex - 1];
    if (prev) handleOpenEdit(prev);
  }, [editingIndex, handleOpenEdit, profiles]);
  const handleSelectNext = useCallback(() => {
    const next = profiles[editingIndex + 1];
    if (next) handleOpenEdit(next);
  }, [editingIndex, handleOpenEdit, profiles]);
  const contentPadding = useMemo(
    () => (drawerOverlay ? { paddingRight: AGENT_PROFILE_DRAWER_WIDTH + 24 } : undefined),
    [drawerOverlay],
  );
  const canActOnSource = Boolean(source) && editorStatus.canSave;
  const roster = (
    <AgentProfilesBody
      profiles={profiles}
      filteredProfiles={filteredProfiles}
      isFiltering={isFiltering}
      isCompact={isCompact}
      isMutating={disabled}
      searchQuery={searchQuery}
      getKey={getProfileId}
      onReorder={handleReorder}
      renderSortableItem={renderSortableItem}
      renderProfileRow={renderProfileRow}
      onAdd={handleOpenAdd}
    />
  );

  return (
    <div ref={pageContainerRef} className="relative flex min-h-0 flex-1 flex-row">
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div
          className="mx-auto flex w-full max-w-[960px] flex-col gap-5 px-6 pt-6 pb-8"
          style={contentPadding}
        >
          <div className="flex flex-row items-start justify-between gap-4">
            <p className="text-sm text-muted-foreground" data-testid="agent-profiles-description">
              {t("settings.host.agentProfiles.sectionDescription")}
            </p>
            <Button
              size="sm"
              onClick={handleOpenAdd}
              disabled={disabled}
              aria-label={t("settings.host.agentProfiles.addProfileTitle")}
              data-testid="agent-profiles-add-button"
            >
              <Plus />
              {t("settings.host.agentProfiles.newProfile")}
            </Button>
          </div>
          <ProfileRoster
            settings={settings}
            unavailableLabel={unavailableLabel}
            readOnlyLabel={readOnlyLabel}
            showSearch={profiles.length >= 2 || isFiltering}
            searchQuery={searchQuery}
            onSearchChange={setSearchQuery}
          >
            {roster}
          </ProfileRoster>
        </div>
      </div>
      {openEdit ? (
        <ProfileEditor
          key={sourceId ?? "create"}
          compact={isCompact}
          serverId={serverId}
          mode={openEdit.mode}
          profile={source}
          overlay={drawerOverlay}
          modelRef={modelRef}
          onClose={handleClose}
          onSave={handleSave}
          canWrite={editorStatus.canSave}
          status={editorStatus.message}
          onDuplicate={canActOnSource ? handleDuplicateFromEditor : undefined}
          onRemove={canActOnSource ? handleRemoveFromEditor : undefined}
          onSelectPrev={handleSelectPrev}
          onSelectNext={handleSelectNext}
          canSelectPrev={editingIndex > 0}
          canSelectNext={editingIndex >= 0 && editingIndex < profiles.length - 1}
        />
      ) : null}
    </div>
  );
}

type ProfileEditorProps = Omit<ComponentProps<typeof AgentProfileDrawer>, "session"> & {
  compact: boolean;
  modelRef: ProfileModelRef;
  onSave: (value: AgentProfileValue) => Promise<void>;
};

function ProfileEditor({ compact, modelRef, onSave, ...props }: ProfileEditorProps) {
  const session = useAgentProfileFormSession({ ...props, onSave });
  useEffect(() => {
    const frame = window.requestAnimationFrame(() => {
      const editor = compact ? "agent-profile-edit-modal" : "agent-profile-drawer";
      document
        .querySelector<HTMLElement>(
          `[data-testid="${editor}"] [data-testid="agent-profile-name-input"]`,
        )
        ?.focus({ preventScroll: true });
    });
    return () => window.cancelAnimationFrame(frame);
  }, [compact, props.overlay]);
  return (
    <>
      <ProfileRouteGuard model={session.model} modelRef={modelRef} />
      {compact ? (
        <AgentProfileModal {...props} session={session} visible />
      ) : (
        <AgentProfileDrawer {...props} session={session} />
      )}
    </>
  );
}
