// Port of archive/expo-app:packages/app/src/composer/index.tsx. The composer logic is the Expo file's (drafts,
// attachments, forge links, slash commands, autocomplete, queue, send/steer/interrupt, keyboard
// actions); the view is DOM and Tailwind.
// Converted from the Expo file by archive/expo-app:web/scripts/port/composer.py; edit it directly.
import { useSharedQueue, restoreQueueAttachments, type SharedRow } from "./shared-queue";
import type { ProviderSwitch } from "@/protocol/messages";
import {
  failProviderSwitch,
  settleCommittedProviderSwitch,
  captureProviderSwitch,
  settleProviderSwitch,
  useProviderSwitch,
} from "@/composer/provider-switch/store";
import { Item, ItemActions, ItemContent, ItemDescription } from "@/ui/item";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { Spinner } from "@/ui/spinner";
import type { TFunction } from "i18next";
import {
  useState,
  useEffect,
  useRef,
  useCallback,
  useMemo,
  memo,
  type CSSProperties,
  type ReactElement,
  type ReactNode,
} from "react";
import { cn } from "cn";
import { useTranslation } from "react-i18next";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useShallow } from "zustand/shallow";
import {
  ArrowUp,
  CircleDot,
  ClipboardPaste,
  FileText,
  GitPullRequest,
  Image as ImageIcon,
  Paperclip,
  Pencil,
  Square,
  X,
} from "lucide-react";
import * as Clipboard from "@/platform/clipboard";
import { FOOTER_HEIGHT } from "@/constants/layout";
import {
  AgentControls,
  DraftAgentControls,
  type DraftAgentControlsProps,
} from "@/composer/agent-controls";
import { ContextWindowMeter } from "@/composer/context-window-meter";
import { KeyboardTranslateView } from "@/keyboard/translate-view";
import { useImageAttachmentPicker } from "@/composer/use-image-attachment-picker";
import { selectAgentTurnPresentation, useSessionStore } from "@/stores/session-store";
import { useFilePicker } from "@/hooks/use-file-picker";
import { useFileDrop } from "@/attachments/file-drop/use-file-drop";
import type { DroppedItem } from "@/attachments/file-drop/types";
import {
  MessageInput,
  type AttachmentMenuItem,
  type ComposerKeyPressEvent,
  type MessageInputRef,
} from "@/composer/input/input";
import type { ImageAttachment, MessagePayload, TextReplacement } from "@/composer/types";
import { ICON_SIZE, type Theme } from "@/styles/theme";
import type { DraftCommandConfig } from "@/hooks/use-agent-commands-query";
import { encodeImages } from "@/attachments/encode-images";
import { focusWithRetries } from "@/platform/web-focus";
import {
  cancelComposerAgent,
  dispatchComposerAgentMessage,
  editQueuedComposerMessage,
  findForgeItemByOption,
  isAttachmentSelectedForForgeItem,
  openComposerAttachment,
  pickAndPersistImages,
  queueComposerMessage,
  removeComposerAttachmentAtIndex,
  sendQueuedComposerMessageNow,
  toggleForgeAttachmentFromPicker,
  uploadFileAttachments,
  type AttachmentPersister,
  type QueueWriter,
  type QueuedComposerMessage,
} from "@/composer/actions";
import { useToast } from "@/contexts/toast-context";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { Shortcut } from "@/widgets/shortcut";
import { useShortcutKeys } from "@/hooks/use-shortcut-keys";
import { AutocompletePopover } from "@/widgets/autocomplete-popover";
import type { AutocompleteOption } from "@/widgets/autocomplete";
import { ComposerRecall, sentPrompts } from "./recall";
import { useAgentAutocomplete } from "@/composer/use-agent-autocomplete";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import {
  deleteAttachments,
  persistAttachmentFromBlob,
  persistAttachmentFromDataUrl,
  persistAttachmentFromFileUri,
} from "@/attachments/service";
import { resolveAgentControlsMode } from "@/composer/agent-controls/mode";
import { resolveComposerInputMode, type ComposerInputMode } from "@/composer/input-mode";
import { resolveActiveSendBehavior } from "@/composer/input/state";
import { useKeyboardActionHandler } from "@/hooks/use-keyboard-action-handler";
import type { KeyboardActionDefinition } from "@/keyboard/keyboard-action-dispatcher";
import type { MessageInputKeyboardActionKind } from "@/keyboard/actions";
import type { FailedMessage } from "@/composer/outbox";
import { generateMessageId } from "@/timeline/stream";
import { trackOutboxSend } from "@/composer/track-outbox-send";
import { submitAgentInput } from "@/composer/submit";
import { createMessageSubmissionWriter } from "@/composer/submission/writer";
import { ComposerKeyboardScopeProvider, useComposerKeyboardScope } from "@/composer/keyboard-scope";
import { useAppSettings } from "@/hooks/use-settings";
import { RenderProfile } from "@/performance/render-profiler";
import { AfterPaintPublication } from "@/composer/after-paint-publication";
import type { ForgeSearchItem } from "@/protocol/messages";
import type {
  ComposerAttachment,
  UserComposerAttachment,
  WorkspaceFileComposerAttachment,
  WorkspaceComposerAttachment,
} from "@/attachments/types";
import type { PickedFile } from "@/attachments/picked-file";
import { composerWorkspaceAttachment } from "@/composer/attachments/workspace";
import { useWorkspaceAttachmentsForScopes } from "@/attachments/workspace-attachments-store";
import { droppedItemsToPickedFiles } from "@/composer/attachments/drop";
import { getFileTypeLabel } from "@/attachments/file-types";
import { Combobox, ComboboxItem, type ComboboxOption } from "@/widgets/combobox";
import { useAttachmentPreviewUrl } from "@/attachments/use-attachment-preview-url";
import {
  Attachment,
  AttachmentAction,
  AttachmentActions,
  AttachmentContent,
  AttachmentDescription,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
} from "@/ui/attachment";
import { AttachmentLightbox, type ImageLightboxSource } from "@/attachments/attachment-lightbox";
import { openExternalUrl } from "@/platform/open-external-url";
import { useForgeSearchQuery } from "@/git/use-forge-search-query";
import { useCheckoutStatusQuery } from "@/git/use-status-query";
import { useCheckoutPrStatusQuery } from "@/git/use-pr-status-query";
import { getForgePresentation } from "@/git/forge";
import { ForgeBrandIcon } from "@/git/forge-icon";
import { useComposerForgeAutoAttach } from "@/composer/forge-auto-attach";
import { readClipboardImage } from "@/composer/clipboard-image";
import { normalizeNativePastedImages, type NativePastedFile } from "@/composer/native-pasted-image";
import { resolveAppSlashCommand, type AppSlashCommand } from "@/app-slash-commands";
import {
  appendWorkspaceFileAttachment,
  getWorkspaceFileAttachmentKey,
  getWorkspaceFileAttachmentSubtitle,
} from "@/attachments/workspace-file";
import {
  resolveWorkspaceFileDrop,
  type WorkspaceFileDragPayload,
} from "@/attachments/workspace-file-drag";
import { withTheme } from "@/app/theme-object";
import { Button } from "@/ui/button";
import type { AttachmentMetadata } from "@/types/attachment";

const composerImageAttachmentPersister: Pick<
  AttachmentPersister,
  "persistFromBlob" | "persistFromDataUrl" | "persistFromFileUri"
> = {
  persistFromBlob: persistAttachmentFromBlob,
  persistFromDataUrl: persistAttachmentFromDataUrl,
  persistFromFileUri: persistAttachmentFromFileUri,
};

type QueuedMessage = QueuedComposerMessage & {
  shared?: SharedRow;
  pending?: boolean;
  heldByHost?: boolean;
};

type AttachmentListUpdater =
  | UserComposerAttachment[]
  | ((prev: UserComposerAttachment[]) => UserComposerAttachment[]);

const EMPTY_ATTACHMENT_SCOPE_KEYS: readonly string[] = [];

function resolveComposerButtonIconSize(): number {
  return ICON_SIZE.md;
}

function resolveIsComposerLocked(
  submitBehavior: "clear" | "preserve-and-lock",
  isSubmitLoading: boolean,
): boolean {
  return submitBehavior === "preserve-and-lock" && isSubmitLoading;
}

function resolveKeyboardPriority(isMessageInputFocused: boolean): number {
  return isMessageInputFocused ? 200 : 100;
}

function resolveIsDesktopWebBreakpoint(isMobile: boolean): boolean {
  return !isMobile;
}

function resolveCompactLayout(override: boolean | undefined, formFactor: boolean): boolean {
  return override ?? formFactor;
}

function resolveMessagePlaceholder(
  inputMode: ComposerInputMode,
  isDesktopWebBreakpoint: boolean,
  t: TFunction,
  override: string | undefined,
): string {
  if (override !== undefined) {
    return override;
  }
  if (inputMode === "terminal") {
    return t("composer.placeholders.terminal");
  }
  return isDesktopWebBreakpoint
    ? t("composer.placeholders.desktop")
    : t("composer.placeholders.mobile");
}

function resolveGithubSearchEnabled(
  isGithubPickerOpen: boolean,
  isConnected: boolean,
  cwd: string,
): boolean {
  return isGithubPickerOpen && isConnected && cwd.trim().length > 0;
}

function resolveCheckoutRemoteUrl(
  checkoutStatus: ReturnType<typeof useCheckoutStatusQuery>["status"],
): string | null {
  return checkoutStatus?.remoteUrl ?? null;
}

function buildAgentStateSelector(serverId: string, agentId: string) {
  return (state: ReturnType<typeof useSessionStore.getState>) => {
    const agent = state.sessions[serverId]?.agents?.get(agentId) ?? null;
    return {
      status: agent?.status ?? null,
      rewindPending: !!agent?.rewindRecovery,
      contextWindowMaxTokens: agent?.lastUsage?.contextWindowMaxTokens ?? null,
      contextWindowUsedTokens: agent?.lastUsage?.contextWindowUsedTokens ?? null,
      totalCostUsd: agent?.lastUsage?.totalCostUsd ?? null,
      model: agent?.model ?? null,
      provider: agent?.provider ?? null,
    };
  };
}

function renderContextWindowMeter(
  serverId: string,
  agentId: string,
  contextWindowMaxTokens: number | null,
  contextWindowUsedTokens: number | null,
  totalCostUsd: number | null,
  showPercentage: boolean,
  pending: boolean,
  glyphSize: number,
): ReactElement | null {
  return (
    <ContextWindowMeter
      serverId={serverId}
      agentId={agentId}
      maxTokens={contextWindowMaxTokens}
      usedTokens={contextWindowUsedTokens}
      totalCostUsd={totalCostUsd}
      showPercentage={showPercentage}
      pending={pending}
      glyphSize={glyphSize}
    />
  );
}

function resolveContextWindowPlacement(
  meter: ReactElement | null,
  reserveSlot: boolean,
): ReactNode {
  return reserveSlot ? (
    <span className="flex size-7 shrink-0 items-center justify-center">{meter}</span>
  ) : null;
}

