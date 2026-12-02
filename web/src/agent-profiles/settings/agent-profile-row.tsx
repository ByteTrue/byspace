import {
  useCallback,
  useMemo,
  type KeyboardEvent,
  type MouseEvent,
  type ReactElement,
} from "react";
import {
  ArrowDown,
  ArrowUp,
  ArrowUpToLine,
  Copy,
  Ellipsis,
  GripVertical,
  Trash2,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import type { AgentProfile } from "@/protocol/messages";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { Button } from "@/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { cn } from "cn";
import type { SortableItemProps } from "@/widgets/sortable-list";
import { ICON_SIZE } from "@/styles/theme";
import { AgentProfileGlyph } from "@/agent-profiles/internal/agent-profile-glyph";
import {
  buildAgentProfileRosterSummary,
  buildAgentProfileSummary,
} from "@/agent-profiles/internal/profile-summary";

interface AgentProfileRowProps {
  profile: AgentProfile;
  serverId: string;
  entries: readonly ProviderSnapshotEntry[] | undefined;
  index: number;
  count: number;
  isFirst: boolean;
  isLast: boolean;
  disabled: boolean;
  /** Desktop table layout renders Profile / Model / Defaults columns; compact renders a stacked row. */
  variant?: "table" | "stacked";
  selected?: boolean;
  sortable?: SortableItemProps;
  onEdit: (profile: AgentProfile) => void;
  onDuplicate: (profile: AgentProfile) => void;
  onMoveToTop: (index: number) => void;
  onMoveUp: (index: number) => void;
  onMoveDown: (index: number) => void;
  onRemove: (profile: AgentProfile) => void;
}

function stopClickPropagation(event: MouseEvent<HTMLElement>) {
  event.stopPropagation();
}

function ProfileActionsMenu({
  profileId,
  profileName,
  disabled,
  canReorder,
  canMakeDefault,
  hasSortable,
  isFirst,
  isLast,
  onDuplicate,
  onMoveToTop,
  onMoveUp,
  onMoveDown,
  onRemove,
}: {
  profileId: string;
  profileName: string;
  disabled: boolean;
  canReorder: boolean;
  canMakeDefault: boolean;
  hasSortable: boolean;
  isFirst: boolean;
  isLast: boolean;
  onDuplicate: () => void;
  onMoveToTop: () => void;
  onMoveUp: () => void;
  onMoveDown: () => void;
  onRemove: () => void;
}) {
  const { t } = useTranslation();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="icon-xs"
          disabled={disabled}
          onClick={stopClickPropagation}
          aria-label={t("settings.host.agentProfiles.moreActionsLabel", { name: profileName })}
          data-testid={`agent-profile-actions-${profileId}`}
        >
          <Ellipsis />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem
          onClick={onDuplicate}
          data-testid={`agent-profile-duplicate-${profileId}`}
        >
          <Copy />
          {t("settings.host.agentProfiles.duplicate")}
        </DropdownMenuItem>
        {canMakeDefault ? (
          <DropdownMenuItem
            onClick={onMoveToTop}
            data-testid={`agent-profile-make-default-${profileId}`}
          >
            <ArrowUpToLine />
            {t("settings.host.agentProfiles.makeDefault")}
          </DropdownMenuItem>
        ) : null}
        {canReorder && !hasSortable ? (
          <>
            <DropdownMenuItem
              onClick={onMoveUp}
              disabled={isFirst}
              data-testid={`agent-profile-move-up-${profileId}`}
            >
              <ArrowUp />
              {t("settings.host.agentProfiles.moveUp")}
            </DropdownMenuItem>
            <DropdownMenuItem
              onClick={onMoveDown}
              disabled={isLast}
              data-testid={`agent-profile-move-down-${profileId}`}
            >
              <ArrowDown />
              {t("settings.host.agentProfiles.moveDown")}
            </DropdownMenuItem>
          </>
        ) : null}
        <DropdownMenuSeparator />
        <DropdownMenuItem
          variant="destructive"
          onClick={onRemove}
          data-testid={`agent-profile-remove-${profileId}`}
        >
          <Trash2 />
          {t("settings.host.agentProfiles.remove")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function AgentProfileRow({
  profile,
  serverId,
  entries,
  index,
  count,
  isFirst,
  isLast,
  disabled,
  variant = "stacked",
  selected = false,
  sortable,
  onEdit,
  onDuplicate,
  onMoveToTop,
  onMoveUp,
  onMoveDown,
  onRemove,
}: AgentProfileRowProps): ReactElement {
  const handleEdit = useCallback(() => onEdit(profile), [onEdit, profile]);
  const handleDuplicate = useCallback(() => onDuplicate(profile), [onDuplicate, profile]);
  const handleMoveToTop = useCallback(() => onMoveToTop(index), [index, onMoveToTop]);
  const handleMoveUp = useCallback(() => onMoveUp(index), [index, onMoveUp]);
  const handleMoveDown = useCallback(() => onMoveDown(index), [index, onMoveDown]);
  const handleRemove = useCallback(() => onRemove(profile), [onRemove, profile]);
  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      if (disabled) {
        return;
      }
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        handleEdit();
      }
    },
    [disabled, handleEdit],
  );

  const canReorder = count > 1;
  const canMakeDefault = canReorder && !isFirst;

  const actionsMenu = useMemo(
    () => (
      <ProfileActionsMenu
        profileId={profile.id}
        profileName={profile.name}
        disabled={disabled}
        canReorder={canReorder}
        canMakeDefault={canMakeDefault}
        hasSortable={Boolean(sortable)}
        isFirst={isFirst}
        isLast={isLast}
        onDuplicate={handleDuplicate}
        onMoveToTop={handleMoveToTop}
        onMoveUp={handleMoveUp}
        onMoveDown={handleMoveDown}
        onRemove={handleRemove}
      />
    ),
    [
      canMakeDefault,
      canReorder,
      disabled,
      handleDuplicate,
      handleMoveDown,
      handleMoveToTop,
      handleMoveUp,
      handleRemove,
      isFirst,
      isLast,
      profile.id,
      profile.name,
      sortable,
    ],
  );

  if (variant === "table") {
    return (
      <AgentProfileTableRow
        profile={profile}
        serverId={serverId}
        entries={entries}
        isFirst={isFirst}
        disabled={disabled}
        selected={selected}
        sortable={sortable}
        onEdit={handleEdit}
        onKeyDown={handleKeyDown}
        actionsMenu={actionsMenu}
      />
    );
  }

  return (
    <AgentProfileStackedRow
      profile={profile}
      serverId={serverId}
      entries={entries}
      isFirst={isFirst}
      disabled={disabled}
      selected={selected}
      sortable={sortable}
      onEdit={handleEdit}
      onKeyDown={handleKeyDown}
      actionsMenu={actionsMenu}
    />
  );
}

