import { LauncherSetup } from "@/settings/setup-guide";
// Port of archive/expo-app:packages/app/src/screens/new-workspace-screen.tsx: same logic, DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/new-workspace-screen.py; edit it directly.
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import type { ChangeEvent, ReactElement, RefObject } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { createNameId } from "mnemonic-id";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ChevronDown,
  Folder,
  FolderGit2,
  FolderPlus,
  GitBranch,
  GitPullRequest,
  Import,
  Server,
} from "lucide-react";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";
import { useCompactTimeAgo } from "@/hooks/use-compact-time-ago";
import { shortenPath } from "@/lib/shorten-path";
import { getForgePresentation } from "@/git/forge";
import { Composer } from "@/composer";
import { KeyboardTranslateView } from "@/keyboard/translate-view";
import { FileDropZone } from "@/attachments/file-drop/file-drop-zone";
import { splitComposerAttachmentsForSubmit } from "@/composer/attachments/submit";
import { HostStatusDot } from "@/hosts/host-status-dot";
import { router } from "@/platform/navigation";
import { buildSettingsAddHostRoute } from "@/utils/host-routes";
import { HostPicker } from "@/hosts/host-picker";
import { ProjectIconView } from "@/projects/project-icon-view";
import { Combobox, ComboboxItem } from "@/widgets/combobox";
import type { ComboboxOption as ComboboxOptionType, ComboboxProps } from "@/widgets/combobox";
import { NewWorkspaceFieldTrigger } from "@/new-workspace-launch/field-trigger";
import { Shortcut } from "@/widgets/shortcut";
import { Input } from "@/ui/input";
import { Field, FieldLabel } from "@/ui/field";
import { useImportSession } from "@/screens/use-import-session";
import { useActiveRefusalHost } from "@/hosts/host-refusal-sheet-state";
import { Button } from "@/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { isValidRenameBranchRef } from "@/workspace/branch-rename-guard";
import { SidebarMenuToggle } from "@/app/menu-header";
import { ScreenHeader } from "@/components/headers/screen-header";
import { HEADER_INNER_HEIGHT, MAX_CONTENT_WIDTH, useIsCompactFormFactor } from "@/constants/layout";
import { useToast } from "@/contexts/toast-context";
import { useAgentInputDraft } from "@/composer/draft/input-draft";
import { useForgeSearchQuery } from "@/git/use-forge-search-query";
import { useCheckoutStatusQuery } from "@/git/use-status-query";
import { ensureCheckoutStatus } from "@/git/checkout-status-cache";
import { useLocalDaemonServerId } from "@/hooks/use-is-local-daemon";
import { useSettings } from "@/hooks/use-settings";
import { LaunchControl } from "@/new-workspace-launch/launch-control";
import type { LaunchTarget } from "@/create-agent-preferences/preferences";
import { runCreateTerminalWorkspace } from "@/screens/new-workspace/new-workspace-terminal";
import {
  useHostRuntimeConnection,
  useHostRuntimeConnectionStatuses,
  useHostRuntimeIsConnected,
  useHosts,
  type HostRuntimeConnectionStatus,
} from "@/runtime/host-runtime";
import type { HostProfile } from "@/types/host-connection";
import {
  navigateToWorkspace,
  useLastWorkspaceSelection,
} from "@/stores/navigation-active-workspace-store";
import { normalizeWorkspaceDescriptor, type WorkspaceDescriptor } from "@/stores/session-store";
import { useWorkspace } from "@/stores/session-store-hooks";
import { buildNewWorkspaceDraftKey, generateDraftId } from "@/stores/draft-keys";
import { useOpenAddProject } from "@/hooks/use-open-add-project";
import { isActiveCreateFlowForDraft, useCreateFlowStore } from "@/stores/create-flow-store";
import {
  useWorkspaceDraftSubmissionStore,
  type PendingWorkspaceDraftSetup,
} from "@/stores/workspace-draft-submission-store";
import { useKeyboardActionHandler } from "@/hooks/use-keyboard-action-handler";
import type { KeyboardActionId } from "@/keyboard/keyboard-action-dispatcher";
import { useFormPreferences } from "@/hooks/use-form-preferences";
import { useShortcutKeys } from "@/hooks/use-shortcut-keys";
import type { CreateAgentInitialValues } from "@/hooks/use-agent-form-state";
import { generateMessageId } from "@/timeline/stream";
import { toErrorMessage } from "@/lib/error-messages";
import { projectIconPlaceholderLabelFromDisplayName } from "@/utils/project-display-name";
import {
  getHostProjectPlacement,
  getHostProjectSourceDirectory,
  getHostProjectId,
  hostProjectFromRoute,
  hostProjectFromWorkspace,
  resolveHostProjectCandidate,
  useHostProjects,
  type HostProjectListItem,
} from "@/projects/host-projects";
import { useProjectIcons } from "@/projects/icons";
import { ICON_SIZE, type Theme } from "@/styles/theme";
import type { CSSProperties } from "react";
import { cn } from "cn";
import type { ComposerAttachment } from "@/attachments/types";
import { useDraftWorkspaceAttachmentScopeKey } from "@/attachments/workspace-attachments-store";
import { requestWorkspaceDraftAgent } from "@/composer/draft/create-agent-request";
import { buildWorkspaceDraftAgentConfig } from "@/screens/workspace/workspace-draft-agent-config";
import type { MessagePayload } from "@/composer/types";
import type { UserComposerAttachment } from "@/attachments/types";
import type { AgentAttachment } from "@/protocol/agent-attachments";
import type {
  WorkspaceCreateRequest,
  CheckoutWorktree,
  ForgeSearchItem,
} from "@/protocol/messages";
import type { DaemonConnection, WorkspaceGitClient } from "@/daemon/daemon-connection";
import type { AgentProvider } from "@/protocol/agent-types";
import type { WorkspaceDraftTabSetup, WorkspaceTabTarget } from "@/workspace-tabs/model";
import {
  isEmptyWorkspaceSubmission,
  runCreateEmptyWorkspace,
} from "@/screens/new-workspace/new-workspace-empty";
import {
  getWorkspaceNamingAttachments,
  remapDraftCwdToWorkspace,
} from "@/screens/new-workspace/new-workspace-fork-context";
import {
  startsNewBranch,
  branchNameFromRef,
  buildPickerOptionData,
  DEFAULT_REF_ACTION,
  pinnedBasePickerItem,
  pickerItemLabel,
  pickerItemToCheckoutRequest,
  refListOptions,
  resolveNewWorkspaceBaseItem,
  type BranchPickerDetail,
  type PickerCheckoutRequest,
  type PickerItem,
  type PickerOptionData,
  type RefAction,
} from "@/screens/new-workspace/new-workspace-picker-item";
import {
  BranchInWorktreeError,
  useExistingWorktrees,
  useProjectWorktrees,
  worktreeHoldingBranch,
  type ExistingWorktree,
} from "@/screens/new-workspace/existing-worktrees";
import {
  clearPickerPrAttachmentForTargetChange,
  initialPickerSelectionState,
  reducePickerSelection,
  syncPickerPrAttachment,
} from "@/screens/new-workspace/new-workspace-picker-state";
import {
  resolveNewWorkspaceAutomaticServerId,
  resolveNewWorkspaceInitialServerId,
} from "@/screens/new-workspace/new-workspace-initial-context";
import { buildNewWorkspaceProjectIconTargets } from "@/screens/new-workspace/project-icon-targets";
import {
  NO_PROJECT_OPTION_ID,
  useNewWorkspaceProjectPicker,
} from "@/screens/new-workspace/project-picker";
import {
  buildTerminalsQueryKey,
  type ListTerminalsPayload,
  upsertCreatedTerminalPayload,
} from "@/screens/workspace/terminals/state";
import {
  captureWorkspaceDraftCleanup,
  createWorkspaceAgentInBackground,
} from "@/screens/new-workspace/background-handoff";
import { useNewWorkspaceScreenPresence } from "@/screens/new-workspace/screen-presence";
import { resolveTerminalTheme, terminalDefaultColors } from "@/appearance/terminal-theme";
import { useThemeObject, withTheme } from "@/app/theme-object";

const noProjectIcon = <Folder strokeDasharray="4 3" className="size-4 text-muted-foreground" />;
const ThemedFolderPlus = withTheme(FolderPlus);
const foregroundMutedColorMapping = (theme: Theme) => ({ color: theme.colors.foregroundMuted });
const addProjectIcon = (
  <ThemedFolderPlus size={ICON_SIZE.sm} themeProps={foregroundMutedColorMapping} />
);

function useIsNewWorkspaceDraftHandoffActive(input: {
  draftId: string | undefined;
  selectedServerId: string;
}): boolean {
  const normalizedDraftId = input.draftId?.trim() ?? "";
  return useCreateFlowStore((state) =>
    isActiveCreateFlowForDraft({
      draftId: normalizedDraftId,
      serverId: input.selectedServerId,
      pending: normalizedDraftId ? state.pendingByDraftId[normalizedDraftId] : null,
    }),
  );
}

function resolveVisibleDraftContextScopeKeys(input: {
  isDraftHandoffActive: boolean;
  draftContextScopeKey: string;
}): readonly string[] {
  if (input.isDraftHandoffActive || !input.draftContextScopeKey) {
    return [];
  }
  return [input.draftContextScopeKey];
}

function isNewWorkspacePending(input: {
  pendingAction: "chat" | "empty" | "terminal" | null;
  isDraftHandoffActive: boolean;
}): boolean {
  return input.pendingAction !== null || input.isDraftHandoffActive;
}

function buildFirstAgentContext(input: {
  prompt: string;
  attachments: AgentAttachment[];
}): { prompt?: string; attachments?: AgentAttachment[] } | undefined {
  const trimmedPrompt = input.prompt.trim();
  if (!trimmedPrompt && input.attachments.length === 0) {
    return undefined;
  }

  return {
    ...(trimmedPrompt ? { prompt: trimmedPrompt } : {}),
    attachments: input.attachments,
  };
}

interface NewWorkspaceScreenProps {
  noProject?: boolean;
  serverId: string;
  sourceDirectory?: string;
  projectId?: string;
  displayName?: string;
  draftId?: string;
}

// A terminal launch sends argv, not a message: there is nothing to attach and
// no draft to persist, so the composer's attachment and draft seams are inert.
const NO_TERMINAL_ATTACHMENTS: UserComposerAttachment[] = [];
function noopChangeAttachments() {}
function noopClearDraft() {}

const PROJECT_ICON_FALLBACK_FONT_SIZE = 10;
const PROJECT_ICON_FALLBACK_TEXT: CSSProperties = {
  fontSize: PROJECT_ICON_FALLBACK_FONT_SIZE,
  fontWeight: 600,
};
const ThemedChevronDown = withTheme(ChevronDown);
const chevronExtraMutedMapping = (theme: Theme) => ({ color: theme.colors.foregroundExtraMuted });

// Every picker chip on this screen shares one chevron so they stay a single
// visual family. Extra-muted: the chevron is an affordance, not information,
// and it should sit behind the label it belongs to.
function MetaChevron(): ReactElement {
  return (
    <span className="flex shrink-0 translate-y-px">
      <ThemedChevronDown size={ICON_SIZE.sm} themeProps={chevronExtraMutedMapping} />
    </span>
  );
}

const metaChevron = <MetaChevron />;

// Stable reference so the keyboard-action handler doesn't re-register each render.
const PROJECT_PICK_ACTIONS: readonly KeyboardActionId[] = ["workspace.project.pick"];
const BADGE = "max-w-60 shrink overflow-hidden";
// The badge's own padding is offset so the project icon lands on the title's left edge.
const CENTERED_CONTENT_STYLE: CSSProperties = { paddingBottom: HEADER_INNER_HEIGHT + 24 };
const CONTENT_WIDTH_STYLE: CSSProperties = { maxWidth: MAX_CONTENT_WIDTH };

function MetaFieldValue({ value }: { label: string; value: string }) {
  return (
    <span className="min-w-0 flex-1 truncate text-left text-sm md:text-muted-foreground">
      {value}
    </span>
  );
}

function RefPickerBadgeContent({
  selectedItem,
  triggerLabel,
  iconColor,
  iconSize,
}: {
  selectedItem: PickerItem | null;
  triggerLabel: string;
  iconColor: string;
  iconSize: number;
}) {
  const { t } = useTranslation();
  return (
    <>
      <span className="flex size-4 shrink-0 items-center justify-center">
        {selectedItem?.kind === "github-pr" ? (
          <GitPullRequest size={iconSize} color={iconColor} />
        ) : (
          <GitBranch size={iconSize} color={iconColor} />
        )}
      </span>
      <MetaFieldValue label={t("newWorkspace.fields.base")} value={triggerLabel} />
    </>
  );
}

function RefPickerTrigger({
  pickerAnchorRef,
  onPress,
  disabled,
  badgeClassName,
  selectedItem,
  triggerLabel,
  accessibilityLabel,
  tooltipLabel,
  iconColor,
  iconSize,
}: {
  pickerAnchorRef: React.RefObject<HTMLButtonElement | null>;
  onPress: () => void;
  disabled: boolean;
  badgeClassName: string;
  selectedItem: PickerItem | null;
  triggerLabel: string;
  accessibilityLabel: string;
  tooltipLabel: string;
  iconColor: string;
  iconSize: number;
}) {
  const { t } = useTranslation();
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <NewWorkspaceFieldTrigger
          fieldLabel={t("newWorkspace.fields.base")}
          chevron={metaChevron}
          ref={pickerAnchorRef}
          testID="new-workspace-ref-picker-trigger"
          onPress={onPress}
          disabled={disabled}
          className={badgeClassName}
          accessibilityLabel={accessibilityLabel}
        >
          <RefPickerBadgeContent
            selectedItem={selectedItem}
            triggerLabel={triggerLabel}
            iconColor={iconColor}
            iconSize={iconSize}
          />
        </NewWorkspaceFieldTrigger>
      </TooltipTrigger>
      <TooltipContent side="top" align="center">
        {tooltipLabel}
      </TooltipContent>
    </Tooltip>
  );
}