interface RenderLeftContentArgs {
  agentControls: DraftAgentControlsProps | undefined;
  agentId: string;
  serverId: string;
  focusInput: () => void;
  isCompactLayout: boolean;
  showAgentControls: boolean;
}

function renderLeftContent(args: RenderLeftContentArgs): ReactElement | null {
  const { agentControls, agentId, serverId, focusInput, isCompactLayout } = args;
  if (!args.showAgentControls) return null;
  if (resolveAgentControlsMode(agentControls) === "draft" && agentControls) {
    return <DraftAgentControls {...agentControls} isCompactLayout={isCompactLayout} />;
  }
  return (
    <AgentControls
      agentId={agentId}
      serverId={serverId}
      onDropdownClose={focusInput}
      isCompactLayout={isCompactLayout}
    />
  );
}

interface RenderAttachmentTrayArgs {
  selectedAttachments: ComposerAttachment[];
  isComposerLocked: boolean;
  handleOpenAttachment: (attachment: ComposerAttachment) => void;
  handleRemoveAttachment: (index: number) => void;
  labels: {
    openImage: string;
    removeImage: string;
    removeFile: string;
    openGithub: (kind: string, numberLabel: string) => string;
    removeGithub: (kind: string, numberLabel: string) => string;
  };
}

function renderAttachmentTray(args: RenderAttachmentTrayArgs): ReactElement | null {
  const {
    selectedAttachments,
    isComposerLocked,
    handleOpenAttachment,
    handleRemoveAttachment,
    labels,
  } = args;
  if (selectedAttachments.length === 0) return null;
  return (
    <div className="flex flex-wrap gap-2" data-testid="composer-attachment-tray">
      {selectedAttachments.map((attachment, index) =>
        renderComposerAttachmentPill({
          attachment,
          index,
          disabled: isComposerLocked,
          onOpen: handleOpenAttachment,
          onRemove: handleRemoveAttachment,
          labels,
        }),
      )}
    </div>
  );
}

interface RenderQueueTrackArgs {
  compact: boolean;
  sharedActions: Pick<QueuedMessageRowProps, "onEdit" | "onRemove" | "onSendNow">;
  queuedMessages: readonly QueuedMessage[];
  handleEditQueuedMessage: (id: string) => void;
  handleRemoveQueuedMessage: (id: string) => void;
  handleSendQueuedNow: (id: string) => Promise<void>;
  editLabel: string;
  sendNowLabel: string;
}

function renderQueueTrack(args: RenderQueueTrackArgs): ReactElement | null {
  const { queuedMessages, handleEditQueuedMessage, handleSendQueuedNow, editLabel, sendNowLabel } =
    args;
  if (queuedMessages.length === 0) return null;
  return (
    <div
      className={cn(
        "flex min-h-0 shrink-[1000] flex-col gap-2 overflow-y-auto overscroll-contain",
        args.compact ? "max-h-[min(25dvh,8.75rem)]" : "max-h-[min(25dvh,15rem)]",
      )}
    >
      {queuedMessages.map((item) => (
        <QueuedMessageRow
          key={item.shared ? "shared:" + item.id : "private:" + item.id}
          item={item}
          onEdit={item.shared ? args.sharedActions.onEdit : handleEditQueuedMessage}
          onRemove={item.shared ? args.sharedActions.onRemove : args.handleRemoveQueuedMessage}
          onSendNow={item.shared ? args.sharedActions.onSendNow : handleSendQueuedNow}
          editLabel={editLabel}
          sendNowLabel={sendNowLabel}
        />
      ))}
    </div>
  );
}

interface RenderComposerAttachmentPillArgs {
  attachment: ComposerAttachment;
  index: number;
  disabled: boolean;
  onOpen: (attachment: ComposerAttachment) => void;
  onRemove: (index: number) => void;
  labels: RenderAttachmentTrayArgs["labels"];
}

function renderComposerAttachmentPill(args: RenderComposerAttachmentPillArgs): ReactElement {
  const { attachment, index, disabled, onOpen, onRemove, labels } = args;
  if (attachment.kind === "image") {
    return (
      <ImageAttachmentPill
        key={attachment.metadata.id}
        attachment={attachment}
        index={index}
        disabled={disabled}
        onOpen={onOpen}
        onRemove={onRemove}
        openLabel={labels.openImage}
        removeLabel={labels.removeImage}
      />
    );
  }
  if (attachment.kind === "file") {
    return (
      <FileAttachmentPill
        key={attachment.attachment.id}
        attachment={attachment}
        index={index}
        disabled={disabled}
        onRemove={onRemove}
        removeLabel={labels.removeFile}
      />
    );
  }
  if (attachment.kind === "workspace_file") {
    return (
      <WorkspaceFileAttachmentPill
        key={`workspace-file:${getWorkspaceFileAttachmentKey(attachment)}`}
        attachment={attachment}
        index={index}
        disabled={disabled}
        onRemove={onRemove}
        removeLabel={labels.removeFile}
      />
    );
  }
  if (composerWorkspaceAttachment.is(attachment)) {
    return composerWorkspaceAttachment.renderPill({
      attachment,
      index,
      disabled,
      onOpen,
      onRemove,
    });
  }
  return (
    <GithubAttachmentPill
      key={`${attachment.item.kind}:${attachment.item.number}`}
      attachment={attachment}
      index={index}
      disabled={disabled}
      onOpen={onOpen}
      onRemove={onRemove}
      openLabel={labels.openGithub}
      removeLabel={labels.removeGithub}
    />
  );
}

function resolveErrorMessage(error: unknown): string | null {
  if (error instanceof Error) return error.message;
  if (typeof error === "string") return error;
  return null;
}

function focusMessageInputWithPlatformStrategy(messageInputRef: {
  current: MessageInputRef | null;
}): void {
  focusWithRetries({
    focus: () => messageInputRef.current?.focus(),
    isFocused: () => {
      const el = messageInputRef.current?.getNativeElement?.() ?? null;
      const active = typeof document !== "undefined" ? document.activeElement : null;
      return Boolean(el) && active === el;
    },
  });
}

interface DispatchComposerKeyboardActionArgs {
  action: KeyboardActionDefinition;
  isPaneFocused: boolean;
  messageInputRef: { current: MessageInputRef | null };
  isAgentRunning: boolean;
  isCancellingAgent: boolean;
  isConnected: boolean;
  handleCancelAgent: () => void;
  focusMessageInputForKeyboardAction: () => void;
}

function dispatchComposerKeyboardAction(args: DispatchComposerKeyboardActionArgs): boolean {
  const {
    action,
    isPaneFocused,
    messageInputRef,
    isAgentRunning,
    isCancellingAgent,
    isConnected,
    handleCancelAgent,
    focusMessageInputForKeyboardAction,
  } = args;
  if (!isPaneFocused) return false;

  if (action.id === "agent.interrupt") {
    if (!isAgentRunning || isCancellingAgent || !isConnected) return false;
    handleCancelAgent();
    return true;
  }

  if (action.id === "message-input.focus") {
    focusMessageInputForKeyboardAction();
    return true;
  }

  const passthroughAction = resolveMessageInputPassthroughAction(action.id);
  if (!passthroughAction) return false;
  const result = messageInputRef.current?.runKeyboardAction(passthroughAction);
  if (passthroughAction === "send") {
    return result ?? false;
  }
  return true;
}

function ComposerKeyboardRegistration({
  messageInputRef,
  isAgentRunning,
  isCancellingAgent,
  isConnected,
  handleCancelAgent,
  focusMessageInputForKeyboardAction,
  isMessageInputFocused,
  handlerId,
}: Omit<DispatchComposerKeyboardActionArgs, "action" | "isPaneFocused"> & {
  isMessageInputFocused: boolean;
  handlerId: string;
}) {
  const { isActiveComposer } = useComposerKeyboardScope();
  const handleKeyboardAction = useCallback(
    (action: KeyboardActionDefinition): boolean =>
      dispatchComposerKeyboardAction({
        action,
        isPaneFocused: isActiveComposer,
        messageInputRef,
        isAgentRunning,
        isCancellingAgent,
        isConnected,
        handleCancelAgent,
        focusMessageInputForKeyboardAction,
      }),
    [
      focusMessageInputForKeyboardAction,
      handleCancelAgent,
      isActiveComposer,
      isAgentRunning,
      isCancellingAgent,
      isConnected,
      messageInputRef,
    ],
  );

  useKeyboardActionHandler({
    handlerId,
    actions: ["agent.interrupt", "message-input.focus", "message-input.send"],
    enabled: isActiveComposer,
    priority: resolveKeyboardPriority(isMessageInputFocused),
    isActive: () => isActiveComposer,
    handle: handleKeyboardAction,
  });
  return null;
}

function ComposerAutocomplete(props: React.ComponentProps<typeof AutocompletePopover>) {
  const { isActiveComposer } = useComposerKeyboardScope();
  return <AutocompletePopover {...props} visible={isActiveComposer && props.visible} />;
}

function resolveMessageInputPassthroughAction(
  actionId: string,
): MessageInputKeyboardActionKind | null {
  switch (actionId) {
    case "message-input.send":
      return "send";
    default:
      return null;
  }
}

interface QueuedMessageRowProps {
  item: QueuedMessage;
  onEdit: (id: string) => void;
  onRemove: (id: string) => void;
  onSendNow: (id: string) => void;
  editLabel: string;
  sendNowLabel: string;
}

function QueuedMessageRow({
  item,
  onEdit,
  onRemove,
  onSendNow,
  editLabel,
  sendNowLabel,
}: QueuedMessageRowProps) {
  const { t } = useTranslation();
  const handleRemove = useCallback(() => onRemove(item.id), [onRemove, item.id]);
  const handleEdit = useCallback(() => {
    onEdit(item.id);
  }, [onEdit, item.id]);
  const handleSendNow = useCallback(() => {
    onSendNow(item.id);
  }, [onSendNow, item.id]);
  const disabled = item.pending || (item.shared && item.shared.state !== "queued");
  return (
    <Item
      variant="muted"
      size="sm"
      className="shrink-0 flex-nowrap"
      aria-busy={item.pending || item.shared?.state === "dispatching"}
    >
      <ItemContent className="min-w-0">
        {item.shared && (
          <ItemDescription className="truncate">
            {item.shared.author || item.shared.accountId}
            {item.shared.attachmentCount > 0 &&
              t("composer.attachments.queueFiles", { count: item.shared.attachmentCount })}
          </ItemDescription>
        )}
        {item.shared?.state === "unknown" && (
          <span role="alert" className="text-xs text-destructive">
            {t("composer.attachments.deliveryUnknown")}
          </span>
        )}
        <ItemDescription className="line-clamp-2 text-foreground">{item.text}</ItemDescription>
        {item.providerSwitch && (
          <ItemDescription>
            {t(item.held ? "providerSwitch.failed" : "providerSwitch.staged", {
              provider: item.providerSwitch.provider,
            })}
          </ItemDescription>
        )}
      </ItemContent>
      <ItemActions>
        <Button
          variant="secondary"
          size="icon"
          type="button"
          disabled={disabled || item.shared?.editable === false}
          onClick={handleEdit}
          aria-label={editLabel}
        >
          <Pencil size={ICON_SIZE.sm} />
        </Button>
        <Button
          disabled={disabled || item.heldByHost}
          size="icon"
          type="button"
          onClick={handleSendNow}
          aria-label={
            item.shared?.providerSwitch ? t("providerSwitch.interruptQueued") : sendNowLabel
          }
        >
          {item.pending || item.shared?.state === "dispatching" ? (
            <Spinner />
          ) : (
            <ArrowUp size={ICON_SIZE.sm} />
          )}
        </Button>
        <Button
          variant="ghost"
          size="icon"
          type="button"
          disabled={disabled}
          onClick={handleRemove}
          aria-label={t("composer.attachments.removeQueuedMessage")}
        >
          <X size={ICON_SIZE.sm} />
        </Button>
      </ItemActions>
    </Item>
  );
}

