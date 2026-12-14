import { useCallback, useEffect, useRef, type ReactElement } from "react";
import { ChevronDown, ChevronUp, Copy, Ellipsis, Trash2, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { AgentProfile } from "@/protocol/messages";
import { Button } from "@/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { Spinner } from "@/ui/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { cn } from "cn";
import type {
  AgentProfileSeed,
  AgentProfileValue,
} from "@/agent-profiles/internal/profile-form-model";
import { useAgentProfileFormSession } from "@/agent-profiles/internal/use-profile-form-model";
import { AgentProfileIconButton } from "./agent-profile-appearance-field";
import { ProfileRouteGuard, type ProfileModelRef } from "./profile-route-guard";
import { AgentProfileFormFields } from "./agent-profile-form-fields";

export const AGENT_PROFILE_DRAWER_WIDTH = 440;
const DRAWER_WIDTH_STYLE = { width: AGENT_PROFILE_DRAWER_WIDTH } as const;

export interface AgentProfileDrawerProps {
  serverId: string;
  mode: "create" | "edit";
  profile?: AgentProfile;
  seed?: AgentProfileSeed;
  /** Render inside a floating overlay on medium viewports instead of a docked right pane. */
  overlay?: boolean;
  modelRef: ProfileModelRef;
  onClose: () => void;
  onSave: (value: AgentProfileValue) => Promise<void>;
  onDuplicate?: (profileId: string) => void;
  onRemove?: (profileId: string) => void;
  onSelectPrev?: () => void;
  onSelectNext?: () => void;
  canSelectPrev?: boolean;
  canSelectNext?: boolean;
}

interface DrawerShortcutContext {
  canSubmit: boolean;
  canSelectPrev: boolean;
  canSelectNext: boolean;
  isEditing: boolean;
  handleClose: () => void;
  handleSubmit: () => void;
  onSelectPrev?: () => void;
  onSelectNext?: () => void;
}

function handleDrawerKeyDown(event: KeyboardEvent, current: DrawerShortcutContext) {
  if (event.defaultPrevented) {
    return;
  }
  if (
    document.querySelector(
      '[role="alertdialog"][data-state="open"], [role="listbox"], [role="menu"]',
    )
  ) {
    return;
  }
  if (event.key === "Escape") {
    event.preventDefault();
    current.handleClose();
    return;
  }
  if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
    if (current.canSubmit) {
      event.preventDefault();
      current.handleSubmit();
    }
    return;
  }
  if (event.altKey && current.isEditing) {
    if (event.key === "ArrowUp" && current.canSelectPrev && current.onSelectPrev) {
      event.preventDefault();
      current.onSelectPrev();
    } else if (event.key === "ArrowDown" && current.canSelectNext && current.onSelectNext) {
      event.preventDefault();
      current.onSelectNext();
    }
  }
}

function DrawerStepperButtons({
  canSelectPrev,
  canSelectNext,
  disabled,
  onSelectPrev,
  onSelectNext,
}: {
  canSelectPrev: boolean;
  canSelectNext: boolean;
  disabled: boolean;
  onSelectPrev?: () => void;
  onSelectNext?: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-row items-center gap-0.5">
      <Tooltip>
        <TooltipTrigger asChild>
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={onSelectPrev}
            disabled={!canSelectPrev || disabled}
            aria-label={t("settings.host.agentProfiles.previousProfile")}
            data-testid="agent-profile-drawer-prev"
          >
            <ChevronUp />
          </Button>
        </TooltipTrigger>
        <TooltipContent>{t("settings.host.agentProfiles.previousProfile")}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger asChild>
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={onSelectNext}
            disabled={!canSelectNext || disabled}
            aria-label={t("settings.host.agentProfiles.nextProfile")}
            data-testid="agent-profile-drawer-next"
          >
            <ChevronDown />
          </Button>
        </TooltipTrigger>
        <TooltipContent>{t("settings.host.agentProfiles.nextProfile")}</TooltipContent>
      </Tooltip>
    </div>
  );
}