function ProjectPickerTrigger({
  pickerAnchorRef,
  onPress,
  disabled,
  badgeClassName,
  label,
  tooltipLabel,
  projectViewKey,
  iconDataUri,
  iconColor,
  iconSize,
}: {
  pickerAnchorRef: React.RefObject<HTMLButtonElement | null>;
  onPress: () => void;
  disabled: boolean;
  badgeClassName: string;
  label: string;
  tooltipLabel: string;
  projectViewKey: string | null;
  iconDataUri: string | null;
  iconColor: string;
  iconSize: number;
}) {
  const { t } = useTranslation();
  const placeholderLabel = projectIconPlaceholderLabelFromDisplayName(label);
  const placeholderInitial = placeholderLabel.charAt(0).toUpperCase() || "?";
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <NewWorkspaceFieldTrigger
          fieldLabel={t("newWorkspace.fields.project")}
          chevron={metaChevron}
          ref={pickerAnchorRef}
          testID="new-workspace-project-picker-trigger"
          onPress={onPress}
          disabled={disabled}
          className={badgeClassName}
          accessibilityLabel="Workspace project"
        >
          <span className="flex size-4 shrink-0 items-center justify-center">
            {projectViewKey ? (
              <ProjectIconView
                iconDataUri={iconDataUri}
                initial={placeholderInitial}
                projectViewKey={projectViewKey}
                size={ICON_SIZE.md}
                textStyle={PROJECT_ICON_FALLBACK_TEXT}
              />
            ) : (
              <Folder size={iconSize} color={iconColor} />
            )}
          </span>
          <MetaFieldValue label={t("newWorkspace.fields.project")} value={label} />
        </NewWorkspaceFieldTrigger>
      </TooltipTrigger>
      <TooltipContent side="top" align="center">
        {tooltipLabel}
      </TooltipContent>
    </Tooltip>
  );
}

function PickerOptionItem({
  testID,
  label,
  description,
  selected,
  active,
  disabled,
  onPress,
  isBranch,
  trailingLabel,
  accessibilityLabel,
  iconColor,
  iconSize,
}: {
  testID: string;
  label: string;
  description: string | undefined;
  selected: boolean;
  active: boolean;
  disabled: boolean;
  onPress: () => void;
  isBranch: boolean;
  trailingLabel?: string;
  accessibilityLabel?: string;
  iconColor: string;
  iconSize: number;
}) {
  const leadingSlot = useMemo(
    () => (
      <span className="flex size-4 items-center justify-center">
        {isBranch ? (
          <GitBranch size={iconSize} color={iconColor} />
        ) : (
          <GitPullRequest size={iconSize} color={iconColor} />
        )}
      </span>
    ),
    [isBranch, iconSize, iconColor],
  );
  const trailingSlot = useMemo(
    () =>
      trailingLabel ? (
        <span className="text-xs text-muted-foreground tabular-nums">{trailingLabel}</span>
      ) : undefined,
    [trailingLabel],
  );
  return (
    <ComboboxItem
      testID={testID}
      label={label}
      description={description}
      selected={selected}
      active={active}
      disabled={disabled}
      onPress={onPress}
      leadingSlot={leadingSlot}
      trailingSlot={trailingSlot}
      accessibilityLabel={accessibilityLabel}
    />
  );
}

type IsolationChoice = "local" | "worktree" | "existing";
type RefList = PickerItem["kind"];
type BranchHolder = "project-directory" | "worktree" | null;

function IsolationOptionItem({
  optionId,
  label,
  description,
  selected,
  active,
  disabled,
  onPress,
  iconColor,
  iconSize,
}: {
  optionId: string;
  label: string;
  description?: string;
  selected: boolean;
  active: boolean;
  disabled: boolean;
  onPress: () => void;
  iconColor: string;
  iconSize: number;
}) {
  const leadingSlot = useMemo(() => {
    let icon = <Folder size={iconSize} color={iconColor} />;
    if (optionId === "worktree") {
      icon = <GitBranch size={iconSize} color={iconColor} />;
    } else if (optionId === "existing") {
      icon = <FolderGit2 size={iconSize} color={iconColor} />;
    }
    return <span className="flex size-4 items-center justify-center">{icon}</span>;
  }, [optionId, iconSize, iconColor]);
  return (
    <ComboboxItem
      testID={`workspace-create-isolation-${optionId}`}
      label={label}
      description={description}
      selected={selected}
      active={active}
      disabled={disabled}
      onPress={onPress}
      leadingSlot={leadingSlot}
    />
  );
}

function WorktreePickerTrigger({
  pickerAnchorRef,
  onPress,
  disabled,
  badgeClassName,
  label,
  tooltipLabel,
  iconColor,
  iconSize,
}: {
  pickerAnchorRef: React.RefObject<HTMLButtonElement | null>;
  onPress: () => void;
  disabled: boolean;
  badgeClassName: string;
  label: string;
  tooltipLabel: string;
  iconColor: string;
  iconSize: number;
}) {
  const { t } = useTranslation();
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <NewWorkspaceFieldTrigger
          fieldLabel={t("newWorkspace.worktreePicker.title")}
          chevron={metaChevron}
          ref={pickerAnchorRef}
          testID="new-workspace-worktree-picker-trigger"
          onPress={onPress}
          disabled={disabled}
          className={badgeClassName}
          accessibilityLabel="Worktree"
        >
          <span className="flex size-4 shrink-0 items-center justify-center">
            <GitBranch size={iconSize} color={iconColor} />
          </span>
          <MetaFieldValue label={t("newWorkspace.worktreePicker.title")} value={label} />
        </NewWorkspaceFieldTrigger>
      </TooltipTrigger>
      <TooltipContent side="top" align="center">
        {tooltipLabel}
      </TooltipContent>
    </Tooltip>
  );
}

function WorktreeOptionItem({
  worktree,
  selected,
  active,
  disabled,
  onPress,
  iconColor,
  iconSize,
}: {
  worktree: ExistingWorktree | undefined;
  selected: boolean;
  active: boolean;
  disabled: boolean;
  onPress: () => void;
  iconColor: string;
  iconSize: number;
}) {
  const age = useCompactTimeAgo(worktree?.createdAt ?? null);
  const leadingSlot = useMemo(
    () => (
      <span className="flex size-4 items-center justify-center">
        <GitBranch size={iconSize} color={iconColor} />
      </span>
    ),
    [iconColor, iconSize],
  );
  const trailingSlot = useMemo(
    () =>
      age ? <span className="text-xs text-muted-foreground tabular-nums">{age}</span> : undefined,
    [age],
  );
  if (!worktree) return null;
  return (
    <ComboboxItem
      testID={`new-workspace-worktree-picker-option-${worktree.name}`}
      label={worktree.name}
      selected={selected}
      active={active}
      disabled={disabled}
      onPress={onPress}
      leadingSlot={leadingSlot}
      trailingSlot={trailingSlot}
    />
  );
}

function RefPickerToolbar({
  list,
  onListChange,
  action,
  onActionChange,
}: {
  list: RefList;
  onListChange: (list: RefList) => void;
  action: RefAction;
  onActionChange: (action: RefAction) => void;
}) {
  const { t } = useTranslation();
  const handleListChange = useCallback(
    (value: string) => {
      if (value === "branch" || value === "github-pr") onListChange(value);
    },
    [onListChange],
  );
  const handleActionChange = useCallback(
    (value: string) => {
      if (value === "branch-off" || value === "checkout") onActionChange(value);
    },
    [onActionChange],
  );
  return (
    <>
      <Tabs
        value={list}
        onValueChange={handleListChange}
        data-testid="new-workspace-ref-picker-tabs"
      >
        <TabsList>
          <TabsTrigger value="branch" data-testid="new-workspace-ref-picker-tab-branches">
            {t("newWorkspace.refPicker.branches")}
          </TabsTrigger>
          <TabsTrigger value="github-pr" data-testid="new-workspace-ref-picker-tab-pull-requests">
            {t("newWorkspace.refPicker.pullRequests")}
          </TabsTrigger>
        </TabsList>
      </Tabs>
      <Tabs
        value={action}
        onValueChange={handleActionChange}
        data-testid="new-workspace-ref-picker-action"
      >
        <TabsList>
          <Tooltip>
            <TooltipTrigger asChild>
              <TabsTrigger value="branch-off" data-testid="new-workspace-ref-picker-branch-off">
                {t("newWorkspace.refPicker.branchOff")}
              </TabsTrigger>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {t("newWorkspace.refPicker.branchOffHint")}
            </TooltipContent>
          </Tooltip>
          <Tooltip>
            <TooltipTrigger asChild>
              <TabsTrigger value="checkout" data-testid="new-workspace-ref-picker-checkout">
                {t("newWorkspace.refPicker.checkout")}
              </TabsTrigger>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {t("newWorkspace.refPicker.checkoutHint")}
            </TooltipContent>
          </Tooltip>
        </TabsList>
      </Tabs>
    </>
  );
}

function ProjectOptionItem({
  testID,
  projectViewKey,
  iconDataUri,
  label,
  description,
  selected,
  active,
  disabled,
  onPress,
}: {
  testID: string;
  projectViewKey: string;
  iconDataUri: string | null;
  label: string;
  description: string | undefined;
  selected: boolean;
  active: boolean;
  disabled: boolean;
  onPress: () => void;
}) {
  const placeholderLabel = projectIconPlaceholderLabelFromDisplayName(label);
  const placeholderInitial = placeholderLabel.charAt(0).toUpperCase() || "?";
  const leadingSlot = useMemo(
    () => (
      <span className="flex size-4 items-center justify-center">
        <ProjectIconView
          iconDataUri={iconDataUri}
          initial={placeholderInitial}
          projectViewKey={projectViewKey}
          size={ICON_SIZE.md}
          textStyle={PROJECT_ICON_FALLBACK_TEXT}
        />
      </span>
    ),
    [iconDataUri, placeholderInitial, projectViewKey],
  );

  return (
    <ComboboxItem
      testID={testID}
      label={label}
      description={description}
      selected={selected}
      active={active}
      disabled={disabled}
      onPress={onPress}
      leadingSlot={leadingSlot}
    />
  );
}

function branchHolderOf(
  item: PickerItem | undefined,
  action: RefAction,
  worktrees: readonly CheckoutWorktree[],
): BranchHolder {
  if (item?.kind !== "branch" || action !== "checkout") return null;
  const holder = worktreeHoldingBranch(worktrees, branchNameFromRef(item.refName));
  if (!holder) return null;
  return holder.containsCwd ? "project-directory" : "worktree";
}

function NewWorkspacePickerOption({
  option,
  selected,
  active,
  onPress,
  itemById,
  action,
  worktrees,
  isPending,
}: {
  option: ComboboxOptionType;
  selected: boolean;
  active: boolean;
  onPress: () => void;
  itemById: Map<string, PickerItem>;
  action: RefAction;
  worktrees: readonly CheckoutWorktree[];
  isPending: boolean;
}) {
  const theme = useThemeObject();
  const { t } = useTranslation();
  const prLeadingSlot = useMemo(
    () => (
      <span className="flex size-4 items-center justify-center">
        <GitPullRequest size={theme.iconSize.sm} color={theme.colors.foregroundMuted} />
      </span>
    ),
    [theme.colors.foregroundMuted, theme.iconSize.sm],
  );
  const item = itemById.get(option.id);
  if (!item) return null;

  const isBranch = item.kind === "branch";
  const heldIn = branchHolderOf(item, action, worktrees);
  let heldLabel: string | undefined;
  if (heldIn === "project-directory") {
    heldLabel = t("newWorkspace.refPicker.inProjectDirectory");
  } else if (heldIn === "worktree") {
    heldLabel = t("newWorkspace.refPicker.inWorktree");
  }
  const testID = isBranch
    ? `new-workspace-ref-picker-branch-${item.name}`
    : `new-workspace-ref-picker-pr-${item.item.number}`;
  const description =
    !isBranch && item.item.baseRefName
      ? t("newWorkspace.refPicker.intoBase", { baseRef: item.item.baseRefName })
      : undefined;

  if (!isBranch) {
    const { numberPrefix } = getForgePresentation(item.item.forge ?? "github");
    return (
      <ComboboxItem
        testID={testID}
        labelPrefix={`${numberPrefix}${item.item.number}`}
        label={item.item.title}
        description={description}
        selected={selected}
        active={active}
        disabled={isPending}
        onPress={onPress}
        leadingSlot={prLeadingSlot}
        accessibilityLabel={pickerItemLabel(item)}
      />
    );
  }

  return (
    <PickerOptionItem
      testID={testID}
      label={option.label}
      description={description}
      selected={selected}
      active={active}
      disabled={isPending}
      onPress={onPress}
      isBranch={isBranch}
      trailingLabel={heldLabel ?? item.divergenceLabel}
      accessibilityLabel={item.accessibilityLabel}
      iconColor={theme.colors.foregroundMuted}
      iconSize={theme.iconSize.sm}
    />
  );
}

function NewWorkspaceProjectPickerOption({
  option,
  selected,
  active,
  onPress,
  projectByOptionId,
  projectIconDataByProjectViewKey,
  selectedServerId,
  isPending,
}: {
  option: ComboboxOptionType;
  selected: boolean;
  active: boolean;
  onPress: () => void;
  projectByOptionId: Map<string, HostProjectListItem>;
  projectIconDataByProjectViewKey: Map<string, string | null>;
  selectedServerId: string;
  isPending: boolean;
}) {
  const project = projectByOptionId.get(option.id);
  if (option.id === NO_PROJECT_OPTION_ID) {
    return (
      <ComboboxItem
        testID="new-workspace-no-project"
        leadingSlot={noProjectIcon}
        label={option.label}
        selected={selected}
        active={active}
        disabled={isPending}
        onPress={onPress}
        accessibilityLabel={option.label}
      />
    );
  }
  if (!project) return null;
  const sourceDirectory =
    getHostProjectSourceDirectory(project, selectedServerId) ?? project.iconWorkingDir;

  return (
    <ProjectOptionItem
      testID={`new-workspace-project-picker-option-${project.viewKey}`}
      projectViewKey={project.viewKey}
      iconDataUri={projectIconDataByProjectViewKey.get(project.viewKey) ?? null}
      label={project.projectName}
      description={sourceDirectory}
      selected={selected}
      active={active}
      disabled={isPending}
      onPress={onPress}
    />
  );
}

