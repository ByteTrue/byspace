import { useCallback, useEffect, useMemo, useRef, useState, type ReactElement } from "react";
import { Plus, Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { AgentProfile } from "@/protocol/messages";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { SettingsAddRow, SettingsCard, SettingsSection } from "@/components/settings";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useToast } from "@/contexts/toast-context";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { Button } from "@/ui/button";
import { confirmDialog } from "@/utils/confirm-dialog";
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
import { useProfileTransition, type ProfileModelRef } from "./profile-route-guard";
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
import { AgentProfileEditModal } from "./agent-profile-edit-modal";
import { AgentProfileRow } from "./agent-profile-row";

const DOCKED_DRAWER_MIN_PAGE_WIDTH = 960;

type ActiveEdit = { mode: "create" } | { mode: "edit"; profileId: string } | null;

interface AgentProfilesSectionProps {
  serverId: string;
  hideHeader?: boolean;
  activeEdit?: ActiveEdit;
  modelRef?: ProfileModelRef;
  onActiveEditChange?: (next: ActiveEdit) => void;
  presentation?: "modal" | "drawer";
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
  hideHeader: boolean;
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
  hideHeader,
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
      {isCompact && !hideHeader ? (
        <SettingsAddRow
          label={t("settings.host.agentProfiles.newProfile")}
          onPress={onAdd}
          disabled={isMutating}
          separated={rows.length > 0}
          testID="agent-profiles-add-row"
        />
      ) : null}
    </SettingsCard>
  );
}