interface ImageAttachmentPillProps {
  attachment: Extract<ComposerAttachment, { kind: "image" }>;
  index: number;
  disabled: boolean;
  onOpen: (attachment: ComposerAttachment) => void;
  onRemove: (index: number) => void;
  openLabel: string;
  removeLabel: string;
}

function ImageAttachmentPill({
  attachment,
  index,
  disabled,
  onOpen,
  onRemove,
  openLabel,
  removeLabel,
}: ImageAttachmentPillProps) {
  const handleOpen = useCallback(() => {
    onOpen(attachment);
  }, [onOpen, attachment]);
  const handleRemove = useCallback(() => {
    onRemove(index);
  }, [onRemove, index]);
  const previewUrl = useAttachmentPreviewUrl(attachment.metadata);
  return (
    <Attachment size="sm" orientation="vertical" data-testid="composer-image-attachment-pill">
      <AttachmentTrigger onClick={handleOpen} disabled={disabled} aria-label={openLabel} />
      <AttachmentMedia variant="image">
        {previewUrl ? <img src={previewUrl} alt="" /> : null}
      </AttachmentMedia>
      <AttachmentActions>
        <AttachmentAction onClick={handleRemove} disabled={disabled} aria-label={removeLabel}>
          <X />
        </AttachmentAction>
      </AttachmentActions>
    </Attachment>
  );
}

interface GithubAttachmentPillProps {
  attachment: Extract<ComposerAttachment, { kind: "forge_change_request" | "forge_issue" }>;
  index: number;
  disabled: boolean;
  onOpen: (attachment: ComposerAttachment) => void;
  onRemove: (index: number) => void;
  openLabel: (kind: string, numberLabel: string) => string;
  removeLabel: (kind: string, numberLabel: string) => string;
}

function GithubAttachmentPill({
  attachment,
  index,
  disabled,
  onOpen,
  onRemove,
  openLabel,
  removeLabel,
}: GithubAttachmentPillProps) {
  const item = attachment.item;
  const presentation = getForgePresentation(item.forge ?? "github");
  const isChangeRequest = item.kind === "change_request";
  const kindLabel = isChangeRequest ? presentation.changeRequestAbbrev : "issue";
  const subtitleKind = isChangeRequest ? presentation.changeRequestAbbrev : "Issue";
  const numberPrefix = isChangeRequest ? presentation.numberPrefix : presentation.issueNumberPrefix;
  const handleOpen = useCallback(() => {
    onOpen(attachment);
  }, [onOpen, attachment]);
  const handleRemove = useCallback(() => {
    onRemove(index);
  }, [onRemove, index]);
  return (
    <Attachment size="sm" data-testid="composer-github-attachment-pill">
      <AttachmentTrigger
        onClick={handleOpen}
        disabled={disabled}
        aria-label={openLabel(kindLabel, `${numberPrefix}${item.number}`)}
      />
      <AttachmentMedia>{isChangeRequest ? githubPrPillIcon : githubIssuePillIcon}</AttachmentMedia>
      <AttachmentContent>
        <AttachmentTitle>{item.title}</AttachmentTitle>
        <AttachmentDescription>{`${subtitleKind} ${numberPrefix}${item.number}`}</AttachmentDescription>
      </AttachmentContent>
      <AttachmentActions>
        <AttachmentAction
          onClick={handleRemove}
          disabled={disabled}
          aria-label={removeLabel(kindLabel, `${numberPrefix}${item.number}`)}
        >
          <X />
        </AttachmentAction>
      </AttachmentActions>
    </Attachment>
  );
}

interface FileAttachmentPillProps {
  attachment: Extract<ComposerAttachment, { kind: "file" }>;
  index: number;
  disabled: boolean;
  onRemove: (index: number) => void;
  removeLabel: string;
}

function FileAttachmentPill({
  attachment,
  index,
  disabled,
  onRemove,
  removeLabel,
}: FileAttachmentPillProps) {
  const { t } = useTranslation();
  const handleRemove = useCallback(() => {
    onRemove(index);
  }, [onRemove, index]);
  const fileName = attachment.attachment.fileName;
  return (
    <Attachment size="sm" data-testid="composer-file-attachment-pill">
      <AttachmentMedia>{filePillIcon}</AttachmentMedia>
      <AttachmentContent>
        <AttachmentTitle>{fileName}</AttachmentTitle>
        <AttachmentDescription>
          {getFileTypeLabel(fileName) ?? t("message.attachments.file")}
        </AttachmentDescription>
      </AttachmentContent>
      <AttachmentActions>
        <AttachmentAction onClick={handleRemove} disabled={disabled} aria-label={removeLabel}>
          <X />
        </AttachmentAction>
      </AttachmentActions>
    </Attachment>
  );
}

interface WorkspaceFileAttachmentPillProps {
  attachment: WorkspaceFileComposerAttachment;
  index: number;
  disabled: boolean;
  onRemove: (index: number) => void;
  removeLabel: string;
}

function WorkspaceFileAttachmentPill({
  attachment,
  index,
  disabled,
  onRemove,
  removeLabel,
}: WorkspaceFileAttachmentPillProps) {
  const handleRemove = useCallback(() => {
    onRemove(index);
  }, [index, onRemove]);
  const fileName = attachment.path.split("/").pop() ?? attachment.path;
  return (
    <Attachment size="sm" data-testid="composer-workspace-file-attachment-pill">
      <AttachmentMedia>{filePillIcon}</AttachmentMedia>
      <AttachmentContent>
        <AttachmentTitle>{fileName}</AttachmentTitle>
        <AttachmentDescription>
          {getWorkspaceFileAttachmentSubtitle(attachment)}
        </AttachmentDescription>
      </AttachmentContent>
      <AttachmentActions>
        <AttachmentAction onClick={handleRemove} disabled={disabled} aria-label={removeLabel}>
          <X />
        </AttachmentAction>
      </AttachmentActions>
    </Attachment>
  );
}

interface GithubPickerOptionProps {
  label: string;
  testID: string;
  active: boolean;
  selected: boolean;
  item: ForgeSearchItem;
}

function GithubPickerOption({ label, testID, active, selected, item }: GithubPickerOptionProps) {
  const leadingSlot = useMemo(
    () =>
      item.kind === "change_request" ? (
        <ThemedGitPullRequest size={ICON_SIZE.sm} themeProps={iconForegroundMutedMapping} />
      ) : (
        <ThemedCircleDot size={ICON_SIZE.sm} themeProps={iconForegroundMutedMapping} />
      ),
    [item.kind],
  );
  return (
    <ComboboxItem
      testID={testID}
      label={label}
      selected={selected}
      active={active}
      leadingSlot={leadingSlot}
    />
  );
}

interface ComposerProps {
  agentId: string;
  serverId: string;
  workspaceId?: string | null;
  isPaneFocused: boolean;
  onSubmitMessage?: (payload: MessagePayload) => Promise<void>;
  onAppSlashCommand?: (command: AppSlashCommand) => Promise<void>;
  /** When true, the submit button is enabled even without text or images (e.g. external attachment selected). */
  hasExternalContent?: boolean;
  /** When true, the composer can submit even with no text or attachments. */
  allowEmptySubmit?: boolean;
  /** Optional accessibility label for the primary submit button. */
  submitButtonAccessibilityLabel?: string;
  /** Optional testID for the primary submit button. */
  submitButtonTestID?: string;
  submitIcon?: "arrow" | "return";
  /** Externally controlled loading state. When true, disables the submit button. */
  isSubmitLoading?: boolean;
  /** When true, waits for pasted forge links to resolve before enabling submit. */
  waitForForgeAutoAttachOnSubmit?: boolean;
  submitBehavior?: "clear" | "preserve-and-lock";
  /** When true, blurs the input immediately when submitting. */
  blurOnSubmit?: boolean;
  value: string;
  onChangeText: (text: string) => void;
  textReplacement: TextReplacement;
  attachments: UserComposerAttachment[];
  attachmentScopeKeys?: readonly string[];
  onOpenWorkspaceAttachment?: (attachment: WorkspaceComposerAttachment) => void;
  onChangeAttachments: (updater: AttachmentListUpdater) => void;
  onForgeChangeRequestDetected?: () => void;
  onForgeChangeRequestAutoAttach?: (item: ForgeSearchItem) => void;
  cwd: string;
  captureDraft?: () => () => boolean;
  clearDraft: (lifecycle: "sent" | "abandoned") => void;
  /** When true, auto-focuses the text input on web. */
  autoFocus?: boolean;
  /** Changing this value requests focus again while autoFocus remains true. */
  autoFocusKey?: string;
  /** Callback to expose a focus function to parent components (desktop only). */
  onFocusInput?: (focus: () => void) => void;
  /** Optional draft context for listing commands before an agent exists. */
  commandDraftConfig?: DraftCommandConfig;
  /** Called when a message is about to be sent (any path: keyboard, dictation, queued). */
  onMessageSent?: () => void;
  onComposerHeightChange?: (height: number) => void;
  onAttentionInputFocus?: () => void;
  onAttentionPromptSend?: () => void;
  /** Controlled agent controls rendered in input area (draft flows). */
  agentControls?: DraftAgentControlsProps;
  /** Extra styles merged onto the message input wrapper (e.g. elevated background). */
  inputWrapperStyle?: CSSProperties;
  /** When true, a parent wrapper owns the keyboard shift, so the composer skips its own. */
  externalKeyboardShift?: boolean;
  /** Optional panel/container layout breakpoint. Defaults to the screen breakpoint. */
  isCompactLayout?: boolean;
  /**
   * What this composer is for. Terminal drops the chat-agent affordances and
   * uses the terminal font; see `@/composer/input-mode`. Callers set the mode
   * and nothing else — never branch on it at the call site.
   */
  inputMode?: ComposerInputMode;
  /** Renders `value` as static text on the same surface, for content there is nothing to type into. */
  readOnly?: boolean;
  /** Replaces the submit icon with this label, still inside the composer's own toolbar row. */
  submitLabel?: string;
  /** Overrides the mode's default placeholder, for text only the caller can build. */
  placeholder?: string;
}

