import { useCallback, useMemo, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import { withUnistyles } from "react-native-unistyles";
import Copy from "lucide-react-native/icons/copy";
import Download from "lucide-react-native/icons/download";
import { ContextMenu, ContextMenuContent, ContextMenuItem } from "@/components/ui/context-menu";
import type { Rect } from "@/components/ui/menu";
import { useOptionalToast } from "@/contexts/toast-context";
import { ICON_SIZE, type Theme } from "@/styles/theme";
import { copyImageFromUri, saveImageFromUri, supportsImageContextMenu } from "./actions";
import { suggestImageFileName } from "./filename";

export { supportsImageContextMenu };

const mutedIconMapping = (theme: Theme) => ({ color: theme.colors.foregroundMuted });
const ThemedCopy = withUnistyles(Copy);
const ThemedDownload = withUnistyles(Download);

export interface ImageContextMenuRequest {
  uri: string;
  pageX: number;
  pageY: number;
  suggestedFileName?: string | null;
}

interface ImageContextMenuSession {
  uri: string;
  anchorRect: Rect;
  suggestedFileName?: string | null;
}

/** Owns the open state and anchor rectangle for a desktop image context menu. */
export function useImageContextMenu(testID?: string) {
  const [session, setSession] = useState<ImageContextMenuSession | null>(null);

  const open = useCallback(({ uri, pageX, pageY, suggestedFileName }: ImageContextMenuRequest) => {
    if (!supportsImageContextMenu) return;
    setSession({
      uri,
      anchorRect: { x: pageX, y: pageY, width: 0, height: 0 },
      suggestedFileName,
    });
  }, []);

  const close = useCallback(() => setSession(null), []);

  const menu =
    supportsImageContextMenu && session ? (
      <ImageContextMenu
        open
        anchorRect={session.anchorRect}
        uri={session.uri}
        suggestedFileName={session.suggestedFileName}
        onClose={close}
        testID={testID}
      />
    ) : null;

  return { open, close, menu };
}

export interface ImageContextMenuProps {
  open: boolean;
  anchorRect: Rect | null;
  uri: string | null;
  suggestedFileName?: string | null;
  onClose: () => void;
  onDismissed?: () => void;
  testID?: string;
}

/** Desktop right-click menu for images with Copy Image and Save Image As…. */
export function ImageContextMenu({
  open,
  anchorRect,
  uri,
  suggestedFileName,
  onClose,
  onDismissed,
  testID = "image-context-menu",
}: ImageContextMenuProps): ReactElement | null {
  const copy = useCallback(async () => {
    if (uri) await copyImageFromUri(uri);
  }, [uri]);
  const save = useCallback(async () => {
    if (uri) return saveImageFromUri(uri, suggestImageFileName(uri, suggestedFileName));
  }, [uri, suggestedFileName]);
  if (!supportsImageContextMenu || !uri || !anchorRect) return null;
  return (
    <ImageMenuSurface
      open={open}
      anchorRect={anchorRect}
      onClose={onClose}
      onDismissed={onDismissed}
      testID={testID}
      onCopy={copy}
      onSave={save}
    />
  );
}

export function ImageMenuSurface({
  open,
  anchorRect,
  onClose,
  onDismissed,
  testID = "image-context-menu",
  onCopy,
  onSave,
  snapshot = false,
}: Omit<ImageContextMenuProps, "uri" | "suggestedFileName"> & {
  snapshot?: boolean;
  onCopy: () => Promise<void>;
  onSave: () => Promise<unknown>;
}): ReactElement {
  const { t } = useTranslation();
  const toast = useOptionalToast();

  const handleOpenChange = useCallback(
    (nextOpen: boolean) => {
      if (!nextOpen) onClose();
    },
    [onClose],
  );

  const handleCopy = useCallback(() => {
    void onCopy().then(
      () => toast?.copied(t("workspace.imageActions.imageCopiedLabel")),
      (error) => {
        console.warn("[ImageContextMenu] Failed to copy image", error);
        toast?.error(t("workspace.imageActions.copyFailed"));
      },
    );
  }, [t, toast, onCopy]);

  const handleSave = useCallback(() => {
    void onSave().catch((error) => {
      console.warn("[ImageContextMenu] Failed to save image", error);
      toast?.error(t("workspace.imageActions.saveFailed"));
    });
  }, [t, toast, onSave]);

  const copyIcon = useMemo(
    () => <ThemedCopy size={ICON_SIZE.sm} uniProps={mutedIconMapping} />,
    [],
  );
  const saveIcon = useMemo(
    () => <ThemedDownload size={ICON_SIZE.sm} uniProps={mutedIconMapping} />,
    [],
  );

  return (
    <ContextMenu
      open={open}
      anchorRect={anchorRect}
      enabledOnMobile={false}
      onOpenChange={handleOpenChange}
    >
      <ContextMenuContent testID={testID} onDismissed={onDismissed}>
        <ContextMenuItem leading={copyIcon} onSelect={handleCopy} testID={`${testID}-copy`}>
          {t("workspace.imageActions.copyImage")}
        </ContextMenuItem>
        <ContextMenuItem leading={saveIcon} onSelect={handleSave} testID={`${testID}-save`}>
          {snapshot
            ? t("workspace.imageActions.saveSnapshot")
            : t("workspace.imageActions.saveImageAs")}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
}