function AddProjectPickerAction({ onPress }: { onPress: () => void }) {
  const { t } = useTranslation();
  const openProjectKeys = useShortcutKeys("new-agent");
  const shortcut = useMemo(
    () => (openProjectKeys ? <Shortcut chord={openProjectKeys} /> : null),
    [openProjectKeys],
  );

  return (
    <ComboboxItem
      testID="new-workspace-project-picker-add-project"
      label={t("sidebar.actions.addProject")}
      onPress={onPress}
      leadingSlot={addProjectIcon}
      trailingSlot={shortcut}
    />
  );
}

function newWorkspaceHostOptionTestID(serverId: string): string {
  return `new-workspace-host-picker-option-${serverId}`;
}

function IsolationPickerTrigger({
  pickerAnchorRef,
  onPress,
  disabled,
  badgeClassName,
  isolation,
  label,
  tooltipLabel,
  iconColor,
  iconSize,
}: {
  pickerAnchorRef: React.RefObject<HTMLButtonElement | null>;
  onPress: () => void;
  disabled: boolean;
  badgeClassName: string;
  isolation: IsolationChoice;
  label: string;
  tooltipLabel: string;
  iconColor: string;
  iconSize: number;
}) {
  const { t } = useTranslation();
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <NewWorkspaceFieldTrigger
          fieldLabel={t("newWorkspace.isolation.label")}
          chevron={metaChevron}
          ref={pickerAnchorRef}
          testID="workspace-create-isolation-trigger"
          onPress={onPress}
          disabled={disabled}
          className={badgeClassName}
          accessibilityLabel="Workspace isolation"
        >
          <span className="flex size-4 shrink-0 items-center justify-center">
            {isolation === "worktree" ? <GitBranch size={iconSize} color={iconColor} /> : null}
            {isolation === "existing" ? <FolderGit2 size={iconSize} color={iconColor} /> : null}
            {isolation === "local" ? <Folder size={iconSize} color={iconColor} /> : null}
          </span>
          <MetaFieldValue label={t("newWorkspace.isolation.label")} value={label} />
        </NewWorkspaceFieldTrigger>
      </TooltipTrigger>
      <TooltipContent side="top" align="center">
        {tooltipLabel}
      </TooltipContent>
    </Tooltip>
  );
}

// Wraps a single argument control in the mobile vertical stack. On desktop the
// controls are laid out in one horizontal row, so no per-control wrapper is used.
function FormRow({ children }: { children: React.ReactNode }) {
  return <div className="min-w-0 *:w-full">{children}</div>;
}

function NewWorkspaceBranchField({
  value,
  onChange,
  visible,
  disabled,
}: {
  value: string;
  onChange: (value: string) => void;
  visible: boolean;
  disabled: boolean;
}): ReactElement | null {
  const { t } = useTranslation();
  const handleChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      onChange(event.target.value);
    },
    [onChange],
  );
  if (!visible) return null;
  return (
    <Field className="p-3">
      <FieldLabel htmlFor="new-workspace-branch-name">{t("newWorkspace.fields.branch")}</FieldLabel>
      <Input
        id="new-workspace-branch-name"
        data-testid="new-workspace-branch-input"
        aria-label={t("newWorkspace.fields.branch")}
        placeholder={t("newWorkspace.branchPlaceholder")}
        value={value}
        onChange={handleChange}
        disabled={disabled}
        autoComplete="off"
        spellCheck={false}
      />
    </Field>
  );
}

interface WorkspaceIsolationState {
  isolation: "local" | "worktree";
  setIsolation: (value: "local" | "worktree") => void;
  effectiveIsolation: "local" | "worktree";
  choice: IsolationChoice;
  existingWorktreePath: string | null;
  chooseExistingWorktree: (path: string | null) => void;
  workingDirectory: string | null;
  canCreateWorktree: boolean;
  canSelectLocal: boolean;
  showRefPicker: boolean;
}

// Preserve the user's worktree choice while route metadata is provisional. Once
// the authoritative placement arrives, unsupported projects fall back to local, and
// git projects with an active Local workspace switch to worktree isolation.
function useWorkspaceIsolation(input: {
  worktreeSupport: "supported" | "unsupported" | "unknown";
  projectIsolation?: "local" | "worktree" | null;
  hasActiveLocalWorkspace?: boolean;
  existingWorktrees: readonly ExistingWorktree[];
  projectDirectory: string | null;
}): WorkspaceIsolationState {
  const {
    worktreeSupport,
    projectIsolation,
    hasActiveLocalWorkspace = false,
    existingWorktrees,
    projectDirectory,
  } = input;
  // Precedence: manual pick > project default (issue 068) > remembered global choice.
  // A manual in-screen pick overrides the defaults until the screen remounts.
  const { preferences, updatePreferences } = useFormPreferences();
  const [manualIsolation, setManualIsolation] = useState<"local" | "worktree" | null>(null);
  const [chosenWorktreePath, setChosenWorktreePath] = useState<string | null>(null);
  // Precedence: manual pick > project default (issue 068) > remembered global choice > local.
  const isolation = manualIsolation ?? projectIsolation ?? preferences.isolation ?? "local";
  const canCreateWorktree = worktreeSupport !== "unsupported";
  const canSelectLocal = !hasActiveLocalWorkspace;
  const existingWorktreePath =
    canCreateWorktree && existingWorktrees.some((worktree) => worktree.path === chosenWorktreePath)
      ? chosenWorktreePath
      : null;
  const isWorktree =
    canCreateWorktree && !existingWorktreePath && (!canSelectLocal || isolation === "worktree");
  const worktreeChoice = isWorktree ? "worktree" : "local";

  const setIsolation = useCallback(
    (value: "local" | "worktree") => {
      if (value === "local" && !canSelectLocal) return;
      setManualIsolation(value);
      setChosenWorktreePath(null);
      void updatePreferences({ isolation: value });
    },
    [canSelectLocal, updatePreferences],
  );

  const chooseExistingWorktree = useCallback((path: string | null) => {
    setChosenWorktreePath(path);
  }, []);

  return {
    isolation,
    setIsolation,
    effectiveIsolation: isWorktree ? "worktree" : "local",
    choice: existingWorktreePath ? "existing" : worktreeChoice,
    existingWorktreePath,
    chooseExistingWorktree,
    workingDirectory: existingWorktreePath ?? projectDirectory,
    canCreateWorktree,
    canSelectLocal,
    showRefPicker: isWorktree,
  };
}

function isolationLabel(t: TFunction, isolation: IsolationChoice): string {
  if (isolation === "existing") return t("newWorkspace.isolation.existing");
  return isolation === "worktree"
    ? t("newWorkspace.isolation.worktree")
    : t("newWorkspace.isolation.projectDirectory");
}

function checkoutRequestOrExplain(
  resolve: () => PickerCheckoutRequest | undefined,
  t: TFunction,
): PickerCheckoutRequest | undefined {
  try {
    return resolve();
  } catch (error) {
    if (!(error instanceof BranchInWorktreeError)) throw error;
    const branch = error.branchName;
    throw new Error(
      error.worktree.containsCwd
        ? t("newWorkspace.errors.branchInProjectDirectory", { branch })
        : t("newWorkspace.errors.branchInWorktree", {
            branch,
            path: shortenPath(error.worktree.path),
          }),
      { cause: error },
    );
  }
}

function getContentLayout(input: { isCompact: boolean }): {
  className: string;
  style?: CSSProperties;
} {
  if (input.isCompact) {
    return {
      className:
        "relative flex min-h-0 flex-1 flex-col items-center justify-end pb-[env(safe-area-inset-bottom)]",
    };
  }
  return {
    className: "relative flex min-h-0 flex-1 flex-col items-center justify-center",
    style: CENTERED_CONTENT_STYLE,
  };
}

function normalizeBranchDetails(
  data: { branchDetails?: BranchPickerDetail[]; branches?: string[] } | undefined,
): BranchPickerDetail[] {
  const details = data?.branchDetails;
  if (details && details.length > 0) return details;
  const names = data?.branches ?? [];
  return names.map((name) => ({ name, committerDate: 0 }));
}

function resolveSelectedHostPlacementState(
  selectedProject: HostProjectListItem | null,
  selectedServerId: string,
) {
  const placement = selectedProject
    ? getHostProjectPlacement(selectedProject, selectedServerId)
    : null;
  const worktreeSupport = placement?.worktreeSupport ?? "unsupported";
  const hasActiveLocalWorkspace = Boolean(placement?.hasActiveLocalWorkspace);
  return {
    placement,
    worktreeSupport,
    hasActiveLocalWorkspace,
    occupiedBranches: placement?.occupiedBranches,
  };
}

function resolveDisplayedNewWorkspaceError(input: {
  errorMessage: string | null;
  isOccupiedNonGitProject: boolean;
  t: TFunction;
}): string | null {
  if (input.errorMessage) return input.errorMessage;
  if (input.isOccupiedNonGitProject) return input.t("newWorkspace.errors.nonGitProjectOccupied");
  return null;
}

function resolveAvailableWorkspaceHosts(input: {
  allHosts: HostProfile[];
  projects: readonly HostProjectListItem[];
  selectedProject: HostProjectListItem | null;
  isProjectSelectionLocked: boolean;
}): HostProfile[] {
  const { allHosts, projects, selectedProject, isProjectSelectionLocked } = input;
  if (!isProjectSelectionLocked || !selectedProject) {
    return allHosts;
  }
  const projectHostServerIds = new Set<string>();
  for (const host of selectedProject.hosts) {
    projectHostServerIds.add(host.serverId);
  }
  if (selectedProject.projectKey !== null) {
    for (const project of projects) {
      if (project.projectKey !== selectedProject.projectKey) {
        continue;
      }
      for (const host of project.hosts) {
        projectHostServerIds.add(host.serverId);
      }
    }
  }
  const matched = allHosts.filter((h) => projectHostServerIds.has(h.serverId));
  return matched.length > 0 ? matched : allHosts;
}

function buildOccupiedCheckoutBranches(input: {
  placementOccupied?: readonly string[];
  checkoutBranch?: string | null;
  serverOccupied?: readonly string[];
}): Set<string> {
  const occupied = new Set<string>(input.placementOccupied ?? []);
  const mainBranch = input.checkoutBranch?.trim();
  if (mainBranch) {
    occupied.add(mainBranch);
  }
  for (const branch of input.serverOccupied ?? []) {
    const trimmed = branch.trim();
    if (trimmed) {
      occupied.add(trimmed);
    }
  }
  return occupied;
}

function buildIsolationOptions(input: {
  directory: string | null;
  t: TFunction;
  canCreateWorktree: boolean;
  canSelectLocal: boolean;
  hasExistingWorktrees?: boolean;
}): ComboboxOptionType[] {
  const localOption: ComboboxOptionType = {
    id: "local",
    label: isolationLabel(input.t, "local"),
    ...(input.canSelectLocal
      ? { description: input.directory ?? undefined }
      : {
          disabled: true,
          description: input.t("newWorkspace.isolation.localAlreadyOpen"),
        }),
  };
  if (!input.canCreateWorktree) return [localOption];
  const options = [localOption, { id: "worktree", label: isolationLabel(input.t, "worktree") }];
  if (input.hasExistingWorktrees) {
    options.push({ id: "existing", label: isolationLabel(input.t, "existing") });
  }
  return options;
}

function workspaceGitClient(connection: ReturnType<typeof useHostRuntimeConnection>) {
  return connection?.workspaceGit ?? null;
}

function useNewWorkspaceRefPickerData(input: {
  connection: Pick<WorkspaceGitClient, "searchForge"> | null;
  connectionReady: boolean;
  pickerQueryEnabled: boolean;
  selectedServerId: string;
  selectedSourceDirectory: string | null;
  debouncedPickerSearchQuery: string;
  pinnedBaseBranch: string | null;
  selectedItem: PickerItem | null;
  refActions: Record<RefList, RefAction>;
  checkoutStatus: ReturnType<typeof useCheckoutStatusQuery>["status"];
  placementOccupiedBranches?: readonly string[];
  withConnectedConnection: () => DaemonConnection;
}) {
  const {
    connection,
    connectionReady,
    pickerQueryEnabled,
    selectedServerId,
    selectedSourceDirectory,
    debouncedPickerSearchQuery,
    pinnedBaseBranch,
    selectedItem,
    checkoutStatus,
    placementOccupiedBranches,
    refActions,
    withConnectedConnection,
  } = input;
  const { t } = useTranslation();
  const hasSelectedSourceDirectory = selectedSourceDirectory !== null;

  const branchSuggestionsQuery = useQuery({
    queryKey: [
      "branch-suggestions",
      selectedServerId,
      selectedSourceDirectory,
      debouncedPickerSearchQuery,
    ],
    queryFn: async () => {
      if (!selectedSourceDirectory) {
        throw new Error("Choose a project");
      }
      return withConnectedConnection().workspaceGit.getBranchSuggestions({
        cwd: selectedSourceDirectory,
        query: debouncedPickerSearchQuery || undefined,
        limit: 20,
      });
    },
    enabled: pickerQueryEnabled,
    staleTime: 15_000,
  });

  const pinnedBaseQueryEnabled = useMemo(
    () => Boolean(pinnedBaseBranch) && connectionReady && hasSelectedSourceDirectory,
    [pinnedBaseBranch, connectionReady, hasSelectedSourceDirectory],
  );
  const pinnedBaseBranchQuery = useQuery({
    queryKey: ["pinned-base-branch", selectedServerId, selectedSourceDirectory, pinnedBaseBranch],
    queryFn: async () => {
      if (!selectedSourceDirectory || !pinnedBaseBranch) {
        throw new Error("No pinned base branch");
      }
      return withConnectedConnection().workspaceGit.getBranchSuggestions({
        cwd: selectedSourceDirectory,
        query: pinnedBaseBranch,
        limit: 20,
      });
    },
    enabled: pinnedBaseQueryEnabled,
    staleTime: 15_000,
  });

  const githubPrSearchQuery = useForgeSearchQuery({
    connection,
    serverId: selectedServerId,
    cwd: selectedSourceDirectory ?? "",
    query: debouncedPickerSearchQuery,
    kinds: ["change_request"],
    enabled: pickerQueryEnabled,
  });

  const branchDetails = useMemo(
    () => normalizeBranchDetails(branchSuggestionsQuery.data),
    [branchSuggestionsQuery.data],
  );
  const forgeSearchAuthenticated =
    !githubPrSearchQuery.data || githubPrSearchQuery.data.authState === "authenticated";
  const prItems: ForgeSearchItem[] = useMemo(() => {
    if (!forgeSearchAuthenticated) return [];
    return githubPrSearchQuery.data?.items ?? [];
  }, [forgeSearchAuthenticated, githubPrSearchQuery.data?.items]);

  const pinnedBaseItem = useMemo(
    () =>
      pinnedBasePickerItem(normalizeBranchDetails(pinnedBaseBranchQuery.data), pinnedBaseBranch),
    [pinnedBaseBranch, pinnedBaseBranchQuery.data],
  );
  const baseItem = useMemo(
    () => resolveNewWorkspaceBaseItem({ selectedItem, pinnedBaseItem, checkoutStatus }),
    [checkoutStatus, pinnedBaseItem, selectedItem],
  );
  const occupiedCheckoutBranches = useMemo(
    () =>
      buildOccupiedCheckoutBranches({
        placementOccupied: placementOccupiedBranches,
        checkoutBranch: checkoutStatus?.currentBranch,
        serverOccupied: branchSuggestionsQuery.data?.occupiedBranches,
      }),
    [
      branchSuggestionsQuery.data?.occupiedBranches,
      checkoutStatus?.currentBranch,
      placementOccupiedBranches,
    ],
  );
  const { options, itemById, selectedOptionId }: PickerOptionData = useMemo(
    () =>
      buildPickerOptionData({
        branchDetails,
        prItems,
        baseItem,
        occupiedCheckoutBranches,
      }),
    [baseItem, branchDetails, occupiedCheckoutBranches, prItems],
  );
  const displayItem = itemById.get(selectedOptionId) ?? null;
  const refLabel = displayItem ? pickerItemLabel(displayItem) : "main";
  const action = refActions[displayItem?.kind ?? "branch"];
  const triggerLabel =
    action === "branch-off" ? `${t("newWorkspace.refPicker.from")} ${refLabel}` : refLabel;

  return {
    displayItem,
    createsBranch: action === "branch-off",
    pinnedBaseItem,
    occupiedCheckoutBranches,
    options,
    itemById,
    selectedOptionId,
    triggerLabel,
    isPickerFetching: branchSuggestionsQuery.isFetching || githubPrSearchQuery.isFetching,
  };
}