interface RowLayoutProps {
  profile: AgentProfile;
  serverId: string;
  entries: readonly ProviderSnapshotEntry[] | undefined;
  isFirst: boolean;
  disabled?: boolean;
  selected: boolean;
  sortable?: SortableItemProps;
  onEdit: () => void;
  onKeyDown: (event: KeyboardEvent<HTMLDivElement>) => void;
  actionsMenu: ReactElement;
}

function AgentProfileTableRow({
  profile,
  serverId,
  entries,
  isFirst,
  disabled,
  selected,
  sortable,
  onEdit,
  onKeyDown,
  actionsMenu,
}: RowLayoutProps): ReactElement {
  const { t } = useTranslation();
  const formatFeatureCount = (countVal: number) =>
    countVal === 1
      ? t("settings.host.agentProfiles.featureCountOne", { count: countVal })
      : t("settings.host.agentProfiles.featureCount", { count: countVal });
  const roster = buildAgentProfileRosterSummary({
    profile,
    entries,
    formatFeatureCount,
    systemPromptLabel: t("settings.host.agentProfiles.systemPromptLabel"),
  });
  const modelLine = roster.modelLabel || roster.providerLabel;
  const rosterTags = roster.allTags
    .filter((tag) => tag.id !== "provider" && tag.id !== "model")
    .map((tag) => tag.label);
  const rosterNotes = profile.notes?.trim() || null;

  return (
    <div
      ref={sortable?.nodeRef}
      style={sortable?.style}
      role="button"
      tabIndex={disabled ? -1 : 0}
      onClick={disabled ? undefined : onEdit}
      onKeyDown={onKeyDown}
      aria-selected={selected}
      data-testid={`agent-profile-row-${profile.id}`}
      className={cn(
        "group relative flex flex-row items-center gap-3 px-3 py-2.5 text-left transition-colors hover:bg-accent/50",
        !isFirst && "border-t border-border",
        selected &&
          "before:absolute before:inset-y-1.5 before:left-0 before:w-0.5 before:rounded-full before:bg-foreground",
        sortable?.isDragging && "opacity-75",
      )}
    >
      {sortable ? (
        <div
          ref={sortable.handle.ref}
          {...sortable.handle.attributes}
          {...sortable.handle.listeners}
          onClick={stopClickPropagation}
          aria-label={t("settings.host.agentProfiles.dragToReorderLabel", {
            name: profile.name,
          })}
          data-testid={`agent-profile-drag-${profile.id}`}
          className="flex size-5 shrink-0 cursor-grab items-center justify-center rounded-sm text-muted-foreground opacity-40 group-hover:opacity-100"
        >
          <GripVertical size={ICON_SIZE.sm} />
        </div>
      ) : null}
      <div
        className="flex min-w-[160px] flex-[1.25] flex-row items-center gap-2.5"
        data-testid={`agent-profile-edit-${profile.id}`}
      >
        <div className="flex size-7 shrink-0 items-center justify-center rounded-md bg-muted">
          <AgentProfileGlyph
            icon={profile.icon}
            color={profile.color}
            provider={profile.provider}
            serverId={serverId}
            size={ICON_SIZE.sm}
          />
        </div>
        <div className="flex min-w-0 flex-1 flex-row items-center gap-1.5">
          <span className="truncate text-sm font-medium text-foreground">{profile.name}</span>
          {isFirst ? (
            <span
              className="shrink-0 rounded-sm bg-muted px-1.5 py-0.5 text-xs font-medium text-muted-foreground"
              data-testid={`agent-profile-default-badge-${profile.id}`}
            >
              {t("settings.host.agentProfiles.defaultBadge")}
            </span>
          ) : null}
        </div>
      </div>
      <div className="flex min-w-[140px] flex-1 flex-col gap-0.5">
        <span
          className="truncate text-sm text-foreground"
          data-testid={`agent-profile-model-${profile.id}`}
        >
          {modelLine}
        </span>
        {roster.modelLabel ? (
          <span className="truncate text-xs text-muted-foreground">{roster.providerLabel}</span>
        ) : null}
      </div>
      <div className="flex min-w-[140px] flex-[1.1] flex-col gap-0.5">
        {rosterTags.length > 0 ? (
          <div
            className="flex flex-row flex-wrap items-center gap-1"
            data-testid={`agent-profile-tags-${profile.id}`}
          >
            {rosterTags.map((tag) => (
              <span
                key={tag}
                className="rounded-sm bg-muted px-1.5 py-0.5 text-xs text-muted-foreground"
              >
                {tag}
              </span>
            ))}
          </div>
        ) : null}
        {rosterTags.length === 0 && !rosterNotes ? (
          <span className="text-xs text-muted-foreground">—</span>
        ) : null}
        {rosterNotes ? (
          <span
            className="truncate text-xs text-muted-foreground"
            data-testid={`agent-profile-notes-${profile.id}`}
          >
            {rosterNotes}
          </span>
        ) : null}
      </div>
      <div className="flex w-7 shrink-0 flex-row items-center justify-end">{actionsMenu}</div>
    </div>
  );
}