const MAX_FILE_SIZE_BYTES = 50 * 1024 * 1024;

const EMPTY_ARRAY: readonly QueuedMessage[] = [];
const StableMessageInput = memo(MessageInput);

function resolveContextWindowValues(
  rawMax: number | null,
  rawUsed: number | null,
): { contextWindowMaxTokens: number | null; contextWindowUsedTokens: number | null } {
  if (typeof rawMax === "number" && typeof rawUsed === "number") {
    return { contextWindowMaxTokens: rawMax, contextWindowUsedTokens: rawUsed };
  }
  return { contextWindowMaxTokens: null, contextWindowUsedTokens: null };
}

interface ComposerCancelButtonProps {
  handleCancelAgent: () => void;
  isConnected: boolean;
  isCancellingAgent: boolean;
  agentInterruptKeys: ReturnType<typeof useShortcutKeys>;
  t: TFunction;
}

function ComposerCancelButton({
  handleCancelAgent,
  isConnected,
  isCancellingAgent,
  agentInterruptKeys,
  t,
}: ComposerCancelButtonProps) {
  const accessibilityLabel = isCancellingAgent
    ? t("composer.cancel.cancelingAgent")
    : t("composer.cancel.stopAgent");
  const icon = isCancellingAgent ? <Spinner /> : <Square fill="currentColor" />;
  const shortcutNode = agentInterruptKeys ? <Shortcut chord={agentInterruptKeys} /> : null;
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="destructive"
          size="icon-sm"
          className="ml-1"
          onClick={handleCancelAgent}
          disabled={!isConnected || isCancellingAgent}
          aria-label={accessibilityLabel}
        >
          {icon}
        </Button>
      </TooltipTrigger>
      <TooltipContent side="top" align="center">
        {t("composer.cancel.interrupt")}
        {shortcutNode}
      </TooltipContent>
    </Tooltip>
  );
}

export function Composer({ isPaneFocused, ...props }: ComposerProps) {
  return (
    <ComposerKeyboardScopeProvider isActiveComposer={isPaneFocused}>
      <RenderProfile id="ComposerContent">
        <ComposerContent {...props} />
      </RenderProfile>
    </ComposerKeyboardScopeProvider>
  );
}

function FailedMessageAlert({
  item,
  disabled,
  onRetry,
  onDismiss,
}: {
  item: FailedMessage;
  disabled: boolean;
  onRetry: (item: FailedMessage) => void;
  onDismiss: (id: string) => void;
}) {
  const { t } = useTranslation();
  const handleRetry = useCallback(() => onRetry(item), [item, onRetry]);
  const handleDismiss = useCallback(() => onDismiss(item.id), [item.id, onDismiss]);

  return (
    <div role="alert" className="flex items-center gap-2 text-sm text-destructive">
      <span className="min-w-0 truncate">
        {item.error ?? t("composer.attachments.deliveryUnknown")} {item.message}
      </span>
      <Button variant="outline" size="sm" type="button" disabled={disabled} onClick={handleRetry}>
        {t("common.actions.retry")}
      </Button>
      <Button
        variant="ghost"
        size="icon-sm"
        type="button"
        aria-label={t("common.actions.dismiss")}
        onClick={handleDismiss}
      >
        <X />
      </Button>
    </div>
  );
}

type ComposerContentProps = Omit<ComposerProps, "isPaneFocused">;

const ComposerContent = memo(ComposerContentImpl);