/**
 * "background" means the user left the New workspace screen mid-creation, so nothing navigated
 * and the screen — if still mounted under another route — has to drop its pending state itself.
 */
type SubmitOutcome = "navigated" | "background";

interface SubmitDraftInput {
  clearConsumedDraft: () => void;
  serverId: string;
  draftKey: string;
  clearDraft: (lifecycle: "sent" | "abandoned") => void;
  draftId?: string;
  draftContextScopeKey: string | null;
  initialSetup?: WorkspaceDraftTabSetup;
  workspaceId: string;
  workspaceDirectory: string;
  text: string;
  attachments: ComposerAttachment[];
  provider: AgentProvider;
  composerState: NewWorkspaceComposerState;
  resolveConnection: () => DaemonConnection;
  isStillOnCreateScreen: () => boolean;
}

type NewWorkspaceComposerState = NonNullable<
  ReturnType<typeof useAgentInputDraft>["composerState"]
>;

interface WorkspaceDraftSubmissionConfig {
  cwd: string;
  provider: AgentProvider;
  modeId: string | null;
  model: string | null;
  thinkingOptionId: string | null;
  featureValues: Record<string, unknown> | undefined;
  systemPrompt: string | undefined;
  target: WorkspaceTabTarget;
}

interface NewWorkspaceCreateInput {
  connection: Pick<WorkspaceGitClient, "createWorkspace">;
  isolation: "local" | "worktree";
  project: HostProjectListItem | null;
  sourceDirectory: string | null;
  checkoutRequest: PickerCheckoutRequest | undefined;
  explicitBranchName?: string;
  withInitialAgent: boolean;
  prompt: string;
  attachments: AgentAttachment[];
  mergeWorkspaces: (
    serverId: string,
    workspaces: ReturnType<typeof normalizeWorkspaceDescriptor>[],
  ) => void;
  serverId: string;
  createFailedMessage: string;
}

function workspaceSource(input: NewWorkspaceCreateInput): WorkspaceCreateRequest["source"] {
  if (!input.project) return { kind: "managed_directory" };
  const projectId = getHostProjectId(input.project, input.serverId);
  if (!projectId || !input.sourceDirectory) {
    throw new Error("Project is not available on the selected host");
  }
  const isWorktree = input.isolation === "worktree";
  const explicitBranch =
    isWorktree && input.checkoutRequest?.action !== "checkout"
      ? input.explicitBranchName || undefined
      : undefined;
  return isWorktree
    ? {
        kind: "worktree",
        cwd: input.sourceDirectory,
        projectId,
        worktreeSlug: createNameId(),
        ...input.checkoutRequest,
        ...(explicitBranch ? { branchName: explicitBranch } : {}),
      }
    : {
        kind: "directory",
        path: input.sourceDirectory,
        projectId,
      };
}

async function createMultiplicityWorkspace(
  input: NewWorkspaceCreateInput,
): Promise<ReturnType<typeof normalizeWorkspaceDescriptor>> {
  const firstAgentContext = buildFirstAgentContext({
    prompt: input.prompt,
    attachments: input.attachments,
  });
  const payload = await input.connection.createWorkspace({
    source: workspaceSource(input),
    ...(firstAgentContext ? { firstAgentContext } : {}),
  });
  if (payload.error || !payload.workspace) {
    throw new Error(payload.error ?? input.createFailedMessage);
  }
  const normalizedWorkspace = normalizeWorkspaceDescriptor(payload.workspace);
  const workspaceForInitialMerge = input.withInitialAgent
    ? { ...normalizedWorkspace, status: "running" as const, statusEnteredAt: new Date() }
    : normalizedWorkspace;
  input.mergeWorkspaces(input.serverId, [workspaceForInitialMerge]);
  return normalizedWorkspace;
}

interface CreateChatAgentInput {
  payload: MessagePayload;
  composerState: ReturnType<typeof useAgentInputDraft>["composerState"];
  forkDraftSetup?: PendingWorkspaceDraftSetup | null;
  ensureWorkspace: (input: {
    cwd: string;
    prompt: string;
    attachments: AgentAttachment[];
    withInitialAgent: boolean;
  }) => Promise<ReturnType<typeof normalizeWorkspaceDescriptor>>;
  serverId: string;
  draftKey: string;
  clearDraft: (lifecycle: "sent" | "abandoned") => void;
  draftId?: string;
  draftContextScopeKey: string | null;
  resolveConnection: () => DaemonConnection;
  isStillOnCreateScreen: () => boolean;
  labels: {
    composerStateRequired: string;
    selectModel: string;
  };
}

function buildWorkspaceDraftSetupFromComposer(input: {
  cwd: string;
  provider: AgentProvider;
  composerState: NewWorkspaceComposerState;
}): WorkspaceDraftTabSetup {
  return {
    provider: input.provider,
    cwd: input.cwd,
    modeId: input.composerState.selectedMode || null,
    model: input.composerState.effectiveModelId || null,
    thinkingOptionId: input.composerState.effectiveThinkingOptionId || null,
    featureValues: input.composerState.featureValues ?? {},
    ...(input.composerState.selectedSystemPrompt
      ? { systemPrompt: input.composerState.selectedSystemPrompt }
      : {}),
  };
}

function buildWorkspaceDraftSetupForCreatedWorkspace(input: {
  forkDraftSetup: PendingWorkspaceDraftSetup | null | undefined;
  workspaceDirectory: string;
  provider: AgentProvider;
  composerState: NewWorkspaceComposerState;
}): WorkspaceDraftTabSetup | undefined {
  if (!input.forkDraftSetup) {
    return undefined;
  }
  return buildWorkspaceDraftSetupFromComposer({
    cwd: remapDraftCwdToWorkspace({
      cwd: input.forkDraftSetup.setup.cwd,
      sourceDirectory: input.forkDraftSetup.sourceDirectory,
      workspaceDirectory: input.workspaceDirectory,
    }),
    provider: input.provider,
    composerState: input.composerState,
  });
}

function buildComposerInitialValues(input: {
  initialSetup?: WorkspaceDraftTabSetup | null;
}): CreateAgentInitialValues | undefined {
  if (input.initialSetup) {
    return {
      provider: input.initialSetup.provider,
      modeId: input.initialSetup.modeId,
      model: input.initialSetup.model,
      thinkingOptionId: input.initialSetup.thinkingOptionId,
      ...(input.initialSetup.systemPrompt ? { systemPrompt: input.initialSetup.systemPrompt } : {}),
    };
  }
  return undefined;
}

async function runCreateChatAgent(input: CreateChatAgentInput): Promise<SubmitOutcome> {
  const { payload, composerState, ensureWorkspace, serverId, clearDraft } = input;
  const clearConsumedDraft = captureWorkspaceDraftCleanup(input);
  const { text, attachments, cwd } = payload;
  if (!composerState) {
    throw new Error(input.labels.composerStateRequired);
  }
  const provider = composerState.selectedProvider;
  if (!provider) {
    throw new Error(input.labels.selectModel);
  }
  const { attachments: reviewAttachments } = splitComposerAttachmentsForSubmit(attachments);
  const workspaceNamingAttachments = getWorkspaceNamingAttachments(reviewAttachments);
  const ensuredWorkspace = await ensureWorkspace({
    cwd,
    prompt: text,
    attachments: workspaceNamingAttachments,
    withInitialAgent: true,
  });
  const initialSetup = buildWorkspaceDraftSetupForCreatedWorkspace({
    forkDraftSetup: input.forkDraftSetup,
    workspaceDirectory: ensuredWorkspace.workspaceDirectory,
    provider,
    composerState,
  });
  return await submitWorkspaceDraft({
    clearConsumedDraft,
    serverId,
    clearDraft,
    draftKey: input.draftKey,
    draftId: input.draftId,
    draftContextScopeKey: input.draftContextScopeKey,
    initialSetup,
    workspaceId: ensuredWorkspace.id,
    workspaceDirectory: ensuredWorkspace.workspaceDirectory,
    text,
    attachments,
    provider,
    composerState,
    resolveConnection: input.resolveConnection,
    isStillOnCreateScreen: input.isStillOnCreateScreen,
  });
}

function buildComposerConfig(input: {
  serverId: string;
  workspaceDirectory: string | null;
  sourceDirectory: string | null;
  initialSetup?: WorkspaceDraftTabSetup | null;
}): Parameters<typeof useAgentInputDraft>[0]["composer"] {
  const { serverId, workspaceDirectory, sourceDirectory, initialSetup } = input;
  const workingDir = workspaceDirectory || sourceDirectory || undefined;
  return {
    initialServerId: serverId || null,
    initialValues: buildComposerInitialValues({ initialSetup }),
    initialFeatureValues: initialSetup?.featureValues,
    isVisible: true,
    lockedWorkingDir: workingDir,
  };
}

function usePendingWorkspaceDraftSetup(
  draftId: string | undefined,
): PendingWorkspaceDraftSetup | null {
  const normalizedDraftId = draftId?.trim() ?? "";
  return useWorkspaceDraftSubmissionStore((state) => {
    if (!normalizedDraftId) {
      return null;
    }
    return state.setupByDraftId[normalizedDraftId] ?? null;
  });
}

function resolveWorkspaceDraftSubmissionConfig(input: {
  draftId: string;
  workspaceDirectory: string;
  provider: AgentProvider;
  composerState: NewWorkspaceComposerState;
  initialSetup?: WorkspaceDraftTabSetup;
}): WorkspaceDraftSubmissionConfig {
  const { draftId, workspaceDirectory, provider, composerState, initialSetup } = input;
  if (initialSetup) {
    return {
      cwd: initialSetup.cwd,
      provider: initialSetup.provider,
      modeId: initialSetup.modeId,
      model: initialSetup.model,
      thinkingOptionId: initialSetup.thinkingOptionId,
      featureValues: initialSetup.featureValues,
      systemPrompt: initialSetup.systemPrompt,
      target: { kind: "draft", draftId, setup: initialSetup },
    };
  }
  return {
    cwd: workspaceDirectory,
    provider,
    modeId: composerState.selectedMode || null,
    model: composerState.effectiveModelId || null,
    thinkingOptionId: composerState.effectiveThinkingOptionId || null,
    featureValues: composerState.featureValues,
    systemPrompt: composerState.selectedSystemPrompt || undefined,
    target: { kind: "draft", draftId },
  };
}

async function submitWorkspaceDraft(input: SubmitDraftInput): Promise<SubmitOutcome> {
  const {
    serverId,
    clearDraft,
    draftId: draftIdInput,
    workspaceId,
    workspaceDirectory,
    text,
    attachments,
    provider,
    composerState,
    initialSetup,
  } = input;
  const draftId = draftIdInput?.trim() || generateDraftId();
  const optimisticMessageId = generateMessageId();
  const timestamp = Date.now();
  const wirePayload = splitComposerAttachmentsForSubmit(attachments);
  const submission = resolveWorkspaceDraftSubmissionConfig({
    draftId,
    workspaceDirectory,
    provider,
    composerState,
    initialSetup,
  });
  // Creation blocks on a slow daemon RPC. If the user moved on while it ran, the destination
  // screen's draft tab will never mount to issue create_agent, so this path does it instead.
  if (!input.isStillOnCreateScreen()) {
    await createWorkspaceAgentInBackground({
      clearConsumedDraft: input.clearConsumedDraft,
      createAgent: () =>
        requestWorkspaceDraftAgent(input.resolveConnection(), {
          workspaceId,
          config: buildWorkspaceDraftAgentConfig({
            provider: submission.provider,
            cwd: submission.cwd,
            ...(submission.modeId ? { modeId: submission.modeId } : {}),
            ...(submission.model ? { model: submission.model } : {}),
            ...(submission.thinkingOptionId
              ? { thinkingOptionId: submission.thinkingOptionId }
              : {}),
            ...(submission.featureValues ? { featureValues: submission.featureValues } : {}),
            ...(submission.systemPrompt ? { systemPrompt: submission.systemPrompt } : {}),
          }),
          text: text.trim(),
          optimisticMessageId,
          ...(wirePayload.images.length > 0 ? { images: wirePayload.images } : {}),
          ...(wirePayload.attachments.length > 0 ? { attachments: wirePayload.attachments } : {}),
        }),
    });
    return "background";
  }

  useCreateFlowStore.getState().setPending({
    serverId,
    draftId,
    workspaceId,
    agentId: null,
    optimisticMessageId,
    text: text.trim(),
    timestamp,
    ...(wirePayload.images.length > 0 ? { images: wirePayload.images } : {}),
    ...(wirePayload.attachments.length > 0 ? { attachments: wirePayload.attachments } : {}),
  });
  useWorkspaceDraftSubmissionStore.getState().setPending({
    serverId,
    workspaceId,
    draftId,
    text: text.trim(),
    attachments,
    cwd: submission.cwd,
    provider: submission.provider,
    optimisticMessageId,
    timestamp,
    ...(submission.modeId ? { modeId: submission.modeId } : {}),
    ...(submission.model ? { model: submission.model } : {}),
    ...(submission.thinkingOptionId ? { thinkingOptionId: submission.thinkingOptionId } : {}),
    ...(submission.featureValues ? { featureValues: submission.featureValues } : {}),
    ...(submission.systemPrompt ? { systemPrompt: submission.systemPrompt } : {}),
    allowEmptyText: true,
  });
  clearDraft("sent");
  navigateToWorkspace({
    serverId,
    workspaceId,
    target: submission.target,
  });
  return "navigated";
}