function AgentProfileStackedRow({
  profile,
  serverId,
  entries,
  isFirst,
  disabled,
  selected,
  sortable,
  onEdit,
  onKeyDown,
  actionsMenu,
}: RowLayoutProps): ReactElement {
  const { t } = useTranslation();
  const summary = buildAgentProfileSummary(profile, entries, {
    systemPromptLabel: t("settings.host.agentProfiles.systemPromptLabel"),
  });
  const tagsLine = summary.tags.join(" · ");

  return (
    <div
      ref={sortable?.nodeRef}
      style={sortable?.style}
      role="button"
      tabIndex={disabled ? -1 : 0}
      onClick={disabled ? undefined : onEdit}
      onKeyDown={onKeyDown}
      aria-selected={selected}
      data-testid={`agent-profile-row-${profile.id}`}
      className={cn(
        "relative flex flex-row items-start justify-between gap-3 px-4 py-3 text-left transition-colors hover:bg-accent/50",
        !isFirst && "border-t border-border",
        selected &&
          "before:absolute before:inset-y-1.5 before:left-0 before:w-0.5 before:rounded-full before:bg-foreground",
        sortable?.isDragging && "opacity-75",
      )}
    >
      <div
        className="flex min-w-0 flex-1 flex-row items-start gap-3"
        data-testid={`agent-profile-edit-${profile.id}`}
      >
        <div className="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-md bg-muted">
          <AgentProfileGlyph
            icon={profile.icon}
            color={profile.color}
            provider={profile.provider}
            serverId={serverId}
            size={ICON_SIZE.md}
          />
        </div>
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <div className="flex flex-row flex-wrap items-center gap-1.5">
            <span className="truncate text-sm font-medium text-foreground">{profile.name}</span>
            {isFirst ? (
              <span
                className="rounded-sm bg-muted px-1.5 py-0.5 text-xs font-medium text-muted-foreground"
                data-testid={`agent-profile-default-badge-${profile.id}`}
              >
                {t("settings.host.agentProfiles.defaultBadge")}
              </span>
            ) : null}
          </div>
          <span
            className="truncate text-xs text-muted-foreground"
            data-testid={`agent-profile-subtitle-${profile.id}`}
          >
            {summary.subtitle}
          </span>
          {tagsLine ? (
            <span
              className="truncate text-xs text-muted-foreground"
              data-testid={`agent-profile-tags-${profile.id}`}
            >
              {tagsLine}
            </span>
          ) : null}
          {summary.notes ? (
            <span
              className="line-clamp-2 text-xs text-muted-foreground"
              data-testid={`agent-profile-notes-${profile.id}`}
            >
              {summary.notes}
            </span>
          ) : null}
        </div>
      </div>
      <div className="flex shrink-0 flex-row items-center gap-0.5">{actionsMenu}</div>
    </div>
  );
}
