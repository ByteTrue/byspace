// Port of archive/expo-app:packages/app/src/file-pane/pane.tsx. The read, live-update, edit, save and
// conflict logic is the Expo file's; the view is DOM and Tailwind.
// Converted from the Expo file by archive/expo-app:web/scripts/port/file-pane.py; edit it directly.
import { Button } from "@/ui/button";
import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";
import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import { useTranslation } from "react-i18next";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useSessionStore, type ExplorerFile } from "@/stores/session-store";
import { filePreviewRenderKind } from "@/file-pane/render-mode";
import { useAttachmentPreviewUrl } from "@/attachments/use-attachment-preview-url";
import { getFileNameFromPath } from "@/attachments/utils";
import { resolveFilePreviewReadTarget } from "@/file-explorer/preview-target";
import type { WorkspaceFileLocation } from "@/workspace/file-open";
import { useRetainedPanelActive } from "@/widgets/retained-panel";
import { useAppActivelyVisible } from "@/hooks/use-app-visible";
import { isFileQueryEnabled } from "@/file-pane/enabled";
import { useAppSettings } from "@/hooks/use-settings";
import { useLiveFile } from "@/file-pane/live-file/hook";
import { useFilePreview } from "@/file-pane/preview-lifecycle/hook";
import { resolveFilePreviewLifecycle } from "@/file-pane/preview-lifecycle/model";
import { FilePanelBar } from "@/file-pane/bar";
import { FileHtmlPreview } from "@/file-pane/html-preview";
import { FileMarkdownPreview } from "@/file-pane/markdown-preview";
import {
  FileEditorModel,
  getFileConflictCallout,
  type FileConflictCallout,
} from "@/file-pane/editor/model";
import {
  createFileObservationSource,
  MAX_EDITABLE_BYTES,
} from "@/file-pane/editor/observation-source";
import { FileEditorView } from "@/file-pane/editor/view";
import { FileSourceView } from "@/file-pane/source/view";
import type { FileConflictAlertState } from "@/file-pane/conflict-alert";
import type { LiveFileModel } from "@/file-pane/live-file/model";
import { confirmDialog } from "@/utils/confirm-dialog";
import { usePublishPanelInstanceAttributes } from "@/panels/panel-instance-attributes";
import { ZoomableImage } from "@/widgets/zoomable-viewport/image";

import { Spinner } from "@/ui/spinner";
import { formatFileSize } from "@/lib/format-size";
import { useThemeObject } from "@/app/theme-object";

const CENTER_STATE = "flex flex-1 flex-col items-center justify-center gap-3 p-4";
const EMPTY_TEXT = "text-center text-sm text-muted-foreground";
const META_TEXT = "mt-2 text-sm text-muted-foreground";
const ERROR_TEXT = "text-center text-sm text-destructive";

function LoadingState({ label, testID }: { label: string; testID?: string }) {
  return (
    <div className={CENTER_STATE} data-testid={testID}>
      <Spinner className="size-4 text-muted-foreground" />
      <span className="mt-2 text-sm text-muted-foreground">{label}</span>
    </div>
  );
}

interface FilePreviewBodyProps {
  preview: ExplorerFile | null;
  mode?: "preview" | "source";
  isLoading: boolean;
  isMobile: boolean;
  location: WorkspaceFileLocation;
  navigationRevision: number;
  imagePreviewUri: string | null;
}

type TextExplorerFile = ExplorerFile & { kind: "text" };