function useNewWorkspaceHostSelector(input: {
  initialServerId: string;
  allServerIds: string[];
  projects: HostProjectListItem[];
  lastActiveProject: HostProjectListItem | null;
  hostConnectionStatusByServerId: ReadonlyMap<string, HostRuntimeConnectionStatus>;
  pinnedServerId: string | null;
  localServerId: string | null;
}) {
  const routeServerId = input.initialServerId.trim();
  const defaultServerId = useMemo(
    () =>
      resolveNewWorkspaceInitialServerId({
        allServerIds: input.allServerIds,
        routeServerId: input.initialServerId,
        lastActiveProject: input.lastActiveProject,
        projects: input.projects,
        hostConnectionStatusByServerId: input.hostConnectionStatusByServerId,
        pinnedServerId: input.pinnedServerId,
        localServerId: input.localServerId,
      }),
    [
      input.allServerIds,
      input.hostConnectionStatusByServerId,
      input.initialServerId,
      input.lastActiveProject,
      input.projects,
      input.pinnedServerId,
      input.localServerId,
    ],
  );
  const [automaticSelection, setAutomaticSelection] = useState(() => ({
    routeServerId,
    serverId: defaultServerId,
  }));
  const [manualSelection, setManualSelection] = useState<{
    routeServerId: string;
    serverId: string;
  } | null>(null);
  const [hostPickerOpen, setHostPickerOpen] = useState(false);

  useEffect(() => {
    setAutomaticSelection((current) => {
      const nextServerId =
        current.routeServerId === routeServerId
          ? resolveNewWorkspaceAutomaticServerId({
              allServerIds: input.allServerIds,
              routeServerId: input.initialServerId,
              lastActiveProject: input.lastActiveProject,
              projects: input.projects,
              hostConnectionStatusByServerId: input.hostConnectionStatusByServerId,
              pinnedServerId: input.pinnedServerId,
              localServerId: input.localServerId,
              currentServerId: current.serverId,
              nextServerId: defaultServerId,
            })
          : defaultServerId;

      if (current.routeServerId === routeServerId && current.serverId === nextServerId) {
        return current;
      }

      return { routeServerId, serverId: nextServerId };
    });
  }, [
    defaultServerId,
    input.allServerIds,
    input.hostConnectionStatusByServerId,
    input.initialServerId,
    input.lastActiveProject,
    input.projects,
    input.pinnedServerId,
    input.localServerId,
    routeServerId,
  ]);

  const automaticServerId =
    automaticSelection.routeServerId === routeServerId &&
    input.allServerIds.includes(automaticSelection.serverId)
      ? automaticSelection.serverId
      : defaultServerId;
  const selectedServerId =
    manualSelection?.routeServerId === routeServerId &&
    input.allServerIds.includes(manualSelection.serverId)
      ? manualSelection.serverId
      : automaticServerId;

  const handleSelectHost = useCallback(
    (id: string) => {
      setManualSelection({ routeServerId, serverId: id });
      setHostPickerOpen(false);
    },
    [routeServerId],
  );

  const handleHostPickerOpenChange = useCallback((open: boolean) => {
    setHostPickerOpen(open);
  }, []);

  const openHostPicker = useCallback(() => {
    setHostPickerOpen(true);
  }, []);

  return {
    selectedServerId,
    hostPickerOpen,
    handleSelectHost,
    handleHostPickerOpenChange,
    openHostPicker,
  };
}

interface NewWorkspaceInitialContextState {
  preferNoProject: boolean;
  allHosts: HostProfile[];
  selectedServerId: string;
  hostPickerOpen: boolean;
  handleSelectHost: (id: string) => void;
  handleHostPickerOpenChange: (open: boolean) => void;
  openHostPicker: () => void;
  projects: HostProjectListItem[];
  routeProject: HostProjectListItem | null;
  routeProjectContextViewKey: string | null;
  lastActiveProject: HostProjectListItem | null;
  /** Route project's view key, falling back to the remembered one — the per-project settings key. */
  pinViewKey: string | null;
}

function useNewWorkspaceInitialContext({
  noProject,
  serverId,
  sourceDirectory: sourceDirectoryProp,
  projectId,
  displayName: displayNameProp,
}: NewWorkspaceScreenProps): NewWorkspaceInitialContextState {
  const allHosts = useHosts();
  const allServerIds = useMemo(() => allHosts.map((h) => h.serverId), [allHosts]);
  const projects = useHostProjects(allServerIds);
  const routeDisplayName = displayNameProp?.trim() ?? "";
  const routePlacement = useMemo(
    () =>
      hostProjectFromRoute({
        serverId,
        projectId,
        displayName: routeDisplayName,
        sourceDirectory: sourceDirectoryProp,
      }),
    [projectId, routeDisplayName, serverId, sourceDirectoryProp],
  );
  const routeProject = useMemo(() => {
    if (!routePlacement) return null;
    return (
      resolveHostProjectCandidate({
        candidate: routePlacement,
        projects,
        serverId,
      }) ?? routePlacement
    );
  }, [projects, routePlacement, serverId]);
  const lastWorkspaceSelection = useLastWorkspaceSelection();
  const lastWorkspaceServerId = useMemo(
    () =>
      lastWorkspaceSelection && allServerIds.includes(lastWorkspaceSelection.serverId)
        ? lastWorkspaceSelection.serverId
        : null,
    [allServerIds, lastWorkspaceSelection],
  );
  const lastWorkspaceId = lastWorkspaceServerId ? lastWorkspaceSelection!.workspaceId : null;
  const lastWorkspace = useWorkspace(lastWorkspaceServerId, lastWorkspaceId);
  const lastActiveProject = useMemo(
    () =>
      lastWorkspaceServerId
        ? hostProjectFromWorkspace({ serverId: lastWorkspaceServerId, workspace: lastWorkspace })
        : null,
    [lastWorkspace, lastWorkspaceServerId],
  );
  const hostConnectionStatusByServerId = useHostRuntimeConnectionStatuses(allServerIds);
  const localServerId = useLocalDaemonServerId();
  const defaultHostByProject = useSettings((settings) => settings.defaultHostByProject);
  // The settings screen writes the pin under the cross-host view key from the project list. A
  // project built from one workspace carries a placement key instead, so resolve the remembered
  // one against that list first — its own key would never match the stored pin.
  const lastActiveProjectKey = useMemo(() => {
    if (!lastActiveProject || !lastWorkspaceServerId) return null;
    return (
      resolveHostProjectCandidate({
        candidate: lastActiveProject,
        projects,
        serverId: lastWorkspaceServerId,
      })?.viewKey ?? lastActiveProject.viewKey
    );
  }, [lastActiveProject, lastWorkspaceServerId, projects]);
  // Route placement first: opening "New workspace" from a project targets that project even
  // when the last active one differs.
  const pinViewKey = routeProject?.viewKey ?? lastActiveProjectKey;
  const pinnedServerId = (pinViewKey && defaultHostByProject[pinViewKey]) || null;
  const {
    selectedServerId,
    hostPickerOpen,
    handleSelectHost,
    handleHostPickerOpenChange,
    openHostPicker,
  } = useNewWorkspaceHostSelector({
    initialServerId: serverId,
    allServerIds,
    projects,
    lastActiveProject,
    hostConnectionStatusByServerId,
    pinnedServerId,
    localServerId,
  });

  return {
    allHosts,
    selectedServerId,
    hostPickerOpen,
    handleSelectHost,
    handleHostPickerOpenChange,
    openHostPicker,
    projects,
    routeProject,
    routeProjectContextViewKey: routePlacement?.viewKey ?? null,
    lastActiveProject,
    preferNoProject: noProject || (lastWorkspace?.projectId === "" && !routeProject),
    pinViewKey,
  };
}

type RefPickerRenderOption = NonNullable<ComboboxProps["renderOption"]>;

interface FormPickerControl {
  anchorRef: RefObject<HTMLButtonElement | null>;
  open: () => void;
  openState: boolean;
  onOpenChange: (open: boolean) => void;
}

interface NewWorkspaceFormStackInput {
  isCompact: boolean;
  isPending: boolean;
  onContextSelected: () => void;
  project: FormPickerControl & {
    options: ComboboxOptionType[];
    triggerLabel: string;
    selectedProject: HostProjectListItem | null;
    iconDataByProjectViewKey: Map<string, string | null>;
    selectedOptionId: string;
    onSelect: (id: string) => void;
    onAddProject: () => void;
    renderOption: RefPickerRenderOption;
  };
  host: FormPickerControl & {
    allHosts: HostProfile[];
    systemHosts?: HostProfile[];
    selectedServerId: string;
    onSelect: (id: string) => void;
  };
  isolation: FormPickerControl & {
    choice: IsolationChoice;
    options: ComboboxOptionType[];
    onSelect: (id: string) => void;
    renderOption: RefPickerRenderOption;
    canCreateWorktree: boolean;
    existingWorktrees: readonly ExistingWorktree[];
    existingWorktreePath: string | null;
    onChooseExistingWorktree: (path: string) => void;
  };
  base: FormPickerControl & {
    selectedSourceDirectory: string | null;
    selectedItem: PickerItem | null;
    triggerLabel: string;
    options: ComboboxOptionType[];
    selectedOptionId: string;
    onSelect: (id: string) => void;
    setSearchQuery: (query: string) => void;
    searchPlaceholder: string;
    emptyText: string;
    toolbar: ReactElement;
    renderOption: RefPickerRenderOption;
    showRefPicker: boolean;
  };
  branch: {
    value: string;
    onChange: (value: string) => void;
    visible: boolean;
  };
  launch: {
    target: LaunchTarget;
    onChange: (target: LaunchTarget) => void;
    disabled: boolean;
  };
}

interface HostControlProps {
  desktopControlClassName?: string;
  host: FormPickerControl & {
    allHosts: HostProfile[];
    systemHosts?: HostProfile[];
    selectedServerId: string;
    onSelect: (id: string) => void;
  };
  isPending: boolean;
  selectedHostLabel: string;
  badgeClassName: string;
  tooltipText: string;
}

function openAddHost() {
  router.push(buildSettingsAddHostRoute(Date.now()));
}

function NewWorkspaceHostControl(props: HostControlProps): ReactElement {
  const { t } = useTranslation();
  const {
    desktopControlClassName,
    host,
    isPending,
    selectedHostLabel,
    badgeClassName,
    tooltipText,
  } = props;

  const hostIcon = (
    <span className="relative flex size-4 shrink-0 items-center justify-center">
      <Server className="text-muted-foreground" />
      <span className="absolute -right-0.5 -bottom-0.5 flex">
        <HostStatusDot serverId={host.selectedServerId} />
      </span>
    </span>
  );
  return (
    <div className={desktopControlClassName}>
      <HostPicker
        hosts={host.allHosts}
        value={host.selectedServerId}
        onSelect={host.onSelect}
        open={host.openState}
        onOpenChange={host.onOpenChange}
        anchorRef={host.anchorRef}
        searchable={false}
        title={t("newWorkspace.fields.host")}
        desktopPlacement="bottom-start"
        desktopMinWidth={320}
        roomy
        showActiveConnection
        includeAddHost
        onAddHost={openAddHost}
        addHostTestID="new-workspace-host-picker-add-host"
        hostOptionTestID={newWorkspaceHostOptionTestID}
      >
        <Tooltip>
          <TooltipTrigger asChild>
            <NewWorkspaceFieldTrigger
              fieldLabel={t("newWorkspace.fields.host")}
              ref={host.anchorRef}
              accessibilityLabel="Host"
              onPress={host.open}
              disabled={isPending}
              className={badgeClassName}
              chevron={metaChevron}
              testID="host-picker-trigger"
            >
              {hostIcon}
              <MetaFieldValue label={t("newWorkspace.fields.host")} value={selectedHostLabel} />
            </NewWorkspaceFieldTrigger>
          </TooltipTrigger>
          <TooltipContent side="top" align="center">
            {tooltipText}
          </TooltipContent>
        </Tooltip>
      </HostPicker>
    </div>
  );
}