// oxlint-disable-next-line complexity
function ComposerContentImpl({
  agentId,
  serverId,
  workspaceId,
  onSubmitMessage,
  onAppSlashCommand,
  hasExternalContent = false,
  allowEmptySubmit = false,
  submitButtonAccessibilityLabel,
  submitButtonTestID,
  submitIcon = "arrow",
  isSubmitLoading = false,
  waitForForgeAutoAttachOnSubmit = false,
  submitBehavior = "clear",
  blurOnSubmit = false,
  value,
  onChangeText,
  textReplacement,
  attachments,
  attachmentScopeKeys = EMPTY_ATTACHMENT_SCOPE_KEYS,
  onOpenWorkspaceAttachment,
  onChangeAttachments,
  onForgeChangeRequestDetected,
  onForgeChangeRequestAutoAttach,
  cwd,
  captureDraft,
  clearDraft,
  autoFocus = false,
  autoFocusKey,
  onFocusInput,
  commandDraftConfig,
  onMessageSent,
  onComposerHeightChange,
  onAttentionInputFocus,
  onAttentionPromptSend,
  agentControls,
  inputWrapperStyle,
  externalKeyboardShift,
  isCompactLayout: isCompactLayoutOverride,
  inputMode = "chat",
  readOnly = false,
  submitLabel,
  placeholder,
}: ComposerContentProps) {
  const mode = resolveComposerInputMode(inputMode);
  const { t } = useTranslation();
  const buttonIconSize = resolveComposerButtonIconSize();
  const connection = useHostRuntimeConnection(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);
  const toast = useToast();
  const toastErrorRef = useRef(toast.error);
  toastErrorRef.current = toast.error;
  const agentInterruptKeys = useShortcutKeys("agent-interrupt");
  const { settings: appSettings } = useAppSettings();

  const agentState = useSessionStore(useShallow(buildAgentStateSelector(serverId, agentId)));

  const queuedMessagesRaw = useSessionStore((state) =>
    state.sessions[serverId]?.queuedMessages?.get(agentId),
  );

  const setQueuedMessages = useSessionStore((state) => state.setQueuedMessages);

  const isCompactFormFactor = useIsCompactFormFactor();
  const isCompactLayout = resolveCompactLayout(isCompactLayoutOverride, isCompactFormFactor);
  const isDesktopWebBreakpoint = resolveIsDesktopWebBreakpoint(isCompactFormFactor);
  const isDesktopLayout = resolveIsDesktopWebBreakpoint(isCompactLayout);
  const messagePlaceholder = resolveMessagePlaceholder(inputMode, isDesktopLayout, t, placeholder);
  const userInput = value;
  const recall = useMemo(
    () =>
      new ComposerRecall(() => sentPrompts(useSessionStore.getState().sessions[serverId], agentId)),
    [serverId, agentId],
  );
  const setUserInput = useCallback(
    (text: string) => {
      recall.edited(text);
      onChangeText(text);
    },
    [onChangeText, recall],
  );
  const workspaceAttachments = useWorkspaceAttachmentsForScopes(attachmentScopeKeys);
  const {
    selectedAttachments,
    buildOutgoingAttachments,
    removeAttachment,
    openAttachment,
    beginSubmit,
    clearSentAttachments,
    completeSubmit,
    resetSuppression,
  } = composerWorkspaceAttachment.useBinding({
    normalAttachments: attachments,
    workspaceAttachments,
    onOpenWorkspaceAttachment,
  });
  const setSelectedAttachments = onChangeAttachments;
  const checkoutStatusQuery = useCheckoutStatusQuery({ serverId, cwd });
  const forgeAutoAttach = useComposerForgeAutoAttach({
    text: userInput,
    remoteUrl: resolveCheckoutRemoteUrl(checkoutStatusQuery.status),
    attachments,
    connection: connection?.workspaceGit ?? null,
    isConnected,
    serverId,
    cwd,
    setAttachments: setSelectedAttachments,
    onChangeRequestDetected: onForgeChangeRequestDetected,
    onChangeRequestAdded: onForgeChangeRequestAutoAttach,
  });
  const [cursorIndex, setCursorIndex] = useState(0);
  const cursorPublication = useMemo(() => new AfterPaintPublication<number>(setCursorIndex), []);
  const [isProcessing, setIsProcessing] = useState(false);
  const [isRunningCommand, setIsRunningCommand] = useState(false);
  const [isUploadingFile, setIsUploadingFile] = useState(false);
  const [pendingNativeImagePastes, setPendingNativeImagePastes] = useState(0);
  const [sendError, setSendError] = useState<string | null>(null);
  const retries = useSessionStore((state) =>
    state.sessions[serverId]?.failedMessages?.get(agentId),
  );
  const setRetries = useCallback(
    (update: (prev: FailedMessage[]) => FailedMessage[]) => {
      useSessionStore.getState().updateFailedMessages(serverId, agentId, update);
    },
    [serverId, agentId],
  );
  // Only the live composer can restore the draft or its send-now controls.
  // Reloaded outbox entries remain explicit review items.
  const pendingRecovery = useRef(new Map<string, "queue" | (() => boolean)>());
  const restoredDraft = useRef<{ id: string; unchanged: () => boolean } | null>(null);
  const [manualQueueIds, setManualQueueIds] = useState<ReadonlySet<string>>(() => new Set());
  // Present recovered rows alongside the queue without making them eligible for automatic drain.
  const manualQueue = useMemo(() => {
    const rows = new Map<string, FailedMessage>();
    for (const item of retries ?? []) {
      if (!item.sending && manualQueueIds.has(item.id)) rows.set(item.id, item);
    }
    return rows;
  }, [manualQueueIds, retries]);
  const queuedMessages = useMemo(() => {
    const queued = queuedMessagesRaw ?? EMPTY_ARRAY;
    if (!manualQueue.size) return queued;
    const manual = Array.from(manualQueue.values(), (item) => ({
      id: item.id,
      text: item.message,
      providerSwitch: item.providerSwitch,
      attachments: item.attachments,
    }));
    return [...manual, ...queued];
  }, [manualQueue, queuedMessagesRaw]);
  const dismissRetry = useCallback(
    (id: string) => {
      pendingRecovery.current.delete(id);
      setManualQueueIds((ids) => {
        if (!ids.has(id)) return ids;
        const next = new Set(ids);
        next.delete(id);
        return next;
      });
      setRetries((messages) => messages.filter((item) => item.id !== id));
    },
    [setRetries],
  );
  useEffect(() => {
    if (!connection || !isConnected || !retries?.length || onSubmitMessage) return;
    let cancelled = false;
    const timers = new Set<ReturnType<typeof setTimeout>>();
    const check = async (item: FailedMessage, attempt = 0) => {
      const { id } = item;
      try {
        const { status, seq } = await connection.agent.getMessageReceipt(agentId, id);
        if (cancelled) return;
        if (status === "accepted" && (!item.queueAdmission || seq != null)) return dismissRetry(id);
        if (item.queueAdmission) {
          if (attempt < 4)
            timers.add(setTimeout(() => void check(item, attempt + 1), 500 * 2 ** attempt));
          return;
        }
        if (status === "unknown") {
          const recovery = pendingRecovery.current.get(id);
          pendingRecovery.current.delete(id);
          if (recovery === "queue") {
            setManualQueueIds((ids) => new Set(ids).add(id));
          } else if (recovery && captureDraft && recovery()) {
            restoredDraft.current = { id, unchanged: captureDraft() };
            setSendError(t("composer.attachments.deliveryUnknown"));
            dismissRetry(id);
          }
        } else if (attempt < 4) {
          timers.add(setTimeout(() => void check(item, attempt + 1), 500 * 2 ** attempt));
        }
      } catch {
        // Keep the manual review item until this host reconnects.
      }
    };
    for (const item of retries) if (!item.sending && item.error === null) void check(item);
    return () => {
      cancelled = true;
      for (const timer of timers) clearTimeout(timer);
    };
  }, [agentId, captureDraft, connection, dismissRetry, isConnected, onSubmitMessage, retries, t]);
  const [isMessageInputFocused, setIsMessageInputFocused] = useState(false);
  const [isGithubPickerOpen, setIsGithubPickerOpen] = useState(false);
  const [githubSearchQuery, setGithubSearchQuery] = useState("");
  const [lightboxMetadata, setLightboxMetadata] = useState<AttachmentMetadata | null>(null);
  const attachButtonRef = useRef<HTMLElement | null>(null);
  const messageInputRef = useRef<MessageInputRef>(null);
  const isComposerLocked = resolveIsComposerLocked(submitBehavior, isSubmitLoading);
  const keyboardHandlerIdRef = useRef(
    `message-input:${serverId}:${agentId}:${Math.random().toString(36).slice(2)}`,
  );

  const replaceUserInput = useCallback(
    (text: string, selection?: { start: number; end: number }) => {
      if (messageInputRef.current) {
        messageInputRef.current.replaceText(text, selection);
        return;
      }
      onChangeText(text);
    },
    [onChangeText],
  );

  const runAppSlashCommand = useCallback(
    (command: AppSlashCommand): boolean => {
      if (command.execution !== "immediate" || !onAppSlashCommand) {
        return false;
      }

      if (blurOnSubmit) {
        messageInputRef.current?.blur();
      }
      clearDraft("sent");
      replaceUserInput("");
      setSelectedAttachments([]);
      resetSuppression();
      setSendError(null);
      setIsRunningCommand(true);
      void onAppSlashCommand(command)
        .catch((error) => {
          console.error("[Composer] Failed to run app slash command:", error);
          setSendError(error instanceof Error ? error.message : String(error));
        })
        .finally(() => {
          setIsRunningCommand(false);
        });
      return true;
    },
    [
      blurOnSubmit,
      clearDraft,
      onAppSlashCommand,
      resetSuppression,
      setSelectedAttachments,
      replaceUserInput,
    ],
  );

  // Recalling a slash command should not reopen its picker.
  const autocompleteInput = recall.showing(userInput) ? "" : userInput;
  const autocomplete = useAgentAutocomplete({
    userInput: autocompleteInput,
    cursorIndex,
    setUserInput: replaceUserInput,
    serverId,
    agentId,
    draftConfig: commandDraftConfig,
    canExecuteAppSlashCommand: buildOutgoingAttachments(attachments).length === 0,
    onAppSlashCommand: runAppSlashCommand,
    onAutocompleteApplied: () => {
      messageInputRef.current?.focus();
    },
  });
  const autocompleteOnKeyPressRef = useRef(autocomplete.onKeyPress);
  autocompleteOnKeyPressRef.current = autocomplete.onKeyPress;
  const selectAutocompleteOption = autocomplete.onSelectOption;
  const handleAutocompleteSelect = useCallback(
    (option: AutocompleteOption) =>
      selectAutocompleteOption(option, messageInputRef.current?.getInputSnapshot()),
    [selectAutocompleteOption],
  );

  // Clear send error when user edits the input
  useEffect(() => {
    setCursorIndex((current) => Math.min(current, userInput.length));
  }, [userInput.length]);

  useEffect(() => () => cursorPublication.cancel(), [cursorPublication]);

  const { pickImages } = useImageAttachmentPicker();
  const { pickFiles } = useFilePicker();
  const agentIdRef = useRef(agentId);
  const sendAgentMessageRef = useRef<
    | ((
        agentId: string,
        text: string,
        attachments: ComposerAttachment[],
        activeTurnBehavior: "interrupt" | "steer",
        messageId: string,
        providerSwitch?: ProviderSwitch,
      ) => Promise<void>)
    | null
  >(null);
  const onSubmitMessageRef = useRef(onSubmitMessage);
  // The controls can paint a resolved provider before passive effects run. Keep the parent
  // callback in the same render so an immediate Create click cannot submit the previous state.
  onSubmitMessageRef.current = onSubmitMessage;

  const addImages = useCallback(
    (images: ImageAttachment[]) => {
      setSelectedAttachments((prev) => [
        ...prev,
        ...images.map((metadata) => ({ kind: "image" as const, metadata })),
      ]);
    },
    [setSelectedAttachments],
  );

  const addFiles = useCallback(
    (files: UserComposerAttachment[]) => {
      setSelectedAttachments((prev) => [...prev, ...files]);
    },
    [setSelectedAttachments],
  );

  const focusInput = useCallback(() => {
    focusWithRetries({
      focus: () => messageInputRef.current?.focus(),
      isFocused: () => {
        const el = messageInputRef.current?.getNativeElement?.() ?? null;
        return el != null && document.activeElement === el;
      },
    });
  }, []);

  const handleWorkspaceFileDropped = useCallback(
    (payload: WorkspaceFileDragPayload) => {
      if (!workspaceId) {
        return;
      }
      const attachment = resolveWorkspaceFileDrop({ payload, serverId, workspaceId });
      if (!attachment) {
        return;
      }
      setSelectedAttachments((current) => appendWorkspaceFileAttachment(current, attachment));
      focusInput();
    },
    [focusInput, serverId, setSelectedAttachments, workspaceId],
  );

  useEffect(() => {
    onFocusInput?.(focusInput);
  }, [focusInput, onFocusInput]);

  const submitMessage = useCallback(
    async (
      text: string,
      submitAttachments: ComposerAttachment[],
      messageId: string,
      providerSwitch?: ProviderSwitch,
    ) => {
      onMessageSent?.();
      if (onSubmitMessageRef.current) {
        await onSubmitMessageRef.current({ text, attachments: submitAttachments, cwd });
        return;
      }
      if (!sendAgentMessageRef.current) {
        throw new Error(t("workspace.terminal.hostDisconnected"));
      }
      await sendAgentMessageRef.current(
        agentIdRef.current,
        text,
        submitAttachments,
        appSettings.sendBehavior === "steer" ? "steer" : "interrupt",
        messageId,
        providerSwitch,
      );
    },
    [appSettings.sendBehavior, cwd, onMessageSent, t],
  );

  useEffect(() => {
    agentIdRef.current = agentId;
  }, [agentId]);

  useEffect(() => {
    sendAgentMessageRef.current = async (
      targetAgentId: string,
      text: string,
      sendAttachments: ComposerAttachment[],
      activeTurnBehavior: "interrupt" | "steer",
      messageId: string,
      providerSwitch?: ProviderSwitch,
    ) => {
      if (!connection) {
        throw new Error(t("workspace.terminal.hostDisconnected"));
      }
      const releaseQueue = providerSwitch
        ? getHostRuntimeStore().holdQueuedAgentMessages(serverId, targetAgentId)
        : undefined;
      try {
        await dispatchComposerAgentMessage({
          connection,
          agentId: targetAgentId,
          messageId,
          text,
          attachments: sendAttachments,
          providerSwitch,
          encodeImages,
          submission: createMessageSubmissionWriter(serverId),
          activeTurnBehavior,
          activeTurnId:
            activeTurnBehavior === "steer"
              ? (selectAgentTurnPresentation(
                  useSessionStore.getState().sessions[serverId],
                  targetAgentId,
                ).turnId ?? undefined)
              : undefined,
        });
        if (providerSwitch) {
          const error = await settleCommittedProviderSwitch(
            serverId,
            targetAgentId,
            providerSwitch,
            connection.agent,
          );
          if (error) setSendError(error);
        }
      } catch (error) {
        if (providerSwitch) failProviderSwitch(serverId, targetAgentId, error);
        throw error;
      } finally {
        releaseQueue?.(true);
      }
      onAttentionPromptSend?.();
    };
  }, [appSettings.sendBehavior, connection, onAttentionPromptSend, serverId, t]);

  const hasActiveTurn = useSessionStore(
    (state) => selectAgentTurnPresentation(state.sessions[serverId], agentId).isActive,
  );
  const isCancellingAgent = useSessionStore(
    (state) => selectAgentTurnPresentation(state.sessions[serverId], agentId).isCancelling,
  );
  const isAgentRunning = hasActiveTurn;
  // Queueing behind a permission prompt would strand the message: the turn is
  // parked until the request is answered.
  const hasPendingPermission = useSessionStore((state) => {
    const pendingPermissions = state.sessions[serverId]?.pendingPermissions;
    if (!pendingPermissions) return false;
    for (const permission of pendingPermissions.values()) {
      if (permission.agentId === agentId) return true;
    }
    return false;
  });
  const activeSendBehavior = resolveActiveSendBehavior(
    appSettings.sendBehavior,
    hasPendingPermission,
  );
  const hasAgent = agentState.status !== null;

  const {
    container,
    queue,
    admit,
    act,
    refresh,
    pending: queuePending,
    error: queueError,
    dismiss,
  } = useSharedQueue(
    serverId,
    agentId,
    hasAgent && isConnected && !onSubmitMessage && !readOnly ? (connection?.agent ?? null) : null,
  );
  const queueWriter = useMemo<QueueWriter>(
    () => ({
      read: (id) => useSessionStore.getState().sessions[serverId]?.queuedMessages?.get(id) ?? [],
      write: (updater) => setQueuedMessages(serverId, updater),
    }),
    [serverId, setQueuedMessages],
  );

  const queueMessage = useCallback(
    (queuedMessage: string, queuedAttachments: ComposerAttachment[]) => {
      const providerSwitch = captureProviderSwitch(serverId, agentId);
      if (!onSubmitMessage) {
        admit(queuedMessage, queuedAttachments, providerSwitch);
        if (providerSwitch) settleProviderSwitch(serverId, agentId, providerSwitch);
      } else {
        const result = queueComposerMessage({
          agentId,
          providerSwitch,
          text: queuedMessage,
          attachments: queuedAttachments,
          queue: queueWriter,
        });
        if (!result.queued) return;
        if (providerSwitch) settleProviderSwitch(serverId, agentId, providerSwitch);
      }
      replaceUserInput("");
      setSelectedAttachments([]);
      resetSuppression();
      clearSentAttachments(queuedAttachments);
    },
    [
      agentId,
      serverId,
      clearSentAttachments,
      admit,
      onSubmitMessage,
      queueWriter,
      resetSuppression,
      setSelectedAttachments,
      replaceUserInput,
    ],
  );

  const sendMessageWithContent = useCallback(
    async (
      outgoingMessage: string,
      outgoingAttachments: ComposerAttachment[],
      options: { forceSend?: boolean; retry?: FailedMessage },
    ) => {
      const providerSwitch =
        options.retry?.providerSwitch ?? captureProviderSwitch(serverId, agentId);
      const restored = restoredDraft.current;
      const draftId = restored?.unchanged() ? restored.id : undefined;
      const id = options.retry?.id ?? draftId ?? generateMessageId();
      const result = await submitAgentInput({
        message: outgoingMessage,
        attachments: outgoingAttachments,
        hasExternalContent,
        allowEmptySubmit,
        forceSend: options.forceSend,
        submitBehavior: options.retry ? "retry" : submitBehavior,
        captureDraft,
        onUnconfirmed: (restore) => pendingRecovery.current.set(id, restore),
        onRetryAvailable: (failure) => {
          setRetries((messages) => [...messages, { ...failure, id, providerSwitch }]);
        },
        isAgentRunning,
        // Parent-managed submits are still valid submit paths even when the
        // transport is disconnected, because the parent decides the failure mode.
        canSubmit: Boolean(sendAgentMessageRef.current || onSubmitMessageRef.current),
        queueMessage: ({ message: queuedText, attachments: queuedAttachments }) => {
          queueMessage(queuedText, queuedAttachments);
        },
        submitMessage: async ({ message: submitText, attachments: submitAttachments }) => {
          if (submitBehavior !== "preserve-and-lock") {
            beginSubmit(submitAttachments);
          }
          const send = () => submitMessage(submitText, submitAttachments, id, providerSwitch);
          if (options.retry) pendingRecovery.current.delete(id);
          if (onSubmitMessageRef.current) await send();
          else
            await trackOutboxSend(
              serverId,
              agentId,
              submitText,
              submitAttachments,
              id,
              send,
              providerSwitch,
            );
        },
        clearDraft,
        setUserInput: replaceUserInput,
        setAttachments: (nextAttachments) => {
          setSelectedAttachments(composerWorkspaceAttachment.userAttachmentsOnly(nextAttachments));
        },
        setSendError,
        setIsProcessing,
        onSubmitError: (error) => {
          console.error("[AgentInput] Failed to send message:", error);
        },
        failedToSendMessage: t("composer.errors.failedToSend"),
      });
      if (result === "submitted" && options.retry) dismissRetry(options.retry.id);
      completeSubmit({
        result,
        outgoingAttachments,
      });
    },
    [
      allowEmptySubmit,
      beginSubmit,
      captureDraft,
      clearDraft,
      completeSubmit,
      dismissRetry,
      agentId,
      serverId,
      setRetries,
      hasExternalContent,
      isAgentRunning,
      queueMessage,
      setSelectedAttachments,
      replaceUserInput,
      submitBehavior,
      submitMessage,
      t,
    ],
  );

  const retryMessage = useCallback(
    (item: FailedMessage) => {
      void sendMessageWithContent(item.message, item.attachments, {
        retry: item,
        forceSend: manualQueueIds.has(item.id),
      });
    },
    [manualQueueIds, sendMessageWithContent],
  );

  const handleSubmit = useCallback(
    (payload: MessagePayload) => {
      const outgoingAttachments = buildOutgoingAttachments(attachments);
      const appSlashCommand = resolveAppSlashCommand({
        text: payload.text,
        hasAttachments: outgoingAttachments.length > 0,
      });
      if (appSlashCommand && runAppSlashCommand(appSlashCommand)) {
        return;
      }

      if (blurOnSubmit) {
        messageInputRef.current?.blur();
      }
      void sendMessageWithContent(payload.text, outgoingAttachments, {
        forceSend: payload.forceSend,
      });
    },
    [
      attachments,
      blurOnSubmit,
      buildOutgoingAttachments,
      runAppSlashCommand,
      sendMessageWithContent,
    ],
  );

  const handlePickImage = useCallback(async () => {
    const newImages = await pickAndPersistImages({
      pickImages,
      persister: composerImageAttachmentPersister,
    });
    if (newImages.length === 0) return;
    addImages(newImages);
  }, [addImages, pickImages]);

  const handlePasteImage = useCallback(async () => {
    try {
      const newImages = await pickAndPersistImages({
        pickImages: async () => {
          const image = await readClipboardImage(Clipboard);
          return image ? [image] : null;
        },
        persister: composerImageAttachmentPersister,
      });
      if (newImages.length === 0) {
        toastErrorRef.current(t("composer.errors.noClipboardImage"));
        return;
      }
      addImages(newImages);
    } catch (error) {
      console.error("[Composer] Failed to paste clipboard image:", error);
      toastErrorRef.current(t("composer.errors.pasteImageFailed"));
    }
  }, [addImages, t]);

  const handleNativePasteImages = useCallback(
    (files: readonly NativePastedFile[]) => {
      setPendingNativeImagePastes((pending) => pending + 1);
      void pickAndPersistImages({
        pickImages: async () => normalizeNativePastedImages(files),
        persister: composerImageAttachmentPersister,
      })
        .then((newImages) => {
          if (newImages.length > 0) {
            addImages(newImages);
          }
          return undefined;
        })
        .catch((error) => {
          console.error("[Composer] Failed to persist pasted image:", error);
          toastErrorRef.current(t("composer.errors.pasteImageFailed"));
        })
        .finally(() => {
          setPendingNativeImagePastes((pending) => Math.max(0, pending - 1));
        });
    },
    [addImages, t],
  );

  const uploadPickedFiles = useCallback(
    async (files: PickedFile[]) => {
      if (files.length === 0) return;
      if (!connection) {
        toastErrorRef.current(t("composer.errors.daemonConnectionDisconnected"));
        return;
      }

      const oversized = files.find((f) => f.bytes.byteLength > MAX_FILE_SIZE_BYTES);
      if (oversized) {
        toastErrorRef.current(
          t("composer.errors.fileTooLarge", { size: "50MB", fileName: oversized.fileName }),
        );
        return;
      }

      setIsUploadingFile(true);
      try {
        const uploaded = await uploadFileAttachments({
          connection: connection.workspaceGit,
          files,
        });
        addFiles(uploaded);
      } catch (error) {
        console.error("[Composer] Failed to upload file:", error);
        toastErrorRef.current(
          error instanceof Error ? error.message : t("composer.errors.uploadFailed"),
        );
      } finally {
        setIsUploadingFile(false);
      }
    },
    [addFiles, connection, t],
  );

  const handlePickFile = useCallback(async () => {
    if (!connection) {
      toastErrorRef.current(t("composer.errors.daemonConnectionDisconnected"));
      return;
    }
    try {
      const files = await pickFiles();
      if (!files) return;
      await uploadPickedFiles(files);
    } catch (error) {
      console.error("[Composer] Failed to upload file:", error);
      toastErrorRef.current(
        error instanceof Error ? error.message : t("composer.errors.uploadFailed"),
      );
    }
  }, [connection, pickFiles, t, uploadPickedFiles]);

  const handleGenericFilesDropped = useCallback(
    async (items: DroppedItem[]) => {
      try {
        const files = await droppedItemsToPickedFiles(items);
        if (files.length === 0) return;
        if (!connection || !isConnected) {
          toastErrorRef.current(t("composer.errors.daemonConnectionDisconnected"));
          return;
        }
        await uploadPickedFiles(files);
      } catch (error) {
        console.error("[Composer] Failed to upload dropped files:", error);
        toastErrorRef.current(
          error instanceof Error ? error.message : t("composer.errors.uploadFailed"),
        );
      }
    },
    [connection, isConnected, t, uploadPickedFiles],
  );

  const handleRemoveAttachment = useCallback(
    (index: number) => {
      forgeAutoAttach.markForgeAttachmentRemoved(selectedAttachments[index]);
      const didRemoveWorkspaceAttachment = removeAttachment({
        selectedAttachments,
        index,
      });
      if (didRemoveWorkspaceAttachment) {
        return;
      }
      setSelectedAttachments((prev) =>
        removeComposerAttachmentAtIndex({ attachments: prev, index, deleteAttachments }),
      );
    },
    [forgeAutoAttach, removeAttachment, selectedAttachments, setSelectedAttachments],
  );

  const handleOpenAttachment = useCallback(
    (attachment: ComposerAttachment) => {
      openComposerAttachment({
        attachment,
        setLightboxMetadata,
        openWorkspaceAttachment: openAttachment,
        openExternalUrl: (url) => {
          void openExternalUrl(url);
        },
      });
    },
    [openAttachment],
  );

  const handleCancelAgent = useCallback(() => {
    const targetAgentId = agentIdRef.current;
    const cancellation = cancelComposerAgent({
      connection: connection?.agent ?? null,
      agentId: targetAgentId,
      isAgentRunning,
      isCancellingAgent,
      isConnected,
    });
    if (!cancellation) return;
    const requestId = getHostRuntimeStore().beginAgentCancellation(serverId, targetAgentId);
    void cancellation
      .catch((error) => {
        const message = resolveErrorMessage(error);
        if (message && message.trim().length > 0) {
          toastErrorRef.current(message);
        }
      })
      .finally(() => {
        getHostRuntimeStore().settleAgentCancellation(serverId, targetAgentId, requestId);
      });
    messageInputRef.current?.focus();
  }, [connection, isAgentRunning, isCancellingAgent, isConnected, serverId]);

  const focusMessageInputForKeyboardAction = useCallback(() => {
    focusMessageInputWithPlatformStrategy(messageInputRef);
  }, []);

  const handleEditQueuedMessage = useCallback(
    (id: string) => {
      const manual = manualQueue.get(id);
      if (manual) {
        dismissRetry(id);
        replaceUserInput(manual.message);
        setSelectedAttachments(composerWorkspaceAttachment.userAttachmentsOnly(manual.attachments));
        if (captureDraft) restoredDraft.current = { id, unchanged: captureDraft() };
        return;
      }
      const result = editQueuedComposerMessage({
        agentId,
        messageId: id,
        queue: queueWriter,
      });
      if (!result) return;
      replaceUserInput(result.text);
      useProviderSwitch.getState().stage(serverId, agentId, result.providerSwitch ?? null);
      setSelectedAttachments(result.attachments);
    },
    [
      agentId,
      serverId,
      captureDraft,
      dismissRetry,
      manualQueue,
      queueWriter,
      replaceUserInput,
      setSelectedAttachments,
    ],
  );

  const handleRemoveQueuedMessage = useCallback(
    (id: string) => {
      if (manualQueue.has(id)) return dismissRetry(id);
      editQueuedComposerMessage({ agentId, messageId: id, queue: queueWriter });
    },
    [agentId, dismissRetry, manualQueue, queueWriter],
  );

  const handleSendQueuedNow = useCallback(
    async (id: string) => {
      if (!sendAgentMessageRef.current && !onSubmitMessageRef.current) return;
      const manual = manualQueue.get(id);
      if (manual) return retryMessage(manual);
      // Reuse the regular send path; server-side send atomically interrupts any active run.
      const result = await sendQueuedComposerMessageNow({
        agentId,
        messageId: id,
        queue: queueWriter,
        submitMessage: ({ text, attachments: queuedAttachments, providerSwitch }) =>
          trackOutboxSend(
            serverId,
            agentId,
            text,
            queuedAttachments,
            id,
            () => submitMessage(text, queuedAttachments, id, providerSwitch),
            providerSwitch,
          ),
        failedToSendMessage: t("composer.errors.failedToSend"),
      });
      if (result.status === "unconfirmed") {
        pendingRecovery.current.set(id, "queue");
      } else if (result.status === "failed") {
        setSendError(result.errorMessage);
      }
    },
    [serverId, agentId, manualQueue, queueWriter, retryMessage, submitMessage, t],
  );

  const handleQueue = useCallback(
    (payload: MessagePayload) => {
      const outgoingAttachments = buildOutgoingAttachments(attachments);
      const appSlashCommand = resolveAppSlashCommand({
        text: payload.text,
        hasAttachments: outgoingAttachments.length > 0,
      });
      if (appSlashCommand && runAppSlashCommand(appSlashCommand)) {
        return;
      }
      queueMessage(payload.text, outgoingAttachments);
    },
    [attachments, buildOutgoingAttachments, queueMessage, runAppSlashCommand],
  );

  const canRecall = !readOnly && !onSubmitMessage && inputMode === "chat";
  const handleCommandKeyPress = useCallback(
    (event: ComposerKeyPressEvent) => {
      if (autocompleteOnKeyPressRef.current(event)) return true;
      if (!canRecall) return false;
      const text = recall.move(event);
      if (text === null) return false;
      event.preventDefault();
      if (!event.replaceDraft(text)) replaceUserInput(text);
      return true;
    },
    [canRecall, recall, replaceUserInput],
  );

  const activeActionContent = useMemo(
    () => (
      <ComposerCancelButton
        handleCancelAgent={handleCancelAgent}
        isConnected={isConnected}
        isCancellingAgent={isCancellingAgent}
        agentInterruptKeys={agentInterruptKeys}
        t={t}
      />
    ),
    [agentInterruptKeys, handleCancelAgent, isCancellingAgent, isConnected, t],
  );

  const { contextWindowMaxTokens, contextWindowUsedTokens } = resolveContextWindowValues(
    agentState.contextWindowMaxTokens,
    agentState.contextWindowUsedTokens,
  );

  const contextWindowPending = agentState.status === "initializing" || isAgentRunning;
  const contextWindowMeterGlyphSize = isCompactLayout ? ICON_SIZE.md : buttonIconSize;

  const contextWindowMeter = useMemo(
    () =>
      renderContextWindowMeter(
        serverId,
        agentId,
        contextWindowMaxTokens,
        contextWindowUsedTokens,
        agentState.totalCostUsd,
        false,
        contextWindowPending,
        contextWindowMeterGlyphSize,
      ),
    [
      serverId,
      agentId,
      contextWindowMaxTokens,
      contextWindowUsedTokens,
      agentState.totalCostUsd,
      contextWindowPending,
      contextWindowMeterGlyphSize,
    ],
  );
  // The context window meter lives at the right edge of the composer toolbar
  // (formerly the slot before the retired voice button).
  const rightControls = useMemo(
    () => resolveContextWindowPlacement(contextWindowMeter, hasAgent),
    [contextWindowMeter, hasAgent],
  );

  const hasGithubAttachment = useMemo(
    () =>
      selectedAttachments.some(
        (attachment) =>
          attachment.kind === "forge_change_request" || attachment.kind === "forge_issue",
      ),
    [selectedAttachments],
  );
  // Composer stays mounted for each focused agent, so avoid a forge CLI call
  // until the forge-specific picker or attachment presentation is visible.
  const { forge } = useCheckoutPrStatusQuery({
    serverId,
    cwd,
    enabled: isConnected && cwd.trim().length > 0 && (isGithubPickerOpen || hasGithubAttachment),
  });
  const forgePresentation = useMemo(() => getForgePresentation(forge), [forge]);

  const githubSearchQueryTrimmed = githubSearchQuery.trim();
  const githubSearchResultsQuery = useForgeSearchQuery({
    connection: connection?.workspaceGit ?? null,
    serverId,
    cwd,
    query: githubSearchQueryTrimmed,
    enabled: resolveGithubSearchEnabled(isGithubPickerOpen, isConnected, cwd),
  });

  const githubSearchPending =
    githubSearchResultsQuery.isPlaceholderData || githubSearchResultsQuery.isFetching;
  const githubSearchItemsRaw = githubSearchResultsQuery.isPlaceholderData
    ? undefined
    : githubSearchResultsQuery.data?.items;
  const githubSearchItems = useMemo(() => githubSearchItemsRaw ?? [], [githubSearchItemsRaw]);
  const githubSearchOptions: ComboboxOption[] = useMemo(
    () =>
      githubSearchItems.map((item) => {
        const presentation = getForgePresentation(item.forge ?? "github");
        const numberPrefix =
          item.kind === "change_request"
            ? presentation.numberPrefix
            : presentation.issueNumberPrefix;
        return {
          id: `${item.kind}:${item.number}`,
          label: `${numberPrefix}${item.number} ${item.title}`,
          description: githubSearchQueryTrimmed,
        };
      }),
    [githubSearchItems, githubSearchQueryTrimmed],
  );

  const attachmentMenuItems = useMemo<AttachmentMenuItem[]>(() => {
    const items: AttachmentMenuItem[] = [
      {
        id: "image",
        label: t("composer.attachments.addImage"),
        icon: <ThemedImageIcon size={ICON_SIZE.md} themeProps={iconForegroundMutedMapping} />,
        onSelect: () => {
          void handlePickImage();
        },
      },
    ];
    items.push(
      {
        id: "paste-image",
        label: t("composer.attachments.pasteImage"),
        icon: <ThemedClipboardPaste size={ICON_SIZE.md} themeProps={iconForegroundMutedMapping} />,
        onSelect: () => {
          void handlePasteImage();
        },
      },
      {
        id: "github",
        label: t("composer.attachments.addIssueOrPr", {
          context: forgePresentation.changeRequestContext,
        }),
        icon: renderForgeAttachmentIcon(forgePresentation.icon),
        onSelect: () => {
          setIsGithubPickerOpen(true);
        },
      },
      {
        id: "file",
        label: t("composer.attachments.addFile"),
        icon: <ThemedPaperclip size={ICON_SIZE.md} themeProps={iconForegroundMutedMapping} />,
        onSelect: () => {
          void handlePickFile();
        },
      },
    );
    return items;
  }, [forgePresentation, handlePasteImage, handlePickFile, handlePickImage, t]);

  const handleToggleGithubItem = useCallback(
    (item: ForgeSearchItem) => {
      const nextAttachments = toggleForgeAttachmentFromPicker({
        current: attachments,
        item,
        markForgeAttachmentRemoved: forgeAutoAttach.markForgeAttachmentRemoved,
      });
      setSelectedAttachments(nextAttachments);
      setIsGithubPickerOpen(false);
      setGithubSearchQuery("");
    },
    [
      attachments,
      forgeAutoAttach,
      setSelectedAttachments,
      setGithubSearchQuery,
      setIsGithubPickerOpen,
    ],
  );

  const leftContent = useMemo(
    () =>
      renderLeftContent({
        agentControls,
        agentId,
        serverId,
        focusInput,
        isCompactLayout,
        showAgentControls: mode.showAgentControls,
      }),
    [agentControls, agentId, focusInput, isCompactLayout, mode.showAgentControls, serverId],
  );

  const handleAttachButtonRef = useCallback((node: HTMLElement | null) => {
    attachButtonRef.current = node;
  }, []);

  const handleSelectionChange = useCallback(
    (selection: { start: number; end: number }) => {
      cursorPublication.stage(selection.start);
    },
    [cursorPublication],
  );

  const handleFocusChange = useCallback(
    (focused: boolean) => {
      setIsMessageInputFocused(focused);
      if (focused) {
        onAttentionInputFocus?.();
      }
    },
    [onAttentionInputFocus],
  );

  const handleLightboxClose = useCallback(() => {
    setLightboxMetadata(null);
  }, []);
  const lightboxSource = useMemo<ImageLightboxSource | null>(
    () => (lightboxMetadata ? { type: "attachment", metadata: lightboxMetadata } : null),
    [lightboxMetadata],
  );

  const handleGithubPickerOpenChange = useCallback(
    (open: boolean) => {
      setIsGithubPickerOpen(open);
      if (!open) {
        setGithubSearchQuery("");
      }
    },
    [setGithubSearchQuery],
  );

  const handleSelectGithubOption = useCallback(
    (optionId: string) => {
      const item = findForgeItemByOption(githubSearchItems, optionId);
      if (item) handleToggleGithubItem(item);
    },
    [githubSearchItems, handleToggleGithubItem],
  );

  const renderGithubPickerOption = useCallback(
    ({ option, active }: { option: ComboboxOption; selected: boolean; active: boolean }) => {
      const item = findForgeItemByOption(githubSearchItems, option.id);
      if (!item) {
        return <div key={option.id} />;
      }
      const selected = isAttachmentSelectedForForgeItem(selectedAttachments, item);
      return (
        <GithubPickerOption
          key={option.id}
          testID={`composer-github-option-${option.id}`}
          label={option.label}
          selected={selected}
          active={active}
          item={item}
        />
      );
    },
    [githubSearchItems, selectedAttachments],
  );

  const inputAreaContainerClassName = cn(
    "relative mx-auto flex w-full shrink flex-col items-center overflow-visible px-4 pb-4",
    isComposerLocked && "opacity-60",
  );

  const attachmentTray = useMemo(
    () =>
      renderAttachmentTray({
        selectedAttachments,
        isComposerLocked,
        handleOpenAttachment,
        handleRemoveAttachment,
        labels: {
          openImage: t("composer.attachments.openImage"),
          removeImage: t("composer.attachments.removeImage"),
          removeFile: t("composer.attachments.removeFile"),
          openGithub: (kind: string, numberLabel: string) =>
            t("composer.attachments.openGithub", { kind, number: numberLabel }),
          removeGithub: (kind: string, numberLabel: string) =>
            t("composer.attachments.removeGithub", { kind, number: numberLabel }),
        },
      }),
    [handleOpenAttachment, handleRemoveAttachment, isComposerLocked, selectedAttachments, t],
  );

  const refreshQueue = useCallback(() => refresh.current(), [refresh]);
  const resumeQueue = useCallback(() => {
    if (queue) void act("", (agent) => agent.reopenAgentQueue(agentId, queue.revision));
  }, [act, agentId, queue]);
  const editShared = useCallback(
    (id: string) => {
      const unchanged = captureDraft?.();
      const staged = captureProviderSwitch(serverId, agentId);
      void act(id, async (agent, current) => {
        const row = await agent.withdrawQueuedMessage(agentId, id);
        const restored = await restoreQueueAttachments(row);
        if (
          !current() ||
          unchanged?.() === false ||
          captureProviderSwitch(serverId, agentId) !== staged
        ) {
          setRetries((items) => [
            ...items,
            {
              id: generateMessageId(),
              message: row.text,
              providerSwitch: row.providerSwitch,
              attachments: restored,
              error: t("composer.attachments.withdrawn"),
            },
          ]);
          return;
        }
        useProviderSwitch.getState().stage(serverId, agentId, row.providerSwitch ?? null);
        replaceUserInput(row.text);
        setSelectedAttachments(restored);
        focusInput();
      });
    },
    [
      act,
      agentId,
      serverId,
      captureDraft,
      focusInput,
      replaceUserInput,
      setRetries,
      setSelectedAttachments,
      t,
    ],
  );
  const queueList = useMemo(
    () =>
      renderQueueTrack({
        queuedMessages: [
          ...(queue?.items ?? []).map((shared, index) => ({
            providerSwitch: shared.providerSwitch,
            id: shared.messageId,
            text: shared.text,
            attachments: [],
            shared,
            pending: queuePending.has(shared.messageId),
            heldByHost:
              queue?.held ||
              (index > 0 && queue?.items.slice(0, index + 1).some((row) => !!row.providerSwitch)),
          })),
          ...queuedMessages,
        ],
        compact: isCompactLayout,
        handleEditQueuedMessage,
        handleRemoveQueuedMessage,
        handleSendQueuedNow,
        sharedActions: {
          onEdit: editShared,
          onRemove: (id) =>
            void act(id, async (agent) => {
              await agent.withdrawQueuedMessage(agentId, id);
            }),
          onSendNow: (id) =>
            void act(id, async (agent) => {
              await agent.promoteQueuedMessage(
                agentId,
                id,
                (queue?.items[0]?.messageId === id && queue.items[0].providerSwitch) ||
                  appSettings.sendBehavior === "interrupt"
                  ? "interrupt"
                  : "steer",
              );
            }),
        },
        editLabel: t("composer.attachments.editQueuedMessage"),
        sendNowLabel: t("composer.attachments.sendQueuedMessageNow"),
      }),
    [
      handleEditQueuedMessage,
      handleRemoveQueuedMessage,
      handleSendQueuedNow,
      queuedMessages,
      isCompactLayout,
      queue,
      act,
      agentId,
      appSettings.sendBehavior,
      editShared,
      queuePending,
      t,
    ],
  );

  const messageInputContainerRef = useRef<HTMLDivElement | null>(null);

  const isDraftBusy =
    isRunningCommand || isSubmitLoading || isUploadingFile || pendingNativeImagePastes > 0;
  const isSubmitLoadingVisible = isProcessing || isDraftBusy;
  const isDraftBlocked =
    agentState.rewindPending ||
    isDraftBusy ||
    (waitForForgeAutoAttachOnSubmit && forgeAutoAttach.isResolving);
  const isSubmitDisabled = isProcessing || isDraftBlocked;

  // Disable drops while submitting/uploading: the submit path clears and restores attachments,
  // so a drop in that window would be lost or land on a locked draft. `disabled` hides the
  // backdrop and rejects the drop atomically, instead of accepting a drop with no feedback.
  useFileDrop(
    {
      onFiles: addImages,
      onGenericFiles: handleGenericFilesDropped,
      onWorkspaceFile: handleWorkspaceFileDropped,
    },
    { disabled: isSubmitLoadingVisible },
  );

  const messageInputAutoFocus = autoFocus && isDesktopWebBreakpoint;
  const submitLoadingPressHandler = isAgentRunning ? handleCancelAgent : undefined;
  const githubEmptyText = githubSearchPending
    ? t("composer.github.searching")
    : t("composer.github.noResults");
  const autocompleteVisible = autocomplete.isVisible && mode.showAutocomplete;

  return (
    <>
      <ComposerKeyboardRegistration
        handlerId={keyboardHandlerIdRef.current}
        messageInputRef={messageInputRef}
        isAgentRunning={isAgentRunning}
        isCancellingAgent={isCancellingAgent}
        isConnected={isConnected}
        handleCancelAgent={handleCancelAgent}
        focusMessageInputForKeyboardAction={focusMessageInputForKeyboardAction}
        isMessageInputFocused={isMessageInputFocused}
      />
      <KeyboardTranslateView
        className="relative flex shrink flex-col"
        enabled={!externalKeyboardShift}
      >
        <AttachmentLightbox source={lightboxSource} onClose={handleLightboxClose} />
        {/* Input area */}
        <div ref={container} className={inputAreaContainerClassName} style={INPUT_AREA_STYLE}>
          <div className="flex w-full max-w-(--conversation-max-width) shrink flex-col gap-3">
            {queue === null && (
              <div role="alert" className="flex items-center gap-2 text-sm">
                {t("composer.attachments.queueUnavailable")}
                <Button size="sm" variant="outline" onClick={refreshQueue}>
                  {t("common.actions.retry")}
                </Button>
              </div>
            )}
            {queueError && (
              <div role="alert" className="flex items-center gap-2 text-sm">
                {queueError}
                <Button size="sm" variant="ghost" onClick={dismiss}>
                  {t("common.actions.dismiss")}
                </Button>
              </div>
            )}
            {queue?.held && (
              <div className="flex items-center justify-between gap-2 text-sm">
                {t("composer.attachments.held")}
                <Button
                  size="sm"
                  variant="outline"
                  disabled={queuePending.has("") || queue.items[0]?.state !== "queued"}
                  onClick={resumeQueue}
                >
                  {t("composer.attachments.resume")}
                </Button>
              </div>
            )}
            {queueList}
            {sendError && (
              <span role="alert" className="text-sm text-destructive">
                {sendError}
              </span>
            )}
            {retries
              ?.filter((item) => !item.sending && !manualQueueIds.has(item.id))
              .map((item) => (
                <FailedMessageAlert
                  key={item.id}
                  item={item}
                  disabled={
                    isSubmitLoadingVisible || isAgentRunning || item.queueAdmission === true
                  }
                  onRetry={retryMessage}
                  onDismiss={dismissRetry}
                />
              ))}

            <div
              ref={messageInputContainerRef}
              className="relative flex w-full shrink flex-col gap-3"
            >
              <ComposerAutocomplete
                visible={autocompleteVisible}
                anchorRef={messageInputContainerRef}
                options={autocomplete.options}
                selectedIndex={autocomplete.selectedIndex}
                onSelect={handleAutocompleteSelect}
                onHighlight={autocomplete.onHighlight}
                isLoading={autocomplete.isLoading}
                errorMessage={autocomplete.errorMessage}
                loadingText={autocomplete.loadingText}
                emptyText={autocomplete.emptyText}
              />

              {/* MessageInput handles everything: text, dictation, attachments, all buttons */}
              <RenderProfile id="MessageInput">
                <StableMessageInput
                  ref={messageInputRef}
                  value={userInput}
                  onChangeText={setUserInput}
                  onSubmit={handleSubmit}
                  hasExternalContent={hasExternalContent}
                  allowEmptySubmit={allowEmptySubmit}
                  submitButtonAccessibilityLabel={submitButtonAccessibilityLabel}
                  submitButtonTestID={submitButtonTestID}
                  submitIcon={submitIcon}
                  isSubmitDisabled={isSubmitDisabled}
                  isSubmitLoading={isSubmitLoadingVisible}
                  canQueueWhileSending={
                    isProcessing &&
                    !isDraftBlocked &&
                    !hasPendingPermission &&
                    submitBehavior !== "preserve-and-lock"
                  }
                  preserveHeightOnSubmit={submitBehavior === "preserve-and-lock"}
                  attachments={selectedAttachments}
                  cwd={cwd}
                  attachmentMenuItems={attachmentMenuItems}
                  onAttachButtonRef={handleAttachButtonRef}
                  onAddImages={addImages}
                  onPasteImages={handleNativePasteImages}
                  connection={connection}
                  placeholder={messagePlaceholder}
                  autoFocus={messageInputAutoFocus}
                  autoFocusKey={`${serverId}:${agentId}:${autoFocusKey ?? ""}`}
                  disabled={isSubmitLoading}
                  leftContent={leftContent}
                  rightContent={rightControls}
                  activeActionContent={activeActionContent}
                  isAgentRunning={isAgentRunning}
                  defaultSendBehavior={activeSendBehavior}
                  sendShortcut={appSettings.sendShortcut}
                  onQueue={handleQueue}
                  onSubmitLoadingPress={submitLoadingPressHandler}
                  onKeyPress={handleCommandKeyPress}
                  onSelectionChange={handleSelectionChange}
                  onFocusChange={handleFocusChange}
                  onHeightChange={onComposerHeightChange}
                  inputWrapperStyle={inputWrapperStyle}
                  attachmentSlot={attachmentTray}
                  inputMode={inputMode}
                  readOnly={readOnly}
                  textReplacement={textReplacement}
                  submitLabel={submitLabel}
                />
              </RenderProfile>
              <Combobox
                options={githubSearchOptions}
                value=""
                onSelect={handleSelectGithubOption}
                keepOpenOnSelect
                searchable
                remoteSearch
                remoteSearchPending={githubSearchPending}
                searchPlaceholder={t("composer.github.searchPlaceholder", {
                  context: forgePresentation.changeRequestContext,
                })}
                title={t("composer.github.title", {
                  context: forgePresentation.changeRequestContext,
                })}
                open={isGithubPickerOpen}
                onOpenChange={handleGithubPickerOpenChange}
                onSearchQueryChange={setGithubSearchQuery}
                desktopPlacement="top-start"
                anchorRef={attachButtonRef}
                emptyText={githubEmptyText}
                renderOption={renderGithubPickerOption}
              />
            </div>
          </div>
        </div>
      </KeyboardTranslateView>
    </>
  );
}

const INPUT_AREA_STYLE: CSSProperties = { minHeight: FOOTER_HEIGHT };

const ThemedGitPullRequest = withTheme(GitPullRequest);
const ThemedCircleDot = withTheme(CircleDot);
const ThemedPaperclip = withTheme(Paperclip);
const ThemedImageIcon = withTheme(ImageIcon);
const ThemedClipboardPaste = withTheme(ClipboardPaste);
const ThemedFileText = withTheme(FileText);
const iconForegroundMutedMapping = (theme: Theme) => ({ color: theme.colors.foregroundMuted });

function renderForgeAttachmentIcon(icon: string): ReactElement {
  return (
    <ForgeBrandIcon iconKind={icon} size={ICON_SIZE.md} themeProps={iconForegroundMutedMapping} />
  );
}

const githubPrPillIcon = (
  <ThemedGitPullRequest size={ICON_SIZE.sm} themeProps={iconForegroundMutedMapping} />
);
const githubIssuePillIcon = (
  <ThemedCircleDot size={ICON_SIZE.sm} themeProps={iconForegroundMutedMapping} />
);
const filePillIcon = <ThemedFileText size={ICON_SIZE.sm} themeProps={iconForegroundMutedMapping} />;