function trimNonEmpty(value: string | null | undefined): string | null {
  if (typeof value !== "string") {
    return null;
  }
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function ReadonlySource({
  preview,
  filename,
  location,
  navigationRevision,
}: {
  preview: ExplorerFile;
  filename: string;
  location: WorkspaceFileLocation;
  navigationRevision: number;
}) {
  const theme = useThemeObject();
  const { t } = useTranslation();
  const visualTheme = useMemo(
    () => ({
      colorScheme: theme.colorScheme,
      background: theme.colors.surface0,
      foreground: theme.colors.foreground,
      cursor: theme.colors.terminal.cursor,
      foregroundMuted: theme.colors.foregroundMuted,
      border: theme.colors.border,
      selection: theme.colors.terminal.selectionBackground,
      monoFont: theme.fontFamily.mono,
      codeFontSize: theme.fontSize.code,
      syntax: theme.colors.syntax,
    }),
    [theme],
  );
  return (
    <FileSourceView
      content={preview.content ?? ""}
      filename={filename}
      location={location}
      navigationRevision={navigationRevision}
      size={preview.size}
      theme={visualTheme}
      tooLargeMessage={t("panels.file.tooLargeToDisplay")}
    />
  );
}

function TooLargeSource({ size }: { size?: number }) {
  const { t } = useTranslation();
  return (
    <div className={CENTER_STATE} data-testid="file-source-too-large">
      <span className={EMPTY_TEXT}>{t("panels.file.tooLargeToDisplay")}</span>
      {size ? <span className={META_TEXT}>{formatFileSize(size)}</span> : null}
    </div>
  );
}

function FilePreviewBody({
  preview,
  mode,
  isLoading,
  isMobile: _isMobile,
  location,
  navigationRevision,
  imagePreviewUri,
}: FilePreviewBodyProps) {
  const { t } = useTranslation();
  const filePath = location.path;
  // A line target means the caller wants to land on that line, so fall back to
  // the highlighted source view even for renderable files.
  const renderKind =
    preview?.kind === "text" && !location.lineStart && mode !== "source"
      ? filePreviewRenderKind(filePath)
      : null;

  if (isLoading && !preview) {
    return <LoadingState label={t("panels.file.loading")} testID="file-preview-loading" />;
  }

  if (!preview) {
    return (
      <div className={CENTER_STATE} data-testid="file-preview-unsupported">
        <span className={EMPTY_TEXT}>{t("panels.file.noPreview")}</span>
      </div>
    );
  }

  if (preview.kind === "text") {
    if (renderKind === "html") {
      // The HTML document owns its own scrolling, so no ScrollView wrapper here.
      return (
        <div className="flex min-h-0 flex-1 flex-col">
          <FileHtmlPreview html={preview.content ?? ""} testID="file-html-preview" />
        </div>
      );
    }

    if (renderKind === "markdown") {
      return (
        <div className="flex min-h-0 flex-1 flex-col">
          <div className="min-h-0 flex-1 overflow-y-auto" data-testid="file-markdown-preview">
            <FileMarkdownPreview source={preview.content ?? ""} />
          </div>
        </div>
      );
    }

    return (
      <ReadonlySource
        preview={preview}
        filename={filePath}
        location={location}
        navigationRevision={navigationRevision}
      />
    );
  }

  if (preview.kind === "image") {
    if (!imagePreviewUri) {
      return <LoadingState label={t("panels.file.loading")} />;
    }

    return <ZoomableImage uri={imagePreviewUri} testID="image-file-preview" />;
  }

  return (
    <div className={CENTER_STATE}>
      <span className={EMPTY_TEXT}>{t("panels.file.binaryPreviewUnavailable")}</span>
      <span className={META_TEXT}>{formatFileSize(preview.size)}</span>
    </div>
  );
}

export function FilePane({
  serverId,
  workspaceRoot,
  location,
  navigationRevision,
  readOnly = false,
}: {
  serverId: string;
  workspaceRoot: string;
  readOnly?: boolean;
  location: WorkspaceFileLocation;
  navigationRevision: number;
}) {
  const { t } = useTranslation();
  const isMobile = useIsCompactFormFactor();
  const [previewMode, setPreviewMode] = useState<"preview" | "source">("preview");

  const connection = useSessionStore(
    (state) => state.sessions[serverId]?.connection?.workspaceGit ?? null,
  );
  const normalizedWorkspaceRoot = useMemo(() => workspaceRoot.trim(), [workspaceRoot]);
  const normalizedFilePath = useMemo(() => trimNonEmpty(location.path), [location.path]);
  const readTarget = useMemo(
    () =>
      normalizedFilePath
        ? resolveFilePreviewReadTarget({
            path: normalizedFilePath,
            workspaceRoot: normalizedWorkspaceRoot,
          })
        : null,
    [normalizedFilePath, normalizedWorkspaceRoot],
  );

  // Re-read the file when this pane becomes visible again (#445). `isActive`
  // covers tab switches; active app visibility covers backgrounding and returning
  // from another window after an external edit. The gate lives in isFileQueryEnabled.
  const isActive = useRetainedPanelActive();
  const isAppVisible = useAppActivelyVisible();
  const enabled = isFileQueryEnabled({
    hasReadTarget: Boolean(connection && readTarget),
    isTabActive: isActive,
    isAppVisible,
  });
  const liveFile = useLiveFile({
    connection,
    cwd: readTarget?.cwd ?? null,
    path: readTarget?.path ?? null,
    enabled,
    liveUpdates: true,
  });

  const targetKey = readTarget ? `${readTarget.cwd}:${readTarget.path}` : null;
  const previewLifecycle = useFilePreview({
    targetKey,
    liveFileSnapshot: liveFile.snapshot,
  });

  useEffect(() => setPreviewMode("preview"), [targetKey]);

  const { file: preview, imageAttachment } = resolveFilePreviewLifecycle(previewLifecycle);
  const imagePreviewUri = useAttachmentPreviewUrl(imageAttachment);
  const isRenderable = isRenderablePreview(preview, location.path);
  const canTogglePreviewMode = isRenderable && !location.lineStart;
  const lineCount =
    preview?.kind === "text" ? (preview.content ?? "").split("\n").length : undefined;
  const errorMessage = previewLifecycle.status === "error" ? previewLifecycle.message : null;
  const isLoading =
    previewLifecycle.status === "initial" ||
    previewLifecycle.status === "read_pending" ||
    previewLifecycle.status === "preparing";

  return (
    <FilePanePresentation
      key={JSON.stringify([serverId, readTarget?.cwd, readTarget?.path, readOnly])}
      connection={connection}
      readTarget={readTarget}
      preview={preview}
      liveFile={liveFile.model}
      onRetryRead={liveFile.refresh}
      retryingRead={liveFile.isRetrying}
      retryLabel={t("common.actions.retry")}
      filename={getFileNameFromPath(location.path) ?? location.path}
      previewMode={canTogglePreviewMode ? previewMode : undefined}
      onPreviewModeChange={canTogglePreviewMode ? setPreviewMode : undefined}
      lineCount={lineCount}
      readOnly={readOnly}
      disconnectedMessage={t("workspace.terminal.hostDisconnected")}
      errorMessage={errorMessage}
      isLoading={isLoading}
      isMobile={isMobile}
      location={location}
      navigationRevision={navigationRevision}
      imagePreviewUri={imagePreviewUri}
    />
  );
}

function isRenderablePreview(preview: ExplorerFile | null, path: string): boolean {
  return preview?.kind === "text" && filePreviewRenderKind(path) !== null;
}

function isEditableTextFile(preview: ExplorerFile | null): preview is TextExplorerFile {
  return preview?.kind === "text" && preview.size <= MAX_EDITABLE_BYTES;
}

function FilePanePresentation({
  connection,
  readTarget,
  preview,
  liveFile,
  onRetryRead,
  retryingRead,
  retryLabel,
  filename,
  previewMode,
  onPreviewModeChange,
  lineCount,
  readOnly,
  disconnectedMessage,
  errorMessage,
  isLoading,
  isMobile,
  location,
  navigationRevision,
  imagePreviewUri,
}: {
  connection: Pick<WorkspaceGitClient, "writeFile"> | null;
  readTarget: { cwd: string; path: string } | null;
  preview: ExplorerFile | null;
  liveFile: LiveFileModel;
  onRetryRead: () => void;
  retryingRead: boolean;
  retryLabel: string;
  filename: string;
  previewMode?: "preview" | "source";
  onPreviewModeChange?: (mode: "preview" | "source") => void;
  lineCount?: number;
  readOnly: boolean;
  disconnectedMessage: string;
  errorMessage: string | null;
  isLoading: boolean;
  isMobile: boolean;
  location: WorkspaceFileLocation;
  navigationRevision: number;
  imagePreviewUri: string | null;
}) {
  // A read-only replacement must not unmount the editor that owns a local draft.
  // The editor still observes the disk through liveFile for conflict handling.
  const [retainedPreview, setRetainedPreview] = useState<TextExplorerFile | null>(null);
  const editorPreview = isEditableTextFile(preview) ? preview : retainedPreview;
  if (!connection && readTarget) {
    return (
      <div className="flex min-h-0 flex-1 flex-col bg-background" data-testid="workspace-file-pane">
        <div className={CENTER_STATE}>
          <span className={ERROR_TEXT}>{disconnectedMessage}</span>
        </div>
      </div>
    );
  }

  if (!readOnly && connection && readTarget && editorPreview) {
    return (
      <EditableFilePane
        connection={connection}
        cwd={readTarget.cwd}
        path={readTarget.path}
        preview={editorPreview}
        onRetainedPreviewChange={setRetainedPreview}
        liveFile={liveFile}
        onRetryRead={onRetryRead}
        retryingRead={retryingRead}
        filename={filename}
        mode={previewMode}
        onModeChange={onPreviewModeChange}
        isLoading={isLoading}
        isMobile={isMobile}
        location={location}
        navigationRevision={navigationRevision}
      />
    );
  }

  if (errorMessage) {
    if (errorMessage === "File is too large to display") {
      return (
        <div
          className="flex min-h-0 flex-1 flex-col bg-background"
          data-testid="workspace-file-pane"
        >
          <TooLargeSource />
        </div>
      );
    }
    return (
      <div className="flex min-h-0 flex-1 flex-col bg-background" data-testid="workspace-file-pane">
        <div className={CENTER_STATE}>
          <span className={ERROR_TEXT}>{errorMessage}</span>
          <Button variant="outline" size="sm" onClick={onRetryRead} disabled={retryingRead}>
            {retryingRead ? <Spinner data-icon="inline-start" /> : null}
            {retryLabel}
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col bg-background" data-testid="workspace-file-pane">
      {preview ? (
        <FilePanelBar
          size={preview.size}
          lineCount={lineCount}
          mode={previewMode}
          onModeChange={onPreviewModeChange}
        />
      ) : null}
      <FilePreviewBody
        preview={preview}
        mode={previewMode}
        isLoading={isLoading}
        isMobile={isMobile}
        location={location}
        navigationRevision={navigationRevision}
        imagePreviewUri={imagePreviewUri}
      />
    </div>
  );
}

function EditableFilePane({
  connection,
  cwd,
  path,
  preview,
  onRetainedPreviewChange,
  liveFile,
  onRetryRead,
  retryingRead,
  filename,
  mode,
  onModeChange,
  isLoading,
  isMobile,
  location,
  navigationRevision,
}: {
  connection: Pick<WorkspaceGitClient, "writeFile">;
  cwd: string;
  path: string;
  preview: TextExplorerFile;
  onRetainedPreviewChange: (preview: TextExplorerFile | null) => void;
  liveFile: LiveFileModel;
  onRetryRead: () => void;
  retryingRead: boolean;
  filename: string;
  mode?: "preview" | "source";
  onModeChange?: (mode: "preview" | "source") => void;
  isLoading: boolean;
  isMobile: boolean;
  location: WorkspaceFileLocation;
  navigationRevision: number;
}) {
  const { settings } = useAppSettings();
  const { t } = useTranslation();
  const [cursor, setCursor] = useState({ line: 1, column: 1 });
  const [vimMode, setVimMode] = useState<string | null>(settings.vimKeybindings ? "NORMAL" : null);
  const session = useMemo(
    () => ({
      write(input: { content: string; expectedModifiedAt: string; expectedRevision?: string }) {
        return connection.writeFile({ cwd, path, ...input });
      },
    }),
    [connection, cwd, path],
  );
  const [model] = useState(() => {
    return new FileEditorModel({
      file: {
        content: preview.content ?? "",
        hasBom: preview.hasBom,
        version: {
          status: "ready",
          cwd,
          path,
          size: preview.size,
          modifiedAt: preview.modifiedAt,
          revision: preview.revision,
        },
      },
      session,
    });
  });
  useEffect(() => {
    const source = createFileObservationSource(liveFile);
    model.connectFileObservations(source);
    return () => model.disconnectFileObservations();
  }, [liveFile, model]);
  const snapshot = useSyncExternalStore(model.subscribe, model.getSnapshot, model.getSnapshot);
  useEffect(() => {
    return model.subscribe(() => {
      const { modified, status, observedVersion } = model.getSnapshot();
      // A save acknowledgement can precede a pending disk read or leave a
      // conflict unmodified. Wait for both the write and observation to settle.
      if (modified) onRetainedPreviewChange(preview);
      else if (
        status === "clean" &&
        observedVersion.status === "ready" &&
        liveFile.getSnapshot().read.status === "idle"
      ) {
        onRetainedPreviewChange(null);
      }
    });
  }, [liveFile, model, onRetainedPreviewChange, preview]);
  const suspendPendingSave = useCallback(() => model.suspendAutosave(), [model]);
  usePublishPanelInstanceAttributes({ modified: snapshot.modified, suspendPendingSave });
  const theme = useThemeObject();
  const visualTheme = useMemo(
    () => ({
      colorScheme: theme.colorScheme,
      background: theme.colors.surface0,
      foreground: theme.colors.foreground,
      cursor: theme.colors.terminal.cursor,
      foregroundMuted: theme.colors.foregroundMuted,
      border: theme.colors.border,
      selection: theme.colors.terminal.selectionBackground,
      monoFont: theme.fontFamily.mono,
      codeFontSize: theme.fontSize.code,
      syntax: theme.colors.syntax,
    }),
    [
      theme.colors.border,
      theme.colors.foreground,
      theme.colors.foregroundMuted,
      theme.colors.surface0,
      theme.colors.syntax,
      theme.colors.terminal.cursor,
      theme.colors.terminal.selectionBackground,
      theme.colorScheme,
      theme.fontFamily.mono,
      theme.fontSize.code,
    ],
  );

  useEffect(() => () => model.dispose(), [model]);

  const handleReload = useCallback(() => {
    if (!snapshot.modified) {
      void model.reload();
      return;
    }
    void (async () => {
      const confirmed = await confirmDialog({
        title: t("panels.file.editor.reloadTitle"),
        message: t("panels.file.editor.reloadMessage"),
        confirmLabel: t("panels.file.editor.reload"),
        destructive: true,
      });
      if (confirmed) void model.reload();
    })();
  }, [model, snapshot.modified, t]);
  const handleOverwrite = useCallback(() => void model.overwrite(), [model]);
  const conflict = fileConflictAlertState({
    callout: getFileConflictCallout(snapshot),
    onOverwrite: handleOverwrite,
    onReload: handleReload,
    onRetry: onRetryRead,
    retrying: retryingRead,
  });
  const handleVimModeChange = useCallback((nextMode: string | null) => setVimMode(nextMode), []);
  const renderedPreview = useMemo<ExplorerFile>(
    () => ({
      ...preview,
      content: snapshot.content,
      size: snapshot.version.status === "ready" ? snapshot.version.size : preview.size,
      modifiedAt:
        snapshot.version.status === "ready" ? snapshot.version.modifiedAt : preview.modifiedAt,
    }),
    [preview, snapshot.content, snapshot.version],
  );
  const showSource = mode !== "preview";

  return (
    <div className="flex min-h-0 flex-1 flex-col bg-background" data-testid="workspace-file-pane">
      <FilePanelBar
        size={
          snapshot.observedVersion.status === "ready" ? snapshot.observedVersion.size : preview.size
        }
        lineCount={snapshot.content.split("\n").length}
        editorStatus={snapshot.status}
        cursor={showSource ? cursor : undefined}
        vimMode={showSource ? vimMode : null}
        conflict={conflict}
        mode={mode}
        onModeChange={onModeChange}
      />
      {showSource ? (
        <FileEditorView
          model={model}
          filename={filename}
          location={location}
          navigationRevision={navigationRevision}
          vimEnabled={settings.vimKeybindings}
          theme={visualTheme}
          onCursorChange={setCursor}
          onVimModeChange={handleVimModeChange}
        />
      ) : (
        <FilePreviewBody
          preview={renderedPreview}
          mode={mode}
          isLoading={isLoading}
          isMobile={isMobile}
          location={location}
          navigationRevision={navigationRevision}
          imagePreviewUri={null}
        />
      )}
    </div>
  );
}

function fileConflictAlertState(input: {
  callout: FileConflictCallout | null;
  onOverwrite(): void;
  onReload(): void;
  onRetry(): void;
  retrying: boolean;
}): FileConflictAlertState | undefined {
  if (!input.callout) return undefined;
  if (input.callout.kind === "deleted") return { kind: "deleted" };
  if (input.callout.kind === "checkFailed") {
    return { kind: "checkFailed", retrying: input.retrying, onRetry: input.onRetry };
  }
  return {
    kind: "changed",
    canOverwrite: input.callout.canOverwrite,
    onReload: input.onReload,
    onOverwrite: input.onOverwrite,
  };
}