function useNewWorkspaceFormStack(input: NewWorkspaceFormStackInput): ReactElement {
  const theme = useThemeObject();
  const { t } = useTranslation();
  const {
    isCompact,
    isPending,
    onContextSelected,
    project,
    host,
    isolation,
    base,
    branch,
    launch,
  } = input;

  const systemHosts = host.systemHosts ?? host.allHosts;
  const selectedHostLabel =
    systemHosts.find((h) => h.serverId === host.selectedServerId)?.label ?? "Host";
  const isolationTriggerLabel = isolationLabel(t, isolation.choice);
  const worktreeAnchorRef = useRef<HTMLButtonElement>(null);
  const [worktreePickerOpen, setWorktreePickerOpen] = useState(false);
  const selectedExistingWorktree = useMemo(
    () =>
      isolation.existingWorktrees.find(
        (worktree) => worktree.path === isolation.existingWorktreePath,
      ),
    [isolation.existingWorktreePath, isolation.existingWorktrees],
  );
  const worktreeOptions = useMemo<ComboboxOptionType[]>(
    () =>
      isolation.existingWorktrees.map((worktree) => ({
        id: worktree.path,
        label: worktree.name,
      })),
    [isolation.existingWorktrees],
  );
  const openWorktreePicker = useCallback(() => {
    setWorktreePickerOpen(true);
  }, []);
  const handleSelectWorktreeOption = useCallback(
    (path: string) => {
      isolation.onChooseExistingWorktree(path);
      setWorktreePickerOpen(false);
      onContextSelected();
    },
    [onContextSelected, isolation],
  );
  const renderWorktreeOption = useCallback<RefPickerRenderOption>(
    ({ option, selected, active, onPress }) => (
      <WorktreeOptionItem
        worktree={isolation.existingWorktrees.find((worktree) => worktree.path === option.id)}
        selected={selected}
        active={active}
        disabled={isPending}
        onPress={onPress}
        iconColor={theme.colors.foregroundMuted}
        iconSize={theme.iconSize.sm}
      />
    ),
    [isolation.existingWorktrees, isPending, theme.colors.foregroundMuted, theme.iconSize.sm],
  );
  const addProjectAction = useMemo(
    () => <AddProjectPickerAction onPress={project.onAddProject} />,
    [project.onAddProject],
  );

  const badgeClassName = cn(BADGE, isPending && "opacity-60");

  const desktopControlClassName = isCompact ? undefined : "min-w-0 shrink";

  const projectControl = (
    <div className={desktopControlClassName}>
      <ProjectPickerTrigger
        pickerAnchorRef={project.anchorRef}
        onPress={project.open}
        disabled={isPending}
        badgeClassName={badgeClassName}
        label={project.triggerLabel}
        tooltipLabel={t("newWorkspace.tooltips.project")}
        projectViewKey={project.selectedProject?.viewKey ?? null}
        iconDataUri={
          project.selectedProject
            ? (project.iconDataByProjectViewKey.get(project.selectedProject.viewKey) ?? null)
            : null
        }
        iconColor={theme.colors.foregroundMuted}
        iconSize={theme.iconSize.sm}
      />
      <Combobox
        roomy
        options={project.options}
        value={project.selectedOptionId}
        onSelect={project.onSelect}
        searchable
        searchPlaceholder="Search projects"
        title="Project"
        open={project.openState}
        onOpenChange={project.onOpenChange}
        desktopPlacement="bottom-start"
        desktopMinWidth={360}
        anchorRef={project.anchorRef}
        emptyText="No projects available."
        renderOption={project.renderOption}
        footer={addProjectAction}
      />
    </div>
  );

  const hostControl = (
    <NewWorkspaceHostControl
      desktopControlClassName={desktopControlClassName}
      host={host}
      isPending={isPending}
      selectedHostLabel={selectedHostLabel}
      badgeClassName={badgeClassName}
      tooltipText={t("newWorkspace.tooltips.host")}
    />
  );

  const isolationControl = isolation.canCreateWorktree ? (
    <div className={desktopControlClassName}>
      <IsolationPickerTrigger
        pickerAnchorRef={isolation.anchorRef}
        onPress={isolation.open}
        disabled={isPending}
        badgeClassName={badgeClassName}
        isolation={isolation.choice}
        label={isolationTriggerLabel}
        tooltipLabel={t("newWorkspace.tooltips.isolation")}
        iconColor={theme.colors.foregroundMuted}
        iconSize={theme.iconSize.sm}
      />
      <Combobox
        roomy
        searchable={false}
        options={isolation.options}
        value={isolation.choice}
        onSelect={isolation.onSelect}
        title={t("newWorkspace.isolation.label")}
        open={isolation.openState}
        onOpenChange={isolation.onOpenChange}
        desktopPlacement="bottom-start"
        desktopMinWidth={280}
        anchorRef={isolation.anchorRef}
        renderOption={isolation.renderOption}
      />
    </div>
  ) : null;

  const worktreeControl =
    isolation.choice === "existing" && selectedExistingWorktree ? (
      <div className={desktopControlClassName}>
        <WorktreePickerTrigger
          pickerAnchorRef={worktreeAnchorRef}
          onPress={openWorktreePicker}
          disabled={isPending}
          badgeClassName={badgeClassName}
          label={selectedExistingWorktree.name}
          tooltipLabel={t("newWorkspace.tooltips.worktree")}
          iconColor={theme.colors.foregroundMuted}
          iconSize={theme.iconSize.sm}
        />
        <Combobox
          roomy
          options={worktreeOptions}
          value={selectedExistingWorktree.path}
          onSelect={handleSelectWorktreeOption}
          searchable
          searchPlaceholder={t("newWorkspace.worktreePicker.searchPlaceholder")}
          title={t("newWorkspace.worktreePicker.title")}
          open={worktreePickerOpen}
          onOpenChange={setWorktreePickerOpen}
          desktopPlacement="bottom-start"
          desktopMinWidth={360}
          anchorRef={worktreeAnchorRef}
          emptyText={t("newWorkspace.worktreePicker.empty")}
          renderOption={renderWorktreeOption}
        />
      </div>
    ) : null;

  const branchControl = useMemo(
    () => (
      <NewWorkspaceBranchField
        value={branch.value}
        onChange={branch.onChange}
        visible={branch.visible}
        disabled={isPending}
      />
    ),
    [branch.value, branch.onChange, branch.visible, isPending],
  );
  const refControl =
    base.showRefPicker && !worktreeControl ? (
      <div className={desktopControlClassName}>
        <RefPickerTrigger
          pickerAnchorRef={base.anchorRef}
          onPress={base.open}
          disabled={isPending || !base.selectedSourceDirectory}
          badgeClassName={badgeClassName}
          selectedItem={base.selectedItem}
          triggerLabel={base.triggerLabel}
          accessibilityLabel={t("newWorkspace.refPicker.startingRef")}
          tooltipLabel={t("newWorkspace.tooltips.startingRef")}
          iconColor={theme.colors.foregroundMuted}
          iconSize={theme.iconSize.sm}
        />
        <Combobox
          options={base.options}
          value={base.selectedOptionId}
          onSelect={base.onSelect}
          searchable
          searchPlaceholder={base.searchPlaceholder}
          title={t("newWorkspace.refPicker.title")}
          open={base.openState}
          onOpenChange={base.onOpenChange}
          onSearchQueryChange={base.setSearchQuery}
          desktopPlacement="bottom-start"
          desktopMinWidth={440}
          desktopFixedHeight={400}
          anchorRef={base.anchorRef}
          emptyText={base.emptyText}
          toolbar={base.toolbar}
          renderOption={base.renderOption}
          footer={branchControl}
        />
      </div>
    ) : null;

  const baseControl = worktreeControl ?? refControl;

  const launchControl = (
    <LaunchControl
      target={launch.target}
      onChange={launch.onChange}
      disabled={launch.disabled}
      badgeClassName={badgeClassName}
    />
  );

  const reservedControl = <div aria-hidden="true" className="h-14" />;
  return renderNewWorkspaceFormStackLayout({
    reservedControl,
    isCompact,
    projectControl,
    hostControl,
    isolationControl,
    baseControl,
    launchControl,
  });
}

function renderNewWorkspaceFormStackLayout(input: {
  reservedControl: ReactElement;
  isCompact: boolean;
  projectControl: ReactElement;
  hostControl: ReactElement;
  isolationControl: ReactElement | null;
  baseControl: ReactElement | null;
  launchControl: ReactElement;
}): ReactElement {
  return input.isCompact ? (
    <div data-testid="new-workspace-ref-picker-row" className="mb-9 flex flex-col gap-2 px-4">
      <FormRow>{input.projectControl}</FormRow>
      <FormRow>{input.hostControl}</FormRow>
      {input.isolationControl ? <FormRow>{input.isolationControl}</FormRow> : null}
      {input.baseControl ? <FormRow>{input.baseControl}</FormRow> : null}
      <FormRow>{input.launchControl}</FormRow>
      {/* Keep fixed stack height without separating the visible controls. */}
      {input.isolationControl ? null : input.reservedControl}
      {input.baseControl ? null : input.reservedControl}
    </div>
  ) : (
    <div
      data-testid="new-workspace-ref-picker-row"
      className="mb-4 flex flex-row items-center gap-2 px-4"
    >
      {input.projectControl}
      {input.hostControl}
      {input.isolationControl}
      {input.baseControl}
      {/* Pushes the launch control to the trailing edge, on the composer's inner content. */}
      <div className="flex-1" />
      {input.launchControl}
    </div>
  );
}

function resolveRefPickerCopy(input: {
  pickerList: RefList;
  branchFetching: boolean;
  prFetching: boolean;
  t: TFunction;
}): { pickerSearchPlaceholder: string; pickerEmptyText: string } {
  const isBranchesList = input.pickerList === "branch";
  const activeListFetching = isBranchesList ? input.branchFetching : input.prFetching;
  const pickerSearchPlaceholder = isBranchesList
    ? input.t("newWorkspace.refPicker.searchBranchesPlaceholder")
    : input.t("newWorkspace.refPicker.searchPullRequestsPlaceholder");
  let pickerEmptyText = input.t("newWorkspace.refPicker.noMatchingPullRequests");
  if (activeListFetching) {
    pickerEmptyText = input.t("newWorkspace.refPicker.searching");
  } else if (isBranchesList) {
    pickerEmptyText = input.t("newWorkspace.refPicker.noMatchingBranches");
  }
  return { pickerSearchPlaceholder, pickerEmptyText };
}

interface NewWorkspaceImportButtonProps {
  onOpen: () => void;
  disabled: boolean;
  testID?: string;
}

function NewWorkspaceImportButton({ onOpen, disabled, testID }: NewWorkspaceImportButtonProps) {
  const { t } = useTranslation();
  return (
    <Button
      variant="ghost"
      className="rounded-full font-normal text-muted-foreground md:border"
      size="sm"
      data-testid={testID}
      onClick={onOpen}
      disabled={disabled}
    >
      <Import />
      {t("importSession.title")}
    </Button>
  );
}