function DrawerActionsMenu({
  profileName,
  disabled,
  canDuplicate,
  canRemove,
  onDuplicate,
  onRemove,
}: {
  profileName: string;
  disabled: boolean;
  canDuplicate: boolean;
  canRemove: boolean;
  onDuplicate: () => void;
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
          aria-label={t("settings.host.agentProfiles.profileActions", { name: profileName })}
          data-testid="agent-profile-drawer-more"
        >
          <Ellipsis />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {canDuplicate ? (
          <DropdownMenuItem onClick={onDuplicate} data-testid="agent-profile-drawer-duplicate">
            <Copy />
            {t("settings.host.agentProfiles.duplicate")}
          </DropdownMenuItem>
        ) : null}
        {canRemove ? (
          <DropdownMenuItem
            variant="destructive"
            onClick={onRemove}
            data-testid="agent-profile-drawer-remove"
          >
            <Trash2 />
            {t("settings.host.agentProfiles.remove")}
          </DropdownMenuItem>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function resolveDrawerHeroTitle(
  isEditing: boolean,
  name: string,
  profileName: string | undefined,
  t: (key: string) => string,
): string {
  const trimmed = name.trim();
  if (trimmed) return trimmed;
  if (isEditing) return profileName ?? t("settings.host.agentProfiles.editTitle");
  return t("settings.host.agentProfiles.untitledTitle");
}

function resolveDrawerHeroSubtitle(
  modelLabel: string | undefined,
  providerLabel: string | undefined,
  t: (key: string) => string,
): string {
  return modelLabel ?? providerLabel ?? t("settings.host.agentProfiles.chooseModelPlaceholder");
}

function DrawerHeaderActions({
  showSteppers,
  canSelectPrev,
  canSelectNext,
  isSubmitting,
  onSelectPrev,
  onSelectNext,
  profileName,
  canDuplicate,
  canRemove,
  onDuplicate,
  onRemove,
  onClose,
}: {
  showSteppers: boolean;
  canSelectPrev: boolean;
  canSelectNext: boolean;
  isSubmitting: boolean;
  onSelectPrev?: () => void;
  onSelectNext?: () => void;
  profileName: string;
  canDuplicate: boolean;
  canRemove: boolean;
  onDuplicate: () => void;
  onRemove: () => void;
  onClose: () => void;
}): ReactElement {
  const { t } = useTranslation();
  return (
    <div className="flex shrink-0 flex-row items-center gap-0.5">
      {showSteppers ? (
        <DrawerStepperButtons
          canSelectPrev={canSelectPrev}
          canSelectNext={canSelectNext}
          disabled={isSubmitting}
          onSelectPrev={onSelectPrev}
          onSelectNext={onSelectNext}
        />
      ) : null}
      {canDuplicate || canRemove ? (
        <DrawerActionsMenu
          profileName={profileName}
          disabled={isSubmitting}
          canDuplicate={canDuplicate}
          canRemove={canRemove}
          onDuplicate={onDuplicate}
          onRemove={onRemove}
        />
      ) : null}
      <Button
        variant="ghost"
        size="icon-xs"
        onClick={onClose}
        disabled={isSubmitting}
        aria-label={t("common.actions.close")}
        data-testid="agent-profile-drawer-close"
      >
        <X />
      </Button>
    </div>
  );
}

function resolveDrawerKindLabel(isEditing: boolean, t: (key: string) => string): string {
  return isEditing
    ? t("settings.host.agentProfiles.inspectorLabel")
    : t("settings.host.agentProfiles.addTitle");
}

function DrawerOverlayBackdrop({
  overlay,
  onClose,
  closeLabel,
  children,
}: {
  overlay: boolean;
  onClose: () => void;
  closeLabel: string;
  children: ReactElement;
}): ReactElement {
  if (!overlay) {
    return children;
  }
  return (
    <div className="fixed inset-0 z-40 flex flex-row justify-end">
      <div
        className="flex-1 bg-black/30"
        onClick={onClose}
        aria-label={closeLabel}
        data-testid="agent-profile-drawer-backdrop"
      />
      {children}
    </div>
  );
}

export function AgentProfileDrawer({
  serverId,
  mode,
  profile,
  seed,
  overlay = false,
  modelRef,
  onClose,
  onSave,
  onDuplicate,
  onRemove,
  onSelectPrev,
  onSelectNext,
  canSelectPrev = false,
  canSelectNext = false,
}: AgentProfileDrawerProps): ReactElement {
  const { t } = useTranslation();
  const isEditing = mode === "edit";

  const { model, state, isDirty, save } = useAgentProfileFormSession({
    serverId,
    visible: true,
    mode,
    profile,
    seed,
    onSave,
  });

  const handleClose = useCallback(() => {
    if (state.isSubmitting) {
      return;
    }
    onClose();
  }, [onClose, state.isSubmitting]);

  const handleSubmit = useCallback(() => {
    void save();
  }, [save]);

  const handleDuplicate = useCallback(() => {
    if (!profile || !onDuplicate) {
      return;
    }
    onDuplicate(profile.id);
  }, [onDuplicate, profile]);

  const handleRemove = useCallback(() => {
    if (!profile || !onRemove) {
      return;
    }
    onRemove(profile.id);
  }, [onRemove, profile]);

  const handleAppearanceChange = useCallback(
    (value: { icon: string; color: string }) => model.setAppearance(value),
    [model],
  );

  const canDuplicate = Boolean(isEditing && onDuplicate);
  const canRemove = Boolean(isEditing && onRemove);
  const showSteppers = Boolean(isEditing && (onSelectPrev || onSelectNext));
  const kindLabel = resolveDrawerKindLabel(isEditing, t);
  const submitLabel = t("settings.host.agentProfiles.save");
  const heroTitle = resolveDrawerHeroTitle(isEditing, state.name, profile?.name, t);
  const heroSubtitle = resolveDrawerHeroSubtitle(
    state.modelDisplay?.label,
    state.providerDisplay?.label,
    t,
  );
  const canSubmit = state.canSubmit && !state.isSubmitting;

  const shortcutsRef = useRef<DrawerShortcutContext>({
    canSubmit,
    canSelectPrev,
    canSelectNext,
    isEditing,
    handleClose,
    handleSubmit,
    onSelectPrev,
    onSelectNext,
  });
  shortcutsRef.current = {
    canSubmit,
    canSelectPrev,
    canSelectNext,
    isEditing,
    handleClose,
    handleSubmit,
    onSelectPrev,
    onSelectNext,
  };

  useEffect(() => {
    if (typeof window === "undefined") {
      return;
    }
    const onKeyDown = (event: KeyboardEvent) => {
      handleDrawerKeyDown(event, shortcutsRef.current);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const panel = (
    <div
      style={DRAWER_WIDTH_STYLE}
      className={cn(
        "flex h-full min-h-0 shrink-0 flex-col border-l border-border bg-card",
        overlay && "max-w-full shadow-lg",
      )}
      data-testid="agent-profile-drawer"
    >
      <ProfileRouteGuard model={model} modelRef={modelRef} />
      <div className="flex flex-row items-center justify-between gap-2 border-b border-border px-4 py-2.5">
        <div className="flex min-w-0 flex-1 flex-row items-center gap-2">
          <span
            className="truncate text-xs font-medium tracking-wide text-muted-foreground uppercase"
            data-testid="agent-profile-drawer-kind"
          >
            {kindLabel}
          </span>
          {isDirty ? (
            <span
              className="rounded-sm bg-muted px-1.5 py-0.5 text-xs font-medium text-muted-foreground"
              data-testid="agent-profile-drawer-dirty"
            >
              {t("settings.host.agentProfiles.unsavedBadge")}
            </span>
          ) : null}
        </div>
        <DrawerHeaderActions
          showSteppers={showSteppers}
          canSelectPrev={canSelectPrev}
          canSelectNext={canSelectNext}
          isSubmitting={state.isSubmitting}
          onSelectPrev={onSelectPrev}
          onSelectNext={onSelectNext}
          profileName={profile?.name ?? ""}
          canDuplicate={canDuplicate}
          canRemove={canRemove}
          onDuplicate={handleDuplicate}
          onRemove={handleRemove}
          onClose={handleClose}
        />
      </div>

      <div className="flex flex-row items-center gap-3 border-b border-border px-5 py-3.5">
        <AgentProfileIconButton
          label={t("settings.host.agentProfiles.iconLabel")}
          icon={state.icon}
          color={state.color}
          provider={state.provider || undefined}
          serverId={serverId}
          onChange={handleAppearanceChange}
          disabled={state.isSubmitting}
          variant="hero"
          triggerTestID="agent-profile-icon-trigger"
        />
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span
            className="truncate text-base font-semibold text-foreground"
            data-testid="agent-profile-drawer-title"
          >
            {heroTitle}
          </span>
          <span
            className="truncate text-xs text-muted-foreground"
            data-testid="agent-profile-drawer-subtitle"
          >
            {heroSubtitle}
          </span>
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
        <AgentProfileFormFields
          serverId={serverId}
          model={model}
          state={state}
          controlSize="sm"
          showInlineIcon={false}
        />
      </div>

      <div className="flex flex-row items-center justify-end gap-2 border-t border-border px-5 py-3">
        <Button
          variant="outline"
          size="sm"
          onClick={handleClose}
          disabled={state.isSubmitting}
          data-testid="agent-profile-cancel-button"
        >
          {t("common.actions.cancel")}
        </Button>
        <Button
          size="sm"
          onClick={handleSubmit}
          disabled={!canSubmit}
          data-testid="agent-profile-save-button"
        >
          {state.isSubmitting ? <Spinner className="size-3.5" /> : null}
          {submitLabel}
        </Button>
      </div>
    </div>
  );

  return (
    <DrawerOverlayBackdrop
      overlay={overlay}
      onClose={handleClose}
      closeLabel={t("common.actions.close")}
    >
      {panel}
    </DrawerOverlayBackdrop>
  );
}