export function AgentProfilesSection({
  serverId,
  hideHeader = false,
  activeEdit: controlledEdit,
  modelRef: controlledModelRef,
  onActiveEditChange,
  presentation = "modal",
}: AgentProfilesSectionProps): ReactElement {
  const { t } = useTranslation();
  const isCompact = useIsCompactFormFactor();
  const toast = useToast();
  const { profiles: profileEntries, mutateProfiles } = useAgentProfiles(serverId);
  const { entries: providerEntries } = useProvidersSnapshot(serverId, { cwd: null });
  const profiles = useMemo<AgentProfile[]>(() => profileEntries ?? [], [profileEntries]);

  const localModelRef = useRef<AgentProfileFormModel | null>(null);
  const modelRef = controlledModelRef ?? localModelRef;
  const transition = useProfileTransition(modelRef);
  const [uncontrolledEdit, setUncontrolledEdit] = useState<ActiveEdit>(null);
  const activeEdit = controlledEdit !== undefined ? controlledEdit : uncontrolledEdit;
  const setActiveEdit = useCallback(
    (next: ActiveEdit) => {
      if (onActiveEditChange) {
        onActiveEditChange(next);
      } else {
        setUncontrolledEdit(next);
      }
    },
    [onActiveEditChange],
  );

  const [isMutating, setIsMutating] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");

  const editingProfile = useMemo(() => {
    if (activeEdit?.mode !== "edit") {
      return undefined;
    }
    return profiles.find((entry) => entry.id === activeEdit.profileId);
  }, [activeEdit, profiles]);

  const filteredProfiles = useMemo(
    () => profiles.filter((profile) => matchesProfileQuery(profile, providerEntries, searchQuery)),
    [profiles, providerEntries, searchQuery],
  );

  const isFiltering = searchQuery.trim().length > 0;
  const showSearch = profiles.length >= 2 || isFiltering;
  const useTableVariant = !isCompact;

  const persistProfiles = useCallback(
    async (updater: AgentProfileListUpdater) => {
      setIsMutating(true);
      try {
        return await mutateProfiles(updater);
      } catch (err) {
        const detail = toErrorMessage(err);
        toast.error(
          detail
            ? `${t("common.errors.unableToSave")}: ${detail}`
            : t("common.errors.unableToSave"),
        );
        throw err;
      } finally {
        setIsMutating(false);
      }
    },
    [mutateProfiles, t, toast],
  );

  const handleOpenAdd = useCallback(() => {
    if (activeEdit?.mode !== "create") void transition(() => setActiveEdit({ mode: "create" }));
  }, [activeEdit, setActiveEdit, transition]);

  const handleOpenEdit = useCallback(
    (profile: AgentProfile) => {
      if (activeEdit?.mode === "edit" && activeEdit.profileId === profile.id) return;
      void transition(() => setActiveEdit({ mode: "edit", profileId: profile.id }));
    },
    [activeEdit, setActiveEdit, transition],
  );

  const handleCloseModal = useCallback(() => {
    void transition(() => setActiveEdit(null));
  }, [setActiveEdit, transition]);

  const handleSaveModal = useCallback(
    async (value: AgentProfileValue) => {
      const written = await persistProfiles((current) => {
        if (activeEdit?.mode === "edit") {
          return current.map((entry) =>
            entry.id === activeEdit.profileId ? { id: entry.id, ...value } : entry,
          );
        }
        const id = generateAgentProfileId();
        return [...current, { id, ...value }];
      });
      if (written) setActiveEdit(null);
    },
    [activeEdit, persistProfiles, setActiveEdit],
  );

  const handleDuplicate = useCallback(
    (profile: AgentProfile) => {
      const nextId = generateAgentProfileId();
      const duplicate = async (unchanged: () => boolean) => {
        try {
          const written = await persistProfiles((current) => {
            const index = current.findIndex((entry) => entry.id === profile.id);
            const copyName = buildDuplicateName(
              profile.name,
              current,
              t("settings.host.agentProfiles.copySuffix"),
            );
            const clone: AgentProfile = {
              ...profile,
              id: nextId,
              name: copyName,
              ...(profile.options ? { options: { ...profile.options } } : {}),
              ...(profile.featureValues ? { featureValues: { ...profile.featureValues } } : {}),
            };
            if (index < 0) {
              return [...current, clone];
            }
            const next = [...current];
            next.splice(index + 1, 0, clone);
            return next;
          });
          if (written && unchanged()) setActiveEdit({ mode: "edit", profileId: nextId });
        } catch {
          // persistProfiles reports the toast.
        }
      };
      void transition(duplicate);
    },
    [persistProfiles, setActiveEdit, t, transition],
  );

  const handleMoveToTop = useCallback(
    (index: number) => {
      if (index <= 0 || index >= profiles.length) {
        return;
      }
      const targetId = profiles[index]?.id;
      if (!targetId) {
        return;
      }
      void persistProfiles((current) => {
        const currentIndex = current.findIndex((entry) => entry.id === targetId);
        if (currentIndex <= 0) {
          return [...current];
        }
        return moveArrayItem(current, currentIndex, 0);
      }).catch(() => undefined);
    },
    [persistProfiles, profiles],
  );

  const handleMoveUp = useCallback(
    (index: number) => {
      if (index <= 0) {
        return;
      }
      const targetId = profiles[index]?.id;
      if (!targetId) {
        return;
      }
      void persistProfiles((current) => {
        const currentIndex = current.findIndex((entry) => entry.id === targetId);
        if (currentIndex <= 0) {
          return [...current];
        }
        return moveArrayItem(current, currentIndex, currentIndex - 1);
      }).catch(() => undefined);
    },
    [persistProfiles, profiles],
  );

  const handleMoveDown = useCallback(
    (index: number) => {
      if (index < 0 || index >= profiles.length - 1) {
        return;
      }
      const targetId = profiles[index]?.id;
      if (!targetId) {
        return;
      }
      void persistProfiles((current) => {
        const currentIndex = current.findIndex((entry) => entry.id === targetId);
        if (currentIndex < 0 || currentIndex >= current.length - 1) {
          return [...current];
        }
        return moveArrayItem(current, currentIndex + 1, currentIndex);
      }).catch(() => undefined);
    },
    [persistProfiles, profiles],
  );

  const handleReorder = useCallback(
    (nextItems: AgentProfile[]) => {
      void persistProfiles(() => nextItems).catch(() => undefined);
    },
    [persistProfiles],
  );

  const handleRemove = useCallback(
    (profile: AgentProfile) => {
      // The named removal prompt already authorizes discarding this profile.
      if (modelRef.current?.getState().isSubmitting) return;
      const confirmAndRemove = async () => {
        const confirmed = await confirmDialog({
          title: t("settings.host.agentProfiles.removeConfirmTitle"),
          message: t("settings.host.agentProfiles.removeConfirmMessage", { name: profile.name }),
          confirmLabel: t("settings.host.agentProfiles.remove"),
          cancelLabel: t("common.actions.cancel"),
          destructive: true,
        });
        if (!confirmed || modelRef.current?.getState().isSubmitting) {
          return;
        }
        try {
          await persistProfiles((current) => removeAgentProfileById(current, profile.id));
          if (activeEdit?.mode === "edit" && activeEdit.profileId === profile.id) {
            setActiveEdit(null);
          }
        } catch {
          // persistProfiles already surfaced the error toast.
        }
      };
      void confirmAndRemove();
    },
    [activeEdit, modelRef, persistProfiles, setActiveEdit, t],
  );

  const handleRemoveById = useCallback(
    (profileId: string) => {
      const target = profiles.find((entry) => entry.id === profileId);
      if (target) {
        handleRemove(target);
      }
    },
    [handleRemove, profiles],
  );

  const getKey = useCallback((entry: AgentProfile) => entry.id, []);

  const renderProfileRow = useCallback(
    (
      entry: AgentProfile,
      index: number,
      listLength: number,
      sortable?: SortableItemProps,
    ): ReactElement => {
      const masterIndex = profiles.findIndex((candidate) => candidate.id === entry.id);
      const effectiveIndex = masterIndex >= 0 ? masterIndex : index;
      const selected =
        presentation === "drawer" &&
        activeEdit?.mode === "edit" &&
        activeEdit.profileId === entry.id;
      return (
        <AgentProfileRow
          key={entry.id}
          profile={entry}
          serverId={serverId}
          entries={providerEntries}
          index={effectiveIndex}
          count={profiles.length}
          isFirst={effectiveIndex === 0}
          isLast={effectiveIndex === profiles.length - 1 || index === listLength - 1}
          disabled={isMutating}
          variant={useTableVariant ? "table" : "stacked"}
          selected={selected}
          sortable={sortable}
          onEdit={handleOpenEdit}
          onDuplicate={handleDuplicate}
          onMoveToTop={handleMoveToTop}
          onMoveUp={handleMoveUp}
          onMoveDown={handleMoveDown}
          onRemove={handleRemove}
        />
      );
    },
    [
      activeEdit,
      handleDuplicate,
      handleMoveDown,
      handleMoveToTop,
      handleMoveUp,
      handleOpenEdit,
      handleRemove,
      isMutating,
      presentation,
      profiles,
      providerEntries,
      serverId,
      useTableVariant,
    ],
  );

  const renderSortableItem = useCallback(
    (entry: AgentProfile, sortable: SortableItemProps): ReactElement => {
      const index = profiles.findIndex((candidate) => candidate.id === entry.id);
      return renderProfileRow(entry, index >= 0 ? index : 0, profiles.length, sortable);
    },
    [profiles, renderProfileRow],
  );

  const body = (
    <AgentProfilesBody
      profiles={profiles}
      filteredProfiles={filteredProfiles}
      isFiltering={isFiltering}
      isCompact={isCompact}
      hideHeader={hideHeader}
      isMutating={isMutating}
      searchQuery={searchQuery}
      getKey={getKey}
      onReorder={handleReorder}
      renderSortableItem={renderSortableItem}
      renderProfileRow={renderProfileRow}
      onAdd={handleOpenAdd}
    />
  );

  return (
    <SettingsSection
      title={hideHeader ? undefined : t("settings.host.agentProfiles.sectionTitle")}
      description={hideHeader ? undefined : t("settings.host.agentProfiles.sectionDescription")}
      testID="agent-profiles-section"
    >
      {showSearch ? (
        <div
          className="flex flex-row items-center justify-between gap-2.5 pb-2.5"
          data-testid="agent-profiles-toolbar"
        >
          <div className="max-w-[320px] flex-1">
            <SearchField
              value={searchQuery}
              onChangeText={setSearchQuery}
              placeholder={t("settings.host.agentProfiles.searchPlaceholder")}
              size="sm"
              clearOnEscape
              clearAccessibilityLabel={t("settings.host.agentProfiles.clearSearch")}
              testID="agent-profiles-search-input"
            />
          </div>
          {!hideHeader ? (
            <Button
              size="sm"
              onClick={handleOpenAdd}
              disabled={isMutating}
              aria-label={t("settings.host.agentProfiles.addProfileTitle")}
              data-testid="agent-profiles-add-button"
            >
              <Plus />
              {t("settings.host.agentProfiles.newProfile")}
            </Button>
          ) : null}
        </div>
      ) : null}
      {body}
      {presentation === "modal" && activeEdit ? (
        <AgentProfileEditModal
          key={editingProfile?.id ?? "create"}
          modelRef={modelRef}
          serverId={serverId}
          visible={activeEdit !== null}
          mode={activeEdit?.mode ?? "create"}
          profile={editingProfile}
          onClose={handleCloseModal}
          onSave={handleSaveModal}
          onRemove={handleRemoveById}
        />
      ) : null}
    </SettingsSection>
  );
}