export function NewWorkspaceScreen({
  noProject,
  serverId,
  sourceDirectory: sourceDirectoryProp,
  projectId,
  displayName: displayNameProp,
  draftId,
}: NewWorkspaceScreenProps) {
  const queryClient = useQueryClient();
  const theme = useThemeObject();
  const { t } = useTranslation();
  const isCompact = useIsCompactFormFactor();
  const toast = useToast();
  const mergeWorkspaces = useCallback(
    (targetServerId: string, workspaces: Iterable<WorkspaceDescriptor>) => {
      getHostRuntimeStore().acceptWorkspaceSnapshots(targetServerId, Array.from(workspaces));
    },
    [],
  );
  const {
    allHosts,
    selectedServerId,
    hostPickerOpen,
    handleSelectHost,
    handleHostPickerOpenChange,
    openHostPicker,
    projects,
    routeProject,
    routeProjectContextViewKey,
    lastActiveProject,
    preferNoProject,
    pinViewKey,
  } = useNewWorkspaceInitialContext({
    noProject,
    serverId,
    sourceDirectory: sourceDirectoryProp,
    projectId,
    displayName: displayNameProp,
  });
  useActiveRefusalHost(selectedServerId);
  // Per-project New workspace defaults (issue 068): the settings screen writes them under the
  // cross-host view key, the same key the host pin uses.
  const newWorkspaceIsolationByProject = useSettings(
    (settings) => settings.newWorkspaceIsolationByProject,
  );
  const defaultBaseBranchByProject = useSettings((settings) => settings.defaultBaseBranchByProject);
  const { projectIsolation, pinnedBaseBranch } = useMemo(
    () => ({
      projectIsolation: (pinViewKey && newWorkspaceIsolationByProject[pinViewKey]) || null,
      pinnedBaseBranch: (pinViewKey && defaultBaseBranchByProject[pinViewKey]) || null,
    }),
    [defaultBaseBranchByProject, newWorkspaceIsolationByProject, pinViewKey],
  );
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [createdWorkspace, setCreatedWorkspace] = useState<ReturnType<
    typeof normalizeWorkspaceDescriptor
  > | null>(null);
  const [pendingAction, setPendingAction] = useState<"chat" | "empty" | "terminal" | null>(null);
  const [explicitBranchName, setExplicitBranchName] = useState("");
  const [pickerOpen, setPickerOpen] = useState(false);
  const [pickerList, setPickerList] = useState<RefList>("branch");
  const [refActionByKind, setRefActionByKind] =
    useState<Record<RefList, RefAction>>(DEFAULT_REF_ACTION);
  const refAction = refActionByKind[pickerList];
  const setRefAction = useCallback(
    (nextAction: RefAction) => {
      setRefActionByKind((prev) => ({ ...prev, [pickerList]: nextAction }));
    },
    [pickerList],
  );
  const [projectPickerOpen, setProjectPickerOpen] = useState(false);
  const openAddProjectPicker = useOpenAddProject();
  const [isolationPickerOpen, setIsolationPickerOpen] = useState(false);
  const [pickerSearchQuery, setPickerSearchQuery] = useState("");
  const [debouncedPickerSearchQuery, setDebouncedPickerSearchQuery] = useState("");
  const pickerAnchorRef = useRef<HTMLButtonElement>(null);
  const projectPickerAnchorRef = useRef<HTMLButtonElement>(null);
  const isolationPickerAnchorRef = useRef<HTMLButtonElement>(null);
  const hostPickerAnchorRef = useRef<HTMLButtonElement | null>(null);
  const isDraftHandoffActive = useIsNewWorkspaceDraftHandoffActive({ draftId, selectedServerId });
  const isStillOnCreateScreen = useNewWorkspaceScreenPresence();

  const { preferences: formPreferences, updatePreferences: updateFormPreferences } =
    useFormPreferences();
  // Manual selection wins over asynchronously loaded preferences.
  const [manualLaunchTarget, setManualLaunchTarget] = useState<LaunchTarget | null>(null);
  const launchTarget = useMemo<LaunchTarget>(
    () => manualLaunchTarget ?? formPreferences.launchTarget ?? { kind: "chat" },
    [manualLaunchTarget, formPreferences.launchTarget],
  );
  const [terminalPromptText, setTerminalPromptText] = useState("");
  const isTerminalLaunch = launchTarget.kind === "terminal";
  const [composerFocusRevision, requestComposerFocus] = useReducer((value: number) => value + 1, 0);
  const launchFocusKey = `${launchTarget.kind}:${composerFocusRevision}`;
  const terminalTextReplacement = useMemo(
    () => ({ key: launchTarget.kind, text: terminalPromptText }),
    [launchTarget.kind, terminalPromptText],
  );

  useEffect(() => {
    const trimmed = pickerSearchQuery.trim();
    const timer = setTimeout(() => setDebouncedPickerSearchQuery(trimmed), 180);
    return () => clearTimeout(timer);
  }, [pickerSearchQuery]);

  const workspace = createdWorkspace;
  const connection = useHostRuntimeConnection(selectedServerId);
  const isConnected = useHostRuntimeIsConnected(selectedServerId);
  const {
    selectedProject,
    selectedSourceDirectory,
    projectPickerOptions,
    projectByOptionId,
    selectedProjectOptionId,
    projectTriggerLabel,
    handleSelectProjectOption: selectProjectOption,
    isProjectSelectionLocked,
  } = useNewWorkspaceProjectPicker({
    noProject: preferNoProject,
    selectedServerId,
    projects,
    routeProject,
    routeProjectContextViewKey,
    lastActiveProject,
  });

  // Host options: a pinned project (manual pick or routed context) only offers
  // hosts that have it — including equivalent clones on other hosts (same
  // projectKey). An auto-carried project never restricts the host list.
  const availableHosts = useMemo(
    () =>
      resolveAvailableWorkspaceHosts({
        allHosts,
        projects,
        selectedProject,
        isProjectSelectionLocked,
      }),
    [allHosts, isProjectSelectionLocked, projects, selectedProject],
  );

  const projectIconTargets = useMemo(
    () => buildNewWorkspaceProjectIconTargets(projects, selectedServerId),
    [projects, selectedServerId],
  );

  const projectIconDataByProjectViewKey = useProjectIcons({
    projects: projectIconTargets,
  });
  const draftKey = buildNewWorkspaceDraftKey(draftId);
  const forkDraftSetup = usePendingWorkspaceDraftSetup(draftId);
  const draftContextScopeKey = useDraftWorkspaceAttachmentScopeKey(draftId);
  const visibleDraftContextScopeKeys = useMemo(
    () => resolveVisibleDraftContextScopeKeys({ isDraftHandoffActive, draftContextScopeKey }),
    [draftContextScopeKey, isDraftHandoffActive],
  );
  const chatDraft = useAgentInputDraft({
    draftKey,
    composer: buildComposerConfig({
      serverId: selectedServerId,
      workspaceDirectory: workspace?.workspaceDirectory ?? null,
      sourceDirectory: selectedSourceDirectory,
      initialSetup: forkDraftSetup?.setup,
    }),
  });
  const composerState = chatDraft.composerState;
  const [pickerSelection, dispatchPickerSelection] = useReducer(
    reducePickerSelection,
    initialPickerSelectionState,
  );
  const selectedItem = pickerSelection.selectedItem;

  const handleForgeChangeRequestDetected = useCallback(() => {
    dispatchPickerSelection({ type: "pr-detected" });
  }, []);

  const withConnectedConnection = useCallback(() => {
    const connectedConnection = getHostRuntimeStore().getDaemonConnection(selectedServerId);
    if (!connectedConnection?.isConnected) {
      throw new Error(t("newWorkspace.errors.hostDisconnected"));
    }
    return connectedConnection;
  }, [selectedServerId, t]);

  const connectionReady = isConnected && Boolean(connection);
  const hasSelectedSourceDirectory = selectedSourceDirectory !== null;
  const pickerQueryEnabled = pickerOpen && connectionReady && hasSelectedSourceDirectory;

  const { status: checkoutStatus } = useCheckoutStatusQuery({
    serverId: selectedServerId,
    cwd: selectedSourceDirectory ?? "",
  });

  const selectedHostPlacement = resolveSelectedHostPlacementState(
    selectedProject,
    selectedServerId,
  );
  const worktreeSupport = selectedHostPlacement.worktreeSupport;
  const hasActiveLocalWorkspace = selectedHostPlacement.hasActiveLocalWorkspace;
  const isPending = isNewWorkspacePending({ pendingAction, isDraftHandoffActive });
  const worktreesQueryEnabled = connectionReady && hasSelectedSourceDirectory;
  const projectWorktrees = useProjectWorktrees({
    connection: workspaceGitClient(connection),
    serverId: selectedServerId,
    cwd: selectedSourceDirectory,
    enabled: worktreesQueryEnabled && worktreeSupport !== "unsupported",
  });
  const existingWorktrees = useExistingWorktrees(projectWorktrees);
  const {
    effectiveIsolation,
    choice: isolationChoice,
    existingWorktreePath,
    chooseExistingWorktree,
    workingDirectory,
    setIsolation,
    canCreateWorktree,
    canSelectLocal,
    showRefPicker,
  } = useWorkspaceIsolation({
    worktreeSupport,
    projectIsolation,
    hasActiveLocalWorkspace,
    existingWorktrees,
    projectDirectory: selectedSourceDirectory,
  });
  const isOccupiedNonGitProject =
    selectedHostPlacement.placement !== null && !canCreateWorktree && !canSelectLocal;

  useEffect(() => {
    setExplicitBranchName("");
  }, [selectedProject?.viewKey]);

  const {
    pinnedBaseItem,
    occupiedCheckoutBranches,
    options,
    itemById,
    selectedOptionId,
    triggerLabel,
    displayItem: displayRefItem,
    createsBranch,
    isPickerFetching,
  } = useNewWorkspaceRefPickerData({
    connection: workspaceGitClient(connection),
    connectionReady,
    pickerQueryEnabled,
    selectedServerId,
    selectedSourceDirectory,
    debouncedPickerSearchQuery,
    pinnedBaseBranch,
    selectedItem,
    refActions: refActionByKind,
    checkoutStatus,
    placementOccupiedBranches: selectedHostPlacement.occupiedBranches,
    withConnectedConnection,
  });

  const showBranchInput = showRefPicker && createsBranch;

  const handleForgeChangeRequestAutoAttach = useCallback(
    (item: ForgeSearchItem) => {
      const headBranch = item.headRefName?.trim();
      if (headBranch && occupiedCheckoutBranches.has(headBranch)) {
        setErrorMessage(t("newWorkspace.errors.prBranchOccupied", { branch: headBranch }));
        return;
      }
      dispatchPickerSelection({
        type: "pr-added",
        item: { kind: "github-pr", item },
      });
    },
    [occupiedCheckoutBranches, t],
  );
  const visibleOptions = useMemo(
    () =>
      refListOptions({
        options,
        itemById,
        selectedOptionId,
        kind: pickerList,
        action: refAction,
      }),
    [itemById, options, pickerList, refAction, selectedOptionId],
  );
  const selectPickerItem = useCallback(
    (item: PickerItem) => {
      const nextAttachments = syncPickerPrAttachment({
        attachments: chatDraft.attachments,
        item,
      });

      dispatchPickerSelection({ type: "picker-selected", item });
      chatDraft.setAttachments(nextAttachments);
      setPickerOpen(false);
      requestComposerFocus();
    },
    [chatDraft],
  );

  const handleSelectOption = useCallback(
    (id: string) => {
      const item = itemById.get(id);
      if (!item) return;
      selectPickerItem(item);
    },
    [itemById, selectPickerItem],
  );

  const clearPickerSelectionForTargetChange = useCallback(
    (currentTargetId: string, nextTargetId: string) => {
      const nextAttachments = clearPickerPrAttachmentForTargetChange({
        attachments: chatDraft.attachments,
        currentTargetId,
        nextTargetId,
      });
      if (nextAttachments === chatDraft.attachments) return;
      chatDraft.setAttachments(nextAttachments);
      dispatchPickerSelection({ type: "target-changed" });
    },
    [chatDraft],
  );

  const handleSelectWorkspaceHost = useCallback(
    (id: string) => {
      handleSelectHost(id);
      clearPickerSelectionForTargetChange(selectedServerId, id);
      requestComposerFocus();
    },
    [clearPickerSelectionForTargetChange, handleSelectHost, selectedServerId],
  );

  const handleSelectProjectOption = useCallback(
    (id: string) => {
      // selectProjectOption enforces selectability (worktree-only when
      // multiplicity is off, any project when it's on); don't re-gate here on
      // canCreateWorktree or non-git projects become unselectable.
      selectProjectOption(id);
      setProjectPickerOpen(false);
      clearPickerSelectionForTargetChange(selectedProjectOptionId, id);
      requestComposerFocus();

      const targetProject = projectByOptionId.get(id);
      if (targetProject && targetProject.hosts.length > 0) {
        const isCurrentHostValid = targetProject.hosts.some((h) => h.serverId === selectedServerId);
        if (!isCurrentHostValid) {
          const nextHost = targetProject.hosts[0];
          if (nextHost) {
            handleSelectWorkspaceHost(nextHost.serverId);
          }
        }
      }
    },
    [
      clearPickerSelectionForTargetChange,
      handleSelectWorkspaceHost,
      projectByOptionId,
      selectProjectOption,
      selectedProjectOptionId,
      selectedServerId,
    ],
  );

  const handleAddProject = useCallback(() => {
    setProjectPickerOpen(false);
    openAddProjectPicker(selectedServerId);
  }, [openAddProjectPicker, selectedServerId]);

  const openPicker = useCallback(() => {
    setPickerOpen(true);
  }, []);

  const openProjectPicker = useCallback(() => {
    setProjectPickerOpen(true);
  }, []);

  // Cmd/Ctrl+P opens the project picker with its search focused so the user can
  // switch projects from the keyboard. Registered only while this screen is
  // mounted, so the shortcut doesn't swallow the browser's native print
  // elsewhere; gated on having projects to pick.
  const handleProjectPick = useCallback(() => {
    openProjectPicker();
    return true;
  }, [openProjectPicker]);
  useKeyboardActionHandler({
    handlerId: "new-workspace-project-pick",
    actions: PROJECT_PICK_ACTIONS,
    enabled: projectPickerOptions.length > 0,
    priority: 0,
    handle: handleProjectPick,
  });

  const openIsolationPicker = useCallback(() => {
    setIsolationPickerOpen(true);
  }, []);

  const handleIsolationPickerOpenChange = useCallback((nextOpen: boolean) => {
    setIsolationPickerOpen(nextOpen);
  }, []);

  // "New worktree" is omitted entirely (not disabled) when the project isn't a
  // git checkout, since worktree isolation is impossible there. "Existing worktree"
  // only appears once git worktree list returns at least one linked worktree.
  const isolationOptions = useMemo<ComboboxOptionType[]>(
    () =>
      buildIsolationOptions({
        directory: selectedSourceDirectory,
        t,
        canCreateWorktree,
        canSelectLocal,
        hasExistingWorktrees: existingWorktrees.length > 0,
      }),
    [canCreateWorktree, canSelectLocal, existingWorktrees.length, selectedSourceDirectory, t],
  );

  const handleSelectIsolationOption = useCallback(
    (id: string) => {
      if (id === "existing") {
        const firstWorktree = existingWorktrees[0];
        if (firstWorktree) {
          chooseExistingWorktree(firstWorktree.path);
        }
      } else {
        if (id !== "worktree" && !canSelectLocal) return;
        setIsolation(id === "worktree" ? "worktree" : "local");
      }
      setIsolationPickerOpen(false);
      requestComposerFocus();
    },
    [canSelectLocal, chooseExistingWorktree, existingWorktrees, setIsolation],
  );

  const renderIsolationOption = useCallback(
    ({
      option,
      selected,
      active,
      onPress,
    }: {
      option: ComboboxOptionType;
      selected: boolean;
      active: boolean;
      onPress: () => void;
    }) => {
      return (
        <IsolationOptionItem
          optionId={option.id}
          label={option.label}
          description={option.description}
          selected={selected}
          active={active}
          disabled={isPending || Boolean(option.disabled)}
          onPress={onPress}
          iconColor={theme.colors.foregroundMuted}
          iconSize={theme.iconSize.sm}
        />
      );
    },
    [isPending, theme.colors.foregroundMuted, theme.iconSize.sm],
  );

  const handleClearDraft = useCallback(() => {
    // No-op: screen navigates away on success, text should stay for retry on error
  }, []);

  const handlePickerOpenChange = useCallback((nextOpen: boolean) => {
    setPickerOpen(nextOpen);
    if (!nextOpen) {
      setPickerSearchQuery("");
    }
  }, []);

  const handleProjectPickerOpenChange = useCallback((nextOpen: boolean) => {
    setProjectPickerOpen(nextOpen);
  }, []);

  const ensureWorkspace = useCallback(
    async (input: {
      cwd: string;
      prompt: string;
      attachments: AgentAttachment[];
      withInitialAgent: boolean;
    }) => {
      if (createdWorkspace) {
        return createdWorkspace;
      }
      if (selectedProject && (!selectedSourceDirectory || !workingDirectory)) {
        throw new Error("Choose a host for this project");
      }
      if (isOccupiedNonGitProject) {
        throw new Error(t("newWorkspace.errors.nonGitProjectOccupied"));
      }
      const connectedConnection = withConnectedConnection();
      const createsWorktree = effectiveIsolation === "worktree";
      const checkoutStatusForCreate =
        createsWorktree && selectedSourceDirectory
          ? await ensureCheckoutStatus({
              queryClient,
              connection: connectedConnection.workspaceGit,
              serverId: selectedServerId,
              cwd: selectedSourceDirectory,
            })
          : null;
      const checkoutRequest = checkoutStatusForCreate
        ? checkoutRequestOrExplain(() => {
            const resolvedBaseItem = resolveNewWorkspaceBaseItem({
              selectedItem,
              pinnedBaseItem,
              checkoutStatus: checkoutStatusForCreate,
            });
            const resolvedAction = resolvedBaseItem
              ? refActionByKind[resolvedBaseItem.kind]
              : refActionByKind.branch;
            if (resolvedAction === "checkout" && resolvedBaseItem?.kind === "branch") {
              const branchName = branchNameFromRef(resolvedBaseItem.name);
              const holder = worktreeHoldingBranch(projectWorktrees, branchName);
              if (holder) throw new BranchInWorktreeError({ branchName, worktree: holder });
            }
            return pickerItemToCheckoutRequest(resolvedBaseItem, resolvedAction);
          }, t)
        : undefined;
      const usesExplicitBranch = createsWorktree && startsNewBranch(checkoutRequest);
      const explicitBranch =
        usesExplicitBranch && explicitBranchName.trim() ? explicitBranchName : "";
      if (explicitBranch && !isValidRenameBranchRef(explicitBranch)) {
        throw new Error(t("newWorkspace.errors.invalidBranchName"));
      }
      const normalizedWorkspace = await createMultiplicityWorkspace({
        connection: connectedConnection.workspaceGit,
        isolation: effectiveIsolation,
        project: selectedProject,
        sourceDirectory: workingDirectory,
        checkoutRequest,
        explicitBranchName: explicitBranch,
        withInitialAgent: input.withInitialAgent,
        prompt: input.prompt,
        attachments: input.attachments,
        mergeWorkspaces,
        serverId: selectedServerId,
        createFailedMessage: t("newWorkspace.errors.createWorktreeFailed"),
      });
      setCreatedWorkspace(normalizedWorkspace);
      return normalizedWorkspace;
    },
    [
      createdWorkspace,
      effectiveIsolation,
      explicitBranchName,
      isOccupiedNonGitProject,
      mergeWorkspaces,
      pinnedBaseItem,
      projectWorktrees,
      queryClient,
      refActionByKind,
      selectedItem,
      selectedProject,
      selectedServerId,
      selectedSourceDirectory,
      t,
      withConnectedConnection,
      workingDirectory,
    ],
  );

  const handleSubmitNewWorkspace = useCallback(
    async (payload: MessagePayload) => {
      try {
        setErrorMessage(null);
        await composerState?.persistFormPreferences();
        await updateFormPreferences({ launchTarget });
        if (isEmptyWorkspaceSubmission(payload)) {
          setPendingAction("empty");
          let outcome: SubmitOutcome = "background";
          await runCreateEmptyWorkspace({
            payload,
            ensureWorkspace,
            serverId: selectedServerId,
            navigate: (targetServerId, workspaceId) => {
              if (!isStillOnCreateScreen()) {
                return;
              }
              outcome = "navigated";
              navigateToWorkspace({ serverId: targetServerId, workspaceId });
            },
          });
          // Nothing navigated, so this screen may still be mounted under another route. Release
          // the pending lock it would otherwise keep forever.
          if (outcome === "background") {
            setPendingAction(null);
          }
          return;
        }

        setPendingAction("chat");
        const outcome = await runCreateChatAgent({
          payload,
          composerState,
          forkDraftSetup,
          ensureWorkspace,
          serverId: selectedServerId,
          clearDraft: chatDraft.clear,
          draftKey,
          draftId,
          draftContextScopeKey,
          resolveConnection: withConnectedConnection,
          isStillOnCreateScreen,
          labels: {
            composerStateRequired: t("newWorkspace.errors.composerStateRequired"),
            selectModel: t("newWorkspace.errors.selectModel"),
          },
        });
        if (outcome === "background") {
          setPendingAction(null);
        }
      } catch (error) {
        const message = toErrorMessage(error);
        setPendingAction(null);
        setErrorMessage(message);
        toast.error(message);
      }
    },
    [
      composerState,
      draftContextScopeKey,
      draftId,
      chatDraft.clear,
      draftKey,
      ensureWorkspace,
      forkDraftSetup,
      isStillOnCreateScreen,
      launchTarget,
      selectedServerId,
      t,
      toast,
      updateFormPreferences,
      withConnectedConnection,
    ],
  );

  const terminalAppearance = useSettings((settings) => settings.terminalAppearance);
  const handleSubmitTerminalLaunch = useCallback(async () => {
    try {
      setErrorMessage(null);
      await updateFormPreferences({ launchTarget });
      setPendingAction("terminal");
      let outcome: SubmitOutcome = "background";
      await runCreateTerminalWorkspace({
        cwd: selectedSourceDirectory ?? "",
        prompt: terminalPromptText,
        ensureWorkspace,
        createTerminal: async (input) => {
          const connectedConnection = withConnectedConnection();
          const createdTerminal = await connectedConnection.terminal.createTerminal(
            input.workspaceDirectory,
            undefined,
            undefined,
            {
              workspaceId: input.workspaceId,
              defaultColors: terminalDefaultColors(resolveTerminalTheme(theme, terminalAppearance)),
            },
          );
          const terminal = createdTerminal.terminal;
          if (!terminal) {
            throw new Error(createdTerminal.error ?? t("newWorkspace.errors.createWorktreeFailed"));
          }
          queryClient.setQueryData<ListTerminalsPayload>(
            buildTerminalsQueryKey(selectedServerId, input.workspaceDirectory, input.workspaceId),
            (current) =>
              upsertCreatedTerminalPayload({
                current,
                terminal,
                workspaceDirectory: input.workspaceDirectory,
              }),
          );
          return { terminalId: terminal.id };
        },
        sendTerminalInput: (terminalId, data) => {
          withConnectedConnection().terminal.sendTerminalInput(terminalId, {
            type: "input",
            data,
          });
        },
        serverId: selectedServerId,
        // The terminal is spawned and fed its command before this runs, so skipping the
        // navigation costs nothing: it is standalone, and `reconcileTabs` auto-opens standalone
        // terminals when the workspace is next visited.
        navigate: (targetServerId, workspaceId, target) => {
          if (!isStillOnCreateScreen()) {
            return;
          }
          outcome = "navigated";
          navigateToWorkspace({ serverId: targetServerId, workspaceId, target });
        },
      });
      if (outcome === "background") {
        setPendingAction(null);
      }
    } catch (error) {
      const message = toErrorMessage(error);
      setPendingAction(null);
      setErrorMessage(message);
      toast.error(message);
    }
  }, [
    ensureWorkspace,
    isStillOnCreateScreen,
    launchTarget,
    queryClient,
    selectedServerId,
    selectedSourceDirectory,
    t,
    terminalPromptText,
    terminalAppearance,
    theme,
    toast,
    updateFormPreferences,
    withConnectedConnection,
  ]);

  const renderPickerOption = useCallback(
    (props: {
      option: ComboboxOptionType;
      selected: boolean;
      active: boolean;
      onPress: () => void;
    }) => (
      <NewWorkspacePickerOption
        {...props}
        itemById={itemById}
        action={refAction}
        worktrees={projectWorktrees}
        isPending={isPending}
      />
    ),
    [isPending, itemById, projectWorktrees, refAction],
  );

  const renderProjectOption = useCallback(
    (props: {
      option: ComboboxOptionType;
      selected: boolean;
      active: boolean;
      onPress: () => void;
    }) => (
      <NewWorkspaceProjectPickerOption
        {...props}
        projectByOptionId={projectByOptionId}
        projectIconDataByProjectViewKey={projectIconDataByProjectViewKey}
        selectedServerId={selectedServerId}
        isPending={isPending}
      />
    ),
    [isPending, projectByOptionId, projectIconDataByProjectViewKey, selectedServerId],
  );

  const contentLayout = getContentLayout({ isCompact });

  const agentControlsWithDisabled = useMemo(
    () =>
      composerState
        ? {
            ...composerState.agentControls,
            disabled: isPending,
          }
        : undefined,
    [composerState, isPending],
  );

  const { pickerSearchPlaceholder, pickerEmptyText } = resolveRefPickerCopy({
    pickerList,
    branchFetching: isPickerFetching,
    prFetching: isPickerFetching,
    t,
  });
  const pickerToolbar = useMemo(
    () => (
      <RefPickerToolbar
        list={pickerList}
        onListChange={setPickerList}
        action={refAction}
        onActionChange={setRefAction}
      />
    ),
    [pickerList, refAction, setRefAction],
  );

  const formStack = useNewWorkspaceFormStack({
    isCompact,
    isPending,
    onContextSelected: requestComposerFocus,
    project: {
      anchorRef: projectPickerAnchorRef,
      open: openProjectPicker,
      options: projectPickerOptions,
      triggerLabel: projectTriggerLabel,
      selectedProject,
      iconDataByProjectViewKey: projectIconDataByProjectViewKey,
      selectedOptionId: selectedProjectOptionId,
      onSelect: handleSelectProjectOption,
      onAddProject: handleAddProject,
      openState: projectPickerOpen,
      onOpenChange: handleProjectPickerOpenChange,
      renderOption: renderProjectOption,
    },
    host: {
      allHosts: availableHosts,
      systemHosts: allHosts,
      selectedServerId,
      onSelect: handleSelectWorkspaceHost,
      openState: hostPickerOpen,
      onOpenChange: handleHostPickerOpenChange,
      anchorRef: hostPickerAnchorRef,
      open: openHostPicker,
    },
    isolation: {
      anchorRef: isolationPickerAnchorRef,
      open: openIsolationPicker,
      choice: isolationChoice,
      options: isolationOptions,
      onSelect: handleSelectIsolationOption,
      openState: isolationPickerOpen,
      onOpenChange: handleIsolationPickerOpenChange,
      renderOption: renderIsolationOption,
      canCreateWorktree,
      existingWorktrees,
      existingWorktreePath,
      onChooseExistingWorktree: chooseExistingWorktree,
    },
    base: {
      anchorRef: pickerAnchorRef,
      open: openPicker,
      selectedSourceDirectory,
      selectedItem: displayRefItem,
      triggerLabel,
      options: visibleOptions,
      selectedOptionId,
      onSelect: handleSelectOption,
      openState: pickerOpen,
      onOpenChange: handlePickerOpenChange,
      setSearchQuery: setPickerSearchQuery,
      searchPlaceholder: pickerSearchPlaceholder,
      emptyText: pickerEmptyText,
      toolbar: pickerToolbar,
      renderOption: renderPickerOption,
      showRefPicker,
    },
    branch: {
      value: explicitBranchName,
      onChange: setExplicitBranchName,
      visible: showBranchInput,
    },
    launch: {
      target: launchTarget,
      onChange: setManualLaunchTarget,
      disabled: isPending,
    },
  });

  const importSession = useImportSession({ serverId: selectedServerId });
  const compactImportButton = useMemo(
    () => (
      <div className="md:hidden">
        <NewWorkspaceImportButton
          onOpen={importSession.open}
          disabled={isPending}
          testID="new-workspace-import-session"
        />
      </div>
    ),
    [importSession.open, isPending],
  );
  const screenHeaderLeft = useMemo(() => <SidebarMenuToggle />, []);
  const displayedError = resolveDisplayedNewWorkspaceError({
    errorMessage,
    isOccupiedNonGitProject,
    t,
  });

  return (
    <FileDropZone className="flex min-h-0 flex-1 flex-col bg-background select-none">
      <ScreenHeader left={screenHeaderLeft} right={compactImportButton} borderless />
      {importSession.sheet}
      <div className={contentLayout.className} style={contentLayout.style}>
        <div className="w-full" style={CONTENT_WIDTH_STYLE}>
          <KeyboardTranslateView>
            <div className="mb-8 pr-4 pl-6 max-md:hidden">
              <h1 className="text-xl leading-[normal] font-normal text-foreground">
                {t("newWorkspace.title")}
              </h1>
            </div>
            {formStack}
            {isTerminalLaunch ? (
              <Composer
                key="terminal"
                externalKeyboardShift
                inputMode="terminal"
                placeholder={t("newWorkspace.launch.commandPlaceholder")}
                agentId={draftKey}
                serverId={selectedServerId}
                isPaneFocused={true}
                onSubmitMessage={handleSubmitTerminalLaunch}
                allowEmptySubmit={true}
                submitButtonAccessibilityLabel={t("newWorkspace.launch.submit")}
                submitButtonTestID="new-workspace-launch-submit"
                isSubmitLoading={isPending}
                submitBehavior="preserve-and-lock"
                blurOnSubmit={true}
                value={terminalPromptText}
                onChangeText={setTerminalPromptText}
                textReplacement={terminalTextReplacement}
                attachments={NO_TERMINAL_ATTACHMENTS}
                onChangeAttachments={noopChangeAttachments}
                cwd={selectedSourceDirectory ?? ""}
                clearDraft={noopClearDraft}
                autoFocus
                autoFocusKey={launchFocusKey}
              />
            ) : (
              <Composer
                key="chat"
                externalKeyboardShift
                agentId={draftKey}
                serverId={selectedServerId}
                isPaneFocused={true}
                onSubmitMessage={handleSubmitNewWorkspace}
                allowEmptySubmit={true}
                submitButtonAccessibilityLabel={t("newWorkspace.create")}
                submitButtonTestID="workspace-create-submit"
                submitIcon="return"
                isSubmitLoading={isPending}
                waitForForgeAutoAttachOnSubmit
                submitBehavior="preserve-and-lock"
                blurOnSubmit={true}
                value={chatDraft.text}
                onChangeText={chatDraft.editText}
                textReplacement={chatDraft.textReplacement}
                attachments={chatDraft.attachments}
                attachmentScopeKeys={visibleDraftContextScopeKeys}
                onChangeAttachments={chatDraft.setAttachments}
                onForgeChangeRequestDetected={handleForgeChangeRequestDetected}
                onForgeChangeRequestAutoAttach={handleForgeChangeRequestAutoAttach}
                cwd={selectedSourceDirectory ?? ""}
                clearDraft={handleClearDraft}
                autoFocus
                autoFocusKey={launchFocusKey}
                commandDraftConfig={composerState?.commandDraftConfig}
                agentControls={agentControlsWithDisabled}
              />
            )}
            {isCompact ? null : (
              <div className="mt-4 px-4">
                <NewWorkspaceImportButton
                  onOpen={importSession.open}
                  disabled={isPending}
                  testID="new-workspace-import-session-desktop"
                />
              </div>
            )}
            {displayedError ? (
              <p className="text-sm leading-5 text-destructive">{displayedError}</p>
            ) : null}
          </KeyboardTranslateView>
        </div>
      </div>
      <LauncherSetup />
    </FileDropZone>
  );
}