interface AgentProfilesPageProps {
  serverId: string;
}

/**
 * Full-height host settings page for agent profiles: pairs the roster table on the left with a
 * right-hand inspector drawer on desktop, and falls back to the modal sheet on compact layouts.
 */
export function AgentProfilesPage({ serverId }: AgentProfilesPageProps): ReactElement {
  const { t } = useTranslation();
  const isCompact = useIsCompactFormFactor();
  const toast = useToast();
  const { profiles: profileEntries, mutateProfiles } = useAgentProfiles(serverId);
  const profiles = useMemo<AgentProfile[]>(() => profileEntries ?? [], [profileEntries]);

  const modelRef = useRef<AgentProfileFormModel | null>(null);
  const transition = useProfileTransition(modelRef);
  const [activeEdit, setActiveEdit] = useState<ActiveEdit>(null);
  const pageContainerRef = useRef<HTMLDivElement | null>(null);
  const [pageWidth, setPageWidth] = useState(0);

  useEffect(() => {
    const element = pageContainerRef.current;
    if (!element || typeof ResizeObserver === "undefined") {
      return;
    }
    setPageWidth(element.getBoundingClientRect().width);
    const observer = new ResizeObserver((entries) => {
      const next = entries[0]?.contentRect.width;
      if (typeof next === "number") {
        setPageWidth(next);
      }
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const editingIndex = useMemo(() => {
    if (activeEdit?.mode !== "edit") {
      return -1;
    }
    return profiles.findIndex((entry) => entry.id === activeEdit.profileId);
  }, [activeEdit, profiles]);

  const editingProfile = editingIndex >= 0 ? profiles[editingIndex] : undefined;

  useEffect(() => {
    if (activeEdit?.mode === "edit" && !editingProfile) {
      setActiveEdit(null);
    }
  }, [activeEdit, editingProfile]);

  const useDrawer = !isCompact;
  const drawerVisible =
    useDrawer && activeEdit !== null && (activeEdit.mode === "create" || Boolean(editingProfile));
  const dockDrawer = pageWidth === 0 || pageWidth >= DOCKED_DRAWER_MIN_PAGE_WIDTH;

  const handleOpenAdd = useCallback(() => {
    if (activeEdit?.mode !== "create") void transition(() => setActiveEdit({ mode: "create" }));
  }, [activeEdit, transition]);

  const handleCloseDrawer = useCallback(() => {
    void transition(() => setActiveEdit(null));
  }, [transition]);

  const handleSaveDrawer = useCallback(
    async (value: AgentProfileValue) => {
      const written = await mutateProfiles((current) => {
        if (activeEdit?.mode === "edit") {
          return current.map((entry) =>
            entry.id === activeEdit.profileId ? { id: entry.id, ...value } : entry,
          );
        }
        const id = generateAgentProfileId();
        return [...current, { id, ...value }];
      });
      if (written) {
        setActiveEdit(null);
      }
    },
    [activeEdit, mutateProfiles],
  );

  const handleDuplicateFromDrawer = useCallback(
    (profileId: string) => {
      const target = profiles.find((entry) => entry.id === profileId);
      if (!target) {
        return;
      }
      const nextId = generateAgentProfileId();
      const duplicate = async (unchanged: () => boolean) => {
        try {
          const written = await mutateProfiles((current) => {
            const index = current.findIndex((entry) => entry.id === profileId);
            const copyName = buildDuplicateName(
              target.name,
              current,
              t("settings.host.agentProfiles.copySuffix"),
            );
            const clone: AgentProfile = {
              ...target,
              id: nextId,
              name: copyName,
              ...(target.options ? { options: { ...target.options } } : {}),
              ...(target.featureValues ? { featureValues: { ...target.featureValues } } : {}),
            };
            if (index < 0) {
              return [...current, clone];
            }
            const next = [...current];
            next.splice(index + 1, 0, clone);
            return next;
          });
          if (written && unchanged()) {
            setActiveEdit({ mode: "edit", profileId: nextId });
          }
        } catch (err) {
          const detail = toErrorMessage(err);
          toast.error(
            detail
              ? `${t("common.errors.unableToSave")}: ${detail}`
              : t("common.errors.unableToSave"),
          );
        }
      };
      void transition(duplicate);
    },
    [mutateProfiles, profiles, t, toast, transition],
  );

  const handleRemoveFromDrawer = useCallback(
    (profileId: string) => {
      const target = profiles.find((entry) => entry.id === profileId);
      if (!target) {
        return;
      }
      // The named removal prompt already authorizes discarding this profile.
      if (modelRef.current?.getState().isSubmitting) return;
      const confirmAndRemove = async () => {
        const confirmed = await confirmDialog({
          title: t("settings.host.agentProfiles.removeConfirmTitle"),
          message: t("settings.host.agentProfiles.removeConfirmMessage", { name: target.name }),
          confirmLabel: t("settings.host.agentProfiles.remove"),
          cancelLabel: t("common.actions.cancel"),
          destructive: true,
        });
        if (!confirmed || modelRef.current?.getState().isSubmitting) {
          return;
        }
        try {
          const written = await mutateProfiles((current) =>
            removeAgentProfileById(current, profileId),
          );
          if (written) {
            setActiveEdit((current) => (current === activeEdit ? null : current));
          }
        } catch (err) {
          const detail = toErrorMessage(err);
          toast.error(
            detail
              ? `${t("common.errors.unableToSave")}: ${detail}`
              : t("common.errors.unableToSave"),
          );
        }
      };
      void confirmAndRemove();
    },
    [activeEdit, mutateProfiles, profiles, t, toast],
  );

  const handleSelectPrev = useCallback(() => {
    if (editingIndex <= 0) {
      return;
    }
    const prev = profiles[editingIndex - 1];
    if (prev) {
      void transition(() => setActiveEdit({ mode: "edit", profileId: prev.id }));
    }
  }, [editingIndex, profiles, transition]);

  const handleSelectNext = useCallback(() => {
    if (editingIndex < 0 || editingIndex >= profiles.length - 1) {
      return;
    }
    const next = profiles[editingIndex + 1];
    if (next) {
      void transition(() => setActiveEdit({ mode: "edit", profileId: next.id }));
    }
  }, [editingIndex, profiles, transition]);

  const contentPaddingStyle = useMemo(
    () =>
      drawerVisible && !dockDrawer ? { paddingRight: AGENT_PROFILE_DRAWER_WIDTH + 24 } : undefined,
    [dockDrawer, drawerVisible],
  );

  return (
    <div ref={pageContainerRef} className="relative flex min-h-0 flex-1 flex-row">
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div
          className="mx-auto flex w-full max-w-[960px] flex-col gap-5 px-6 pt-6 pb-8"
          style={contentPaddingStyle}
        >
          <div className="flex flex-row items-start justify-between gap-4">
            <p className="text-sm text-muted-foreground" data-testid="agent-profiles-description">
              {t("settings.host.agentProfiles.sectionDescription")}
            </p>
            <Button
              size="sm"
              onClick={handleOpenAdd}
              aria-label={t("settings.host.agentProfiles.addProfileTitle")}
              data-testid="agent-profiles-add-button"
            >
              <Plus />
              {t("settings.host.agentProfiles.newProfile")}
            </Button>
          </div>
          <AgentProfilesSection
            serverId={serverId}
            hideHeader
            activeEdit={activeEdit}
            modelRef={modelRef}
            onActiveEditChange={setActiveEdit}
            presentation={useDrawer ? "drawer" : "modal"}
          />
        </div>
      </div>
      {drawerVisible && activeEdit ? (
        <AgentProfileDrawer
          key={editingProfile?.id ?? "create"}
          serverId={serverId}
          mode={activeEdit.mode}
          profile={editingProfile}
          overlay={!dockDrawer}
          modelRef={modelRef}
          onClose={handleCloseDrawer}
          onSave={handleSaveDrawer}
          onDuplicate={handleDuplicateFromDrawer}
          onRemove={handleRemoveFromDrawer}
          onSelectPrev={handleSelectPrev}
          onSelectNext={handleSelectNext}
          canSelectPrev={editingIndex > 0}
          canSelectNext={editingIndex >= 0 && editingIndex < profiles.length - 1}
        />
      ) : null}
    </div>
  );
}
