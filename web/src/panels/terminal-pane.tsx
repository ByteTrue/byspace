// Port of archive/expo-app:packages/app/src/components/terminal-pane.tsx. The terminal logic is the Expo file's
// (stream attach and replay, size claims, focus, keys and modifiers, paste, copy, local file links,
// the phone's key rows); the view is DOM and Tailwind.
// Converted from the Expo file by archive/expo-app:web/scripts/port/terminal-pane.py; edit it directly.
import { TerminalFind } from "./terminal-find";
import { Toggle } from "@/ui/toggle";
import { Button } from "@/ui/button";
import { useRetainedPanelActive } from "@/widgets/retained-panel";
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import * as Clipboard from "@/platform/clipboard";
import { Keyboard as KeyboardIcon, KeyboardOff as KeyboardOffIcon } from "lucide-react";
import type { TerminalKeyInput } from "@/protocol/terminal-key-input";
import type { TerminalState } from "@/protocol/messages";
import {
  DEFAULT_TERMINAL_INPUT_MODE_STATE,
  type TerminalInputModeState,
} from "@/protocol/terminal-input-mode";
import { useTranslation } from "react-i18next";
import { Spinner } from "@/ui/spinner";
import {
  useHostRuntimeConnection,
  useHostRuntimeConnectionEpoch,
  useHostRuntimeIsConnected,
} from "@/runtime/host-runtime";
import { useToast } from "@/contexts/toast-context";
import { useAppActivelyVisible } from "@/hooks/use-app-visible";
import { useStableEvent } from "@/lib/use-stable-event";
import { hasPendingTerminalModifiers, resolvePendingModifierDataInput } from "@/terminal/keys";
import {
  createTerminalKeyInput,
  dispatchTerminalKeyInput,
  EMPTY_TERMINAL_KEY_MODIFIERS,
  type TerminalKeyModifierState,
} from "@/terminal/runtime/terminal-key-dispatch";
import {
  getTerminalVirtualKeyboardControlId,
  shouldShowTerminalFloatingCopyAction,
  TERMINAL_VIRTUAL_KEYBOARD_ROWS,
  type TerminalVirtualKeyboardControl,
} from "@/terminal/runtime/terminal-virtual-keyboard";
import { pasteTerminalClipboard } from "@/terminal/runtime/terminal-paste";
import { getWorkspaceTerminalSession } from "@/terminal/runtime/workspace-terminal-session";
import {
  EMPTY_FOCUS_CLAIM_STATE,
  canRequestFocusClaim,
  reconcileFocusClaim,
  resolveTerminalResizeClaim,
  settleFocusClaim,
} from "@/panels/terminal-pane-focus-claim";
import {
  TerminalStreamController,
  type TerminalStreamControllerStatus,
} from "@/terminal/runtime/terminal-stream-controller";
import { resolveTerminalRestoreOptions } from "@/terminal/runtime/terminal-restore-options";
import { usePanelStore } from "@/stores/panel-store";
import { useSessionStore } from "@/stores/session-store";
import { resolveTerminalTheme, terminalDefaultColors } from "@/appearance/terminal-theme";
import { toXtermTheme } from "@/appearance/xterm-theme";
import TerminalEmulator, { type TerminalEmulatorHandle } from "@/panels/terminal-emulator";
import {
  TerminalFloatingCopyAction,
  TerminalPasteAction,
} from "@/panels/terminal-copy-paste-actions";
import { useIsCompactFormFactor } from "@/constants/layout";
import { nativePerformanceTrace, traceInstant } from "@/performance/native-trace";
import {
  applyTerminalRendererReadyChange,
  shouldReplayTerminalSnapshotForRenderer,
  shouldShowTerminalLoadingOverlay,
  type TerminalRendererReadyChange,
} from "@/panels/terminal-renderer-readiness";
import { useAppSettings } from "@/hooks/use-settings";
import { classifyForResolution, fetchDaemonResolution } from "@/assistant-file-links/resolver";
import type {
  TerminalClipboardImage,
  TerminalPasteErrorReason,
} from "@/terminal/runtime/terminal-emulator-runtime";
import type {
  TerminalLocalFileLinkSource,
  TerminalLocalFileLinkTarget,
} from "@/terminal/local-links/terminal-local-link-provider";
import {
  normalizeWorkspaceFileLocation,
  type OpenFileDisposition,
  type WorkspaceFileOpenRequest,
} from "@/workspace/file-open";
import { useThemeObject } from "@/app/theme-object";

interface TerminalPaneProps {
  serverId: string;
  cwd: string;
  terminalId: string;
  isWorkspaceFocused: boolean;
  isPaneFocused: boolean;
  onOpenFileExplorer: () => void;
  onOpenWorkspaceFile: (request: WorkspaceFileOpenRequest) => void;
}

// Trailing window that collapses one burst of passive refits into a single PTY resize.
// ponytail: fixed delay, not adaptive — shorten only if drift correction ever feels late.
const PASSIVE_TERMINAL_RESIZE_COALESCE_MS = 250;

const MODIFIER_LABELS = {
  ctrl: "Ctrl",
  shift: "Shift",
  alt: "Alt",
} as const;

const EMPTY_MODIFIERS = EMPTY_TERMINAL_KEY_MODIFIERS;

type ModifierState = TerminalKeyModifierState;

type PendingTerminalInput =
  | {
      type: "data";
      data: string;
    }
  | {
      type: "key";
      input: TerminalKeyInput;
    };

function terminalScopeKey(input: { serverId: string; cwd: string }): string {
  return `${input.serverId}:${input.cwd}`;
}

/** Terminal-scheme colors for the virtual keyboard, resolved by the pane. */
interface ModifierButtonProps {
  modifier: keyof ModifierState;
  active: boolean;
  onToggle: (modifier: keyof ModifierState) => void;
}

function ModifierButton({ modifier, active, onToggle }: ModifierButtonProps) {
  const handlePress = useCallback(() => onToggle(modifier), [onToggle, modifier]);
  return (
    <Toggle
      variant="outline"
      className="min-w-0 flex-1"
      data-testid={`terminal-key-${modifier}`}
      pressed={active}
      onPressedChange={handlePress}
    >
      {MODIFIER_LABELS[modifier]}
    </Toggle>
  );
}

interface VirtualKeyButtonProps {
  id: string;
  label: string;
  keyValue: string;
  onSend: (key: string) => void;
}

function VirtualKeyButton({ id, label, keyValue, onSend }: VirtualKeyButtonProps) {
  const handlePress = useCallback(() => onSend(keyValue), [onSend, keyValue]);
  return (
    <Button
      type="button"
      variant="outline"
      className="min-w-0 flex-1"
      data-testid={`terminal-key-${id}`}
      onClick={handlePress}
    >
      {label}
    </Button>
  );
}

interface KeyboardToggleButtonProps {
  isKeyboardVisible: boolean;
  onToggle: () => void;
}

function KeyboardToggleButton({ isKeyboardVisible, onToggle }: KeyboardToggleButtonProps) {
  const label = isKeyboardVisible ? "Hide keyboard" : "Show keyboard";
  const Icon = isKeyboardVisible ? KeyboardOffIcon : KeyboardIcon;
  return (
    <Button
      type="button"
      variant="outline"
      className="min-w-0 flex-1"
      aria-label={label}
      data-testid="terminal-keyboard-toggle"
      onClick={onToggle}
    >
      <Icon />
    </Button>
  );
}

export function TerminalPane({
  serverId,
  cwd,
  terminalId,
  isWorkspaceFocused,
  isPaneFocused,
  onOpenFileExplorer,
  onOpenWorkspaceFile,
}: TerminalPaneProps) {
  const { t } = useTranslation();
  const toast = useToast();
  const retainedPanelActive = useRetainedPanelActive();
  const isAppActivelyVisible = useAppActivelyVisible();
  const theme = useThemeObject();
  const { settings } = useAppSettings();
  // The terminal keeps its own scheme, independent of the app theme when the
  // user forces one. Everything painted over the terminal surface — xterm
  // palette, virtual keyboard, inline error row — follows the resolved
  // terminal theme, not the app theme.
  const terminalTheme = useMemo(
    () => resolveTerminalTheme(theme, settings.terminalAppearance),
    [theme, settings.terminalAppearance],
  );
  const xtermTheme = useMemo(() => toXtermTheme(terminalTheme.colors.terminal), [terminalTheme]);
  const defaultColors = useMemo(() => terminalDefaultColors(terminalTheme), [terminalTheme]);
  const paletteKey = JSON.stringify(defaultColors);
  const sentPalette = useRef<string | null>(null);
  const paletteBinding = useRef<string | null>(null);
  const terminalFontFamily = useMemo(() => {
    const trimmed = settings.monoFontFamily.trim();
    return trimmed.length > 0 ? trimmed : undefined;
  }, [settings.monoFontFamily]);
  const isMobile = useIsCompactFormFactor();
  const mobileView = usePanelStore((state) => state.mobilePanel.target);
  const showMobileAgentList = usePanelStore((state) => state.showMobileAgentList);
  const swipeGesturesEnabled = isMobile;
  // react-native-keyboard-controller reports no keyboard on the web, so the Expo web app never
  // shifted or reflowed for one: the browser resizes the page for the on-screen keyboard.
  const keyboardInset = 0;
  const isKeyboardVisible = false;

  const connection = useHostRuntimeConnection(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);
  const connectionEpoch = useHostRuntimeConnectionEpoch(serverId);
  const isTerminalPresented = retainedPanelActive && isWorkspaceFocused;
  const isTerminalStreamActive = isWorkspaceFocused && retainedPanelActive;
  const setFocusedTerminalId = useSessionStore((state) => state.setFocusedTerminalId);

  const scopeKey = useMemo(() => terminalScopeKey({ serverId, cwd }), [serverId, cwd]);
  const terminalStreamKey = useMemo(() => `${scopeKey}:${terminalId}`, [scopeKey, terminalId]);
  const focusClaimIdentity = isConnected ? `${connectionEpoch}:${terminalStreamKey}` : null;
  // Keep the latest measured size for whichever client currently owns the pane,
  // but only dedupe resizes that this specific client has already pushed.
  const measuredTerminalSizeRef = useRef<{ rows: number; cols: number } | null>(null);
  const lastSentTerminalSizeRef = useRef<{ rows: number; cols: number } | null>(null);
  const passiveResizeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const streamControllerRef = useRef<TerminalStreamController | null>(null);
  const workspaceTerminalSession = useMemo(
    () => getWorkspaceTerminalSession({ scopeKey }),
    [scopeKey],
  );
  const completedAttachIdentityRef = useRef<string | null>(null);
  const [isAttaching, setIsAttaching] = useState(false);
  const [streamError, setStreamError] = useState<string | null>(null);
  const [rendererReadyStreamKey, setRendererReadyStreamKey] = useState<string | null>(null);
  const isTerminalRendererReady = rendererReadyStreamKey === terminalStreamKey;
  const canClaimTerminalSize =
    isPaneFocused &&
    canRequestFocusClaim({
      isWorkspaceFocused: isTerminalPresented,
      isPaneFocused,
      isAppActivelyVisible,
      isConnectionReady: connection !== null,
      isConnected,
      isRendererReady: isTerminalRendererReady,
    });
  const shouldAttachTerminalStream = isTerminalStreamActive && isTerminalRendererReady;
  const [modifiers, setModifiers] = useState<ModifierState>(EMPTY_MODIFIERS);
  const [hasSelection, setHasSelection] = useState(false);
  const [hasClipboardText, setHasClipboardText] = useState(false);
  const [isKeyboardToggleVisible, setIsKeyboardToggleVisible] = useState(false);
  const [focusRequestToken, setFocusRequestToken] = useState(0);
  const [resizeRequestToken, setResizeRequestToken] = useState(0);
  const findRef = useRef<HTMLDivElement>(null);
  const emulatorRef = useRef<TerminalEmulatorHandle>(null);
  const terminalIdRef = useRef<string>(terminalId);
  const resumeAnchorRef = useRef<{
    emulator: TerminalEmulatorHandle;
    terminalId: string;
  } | null>(null);
  const markResumeAnchor = useStableEvent((anchorTerminalId: string) => {
    const emulator = emulatorRef.current;
    if (emulator) {
      resumeAnchorRef.current = { emulator, terminalId: anchorTerminalId };
    }
  });
  const terminalPresentedRef = useRef(isTerminalPresented);
  terminalPresentedRef.current = isTerminalPresented;
  const inputModeRef = useRef<TerminalInputModeState>(DEFAULT_TERMINAL_INPUT_MODE_STATE);
  const pendingTerminalInputRef = useRef<PendingTerminalInput[]>([]);
  const lastAutoFocusKeyRef = useRef<string | null>(null);
  const paneFocusResizeClaimRef = useRef(EMPTY_FOCUS_CLAIM_STATE);
  const canClaimTerminalSizeRef = useRef(canClaimTerminalSize);
  canClaimTerminalSizeRef.current = canClaimTerminalSize;
  const hasTerminalSizeClaim = useCallback(() => {
    if (!focusClaimIdentity) {
      return false;
    }
    return (
      paneFocusResizeClaimRef.current.claimedKey === focusClaimIdentity ||
      workspaceTerminalSession.sizeClaims.get({ terminalId }) === focusClaimIdentity
    );
  }, [focusClaimIdentity, terminalId, workspaceTerminalSession.sizeClaims]);
  const initialSnapshot = workspaceTerminalSession.snapshots.get({ terminalId });

  useEffect(() => {
    terminalIdRef.current = terminalId;
    inputModeRef.current = DEFAULT_TERMINAL_INPUT_MODE_STATE;
    setHasSelection(false);
  }, [terminalId]);

  const refreshClipboardAvailability = useCallback(async () => {
    if (!isMobile) {
      setHasClipboardText(false);
      return;
    }
    try {
      const hasText = await Clipboard.hasText();
      setHasClipboardText(hasText);
    } catch {
      setHasClipboardText(false);
    }
  }, [isMobile]);

  useEffect(() => {
    void refreshClipboardAvailability();
  }, [refreshClipboardAvailability, isAppActivelyVisible]);

  useEffect(() => {
    void refreshClipboardAvailability();
  }, [keyboardInset, refreshClipboardAvailability]);

  useEffect(() => {
    setIsKeyboardToggleVisible(isKeyboardVisible);
  }, [isKeyboardVisible]);

  const handleSelectionChange = useCallback((nextHasSelection: boolean) => {
    setHasSelection(nextHasSelection);
  }, []);

  const requestTerminalFocus = useCallback(() => {
    setFocusRequestToken((current) => current + 1);
  }, []);
  const requestTerminalReflow = useCallback(() => {
    setResizeRequestToken((current) => current + 1);
  }, []);
  useEffect(() => {
    if (!isMobile || !isWorkspaceFocused || mobileView === "agent") {
      return;
    }
    emulatorRef.current?.blur();
  }, [isMobile, isWorkspaceFocused, mobileView]);
  const handleRendererReadyChange = useCallback(
    (change: TerminalRendererReadyChange) => {
      setRendererReadyStreamKey((current) => applyTerminalRendererReadyChange(current, change));
      if (isTerminalStreamActive) {
        if (change.isReady && change.streamKey === terminalStreamKey) {
          setIsAttaching(true);
        }
        return;
      }
      if (!shouldReplayTerminalSnapshotForRenderer({ change, terminalStreamKey })) {
        return;
      }

      const snapshot = workspaceTerminalSession.snapshots.get({ terminalId });
      if (snapshot) {
        emulatorRef.current?.renderSnapshot(snapshot);
      }
    },
    [isTerminalStreamActive, terminalId, terminalStreamKey, workspaceTerminalSession.snapshots],
  );

  useEffect(() => {
    if (isMobile || !isPaneFocused || !terminalId) {
      lastAutoFocusKeyRef.current = null;
      return;
    }
    if (!isWorkspaceFocused) {
      return;
    }
    const focusKey = `${scopeKey}:${terminalId}`;
    if (lastAutoFocusKeyRef.current !== focusKey) {
      lastAutoFocusKeyRef.current = focusKey;
      // Clicking an open Find field can itself activate this split.
      if (!findRef.current?.contains(document.activeElement)) requestTerminalFocus();
    }
  }, [isMobile, isPaneFocused, isWorkspaceFocused, requestTerminalFocus, scopeKey, terminalId]);

  // Keep this before the stream-controller effect so reconnect attach cannot observe a prior epoch's claim.
  useEffect(() => {
    const step = reconcileFocusClaim(paneFocusResizeClaimRef.current, {
      key: terminalId ? focusClaimIdentity : null,
      canRequest: canClaimTerminalSize,
    });
    paneFocusResizeClaimRef.current = step.state;
    if (step.shouldRequest) {
      lastSentTerminalSizeRef.current = null;
      requestTerminalReflow();
      emulatorRef.current?.claimSize();
    }
  }, [canClaimTerminalSize, focusClaimIdentity, requestTerminalReflow, terminalId]);

  const syncPalette = useStableEvent((force = false) => {
    if (
      !canClaimTerminalSize ||
      !connection ||
      !terminalId ||
      !focusClaimIdentity ||
      paletteBinding.current !== focusClaimIdentity
    )
      return;
    if (!force && sentPalette.current === paletteKey) return;
    connection.terminal.sendTerminalInput(terminalId, {
      type: "palette",
      defaultColors,
      intent: force || sentPalette.current === null ? "claim" : "update",
    });
    sentPalette.current = paletteKey;
  });
  useEffect(() => {
    if (!canClaimTerminalSize) {
      sentPalette.current = null;
      return;
    }
    syncPalette();
  }, [canClaimTerminalSize, focusClaimIdentity, paletteKey, syncPalette]);
  const handleTerminalFocus = useCallback(() => {
    syncPalette(true);
    if (isWorkspaceFocused && isPaneFocused) {
      setFocusedTerminalId(serverId, terminalId);
    }
    lastSentTerminalSizeRef.current = null;
    requestTerminalReflow();
    emulatorRef.current?.claimSize();
  }, [
    isPaneFocused,
    isWorkspaceFocused,
    requestTerminalReflow,
    serverId,
    setFocusedTerminalId,
    syncPalette,
    terminalId,
  ]);

  useEffect(() => {
    if (!connection || !isConnected || !isWorkspaceFocused) {
      return;
    }

    return connection.host.on("terminal_stream_exit", (message) => {
      if (message.type !== "terminal_stream_exit") {
        return;
      }

      const exitedTerminalId = message.payload.terminalId;
      if (!exitedTerminalId) {
        return;
      }

      workspaceTerminalSession.snapshots.clear({ terminalId: exitedTerminalId });
      if (resumeAnchorRef.current?.terminalId === exitedTerminalId) {
        resumeAnchorRef.current = null;
      }
      if (terminalIdRef.current === exitedTerminalId) {
        emulatorRef.current?.clear();
      }
      streamControllerRef.current?.handleTerminalExit({
        terminalId: exitedTerminalId,
      });
      setModifiers({ ...EMPTY_MODIFIERS });
    });
  }, [connection, isConnected, isWorkspaceFocused, workspaceTerminalSession.snapshots]);

  const clearPassiveResizeTimer = useCallback(() => {
    if (passiveResizeTimerRef.current) {
      clearTimeout(passiveResizeTimerRef.current);
      passiveResizeTimerRef.current = null;
    }
  }, []);

  useEffect(
    () => clearPassiveResizeTimer,
    [clearPassiveResizeTimer, focusClaimIdentity, shouldAttachTerminalStream],
  );

  useEffect(() => {
    measuredTerminalSizeRef.current = null;
    lastSentTerminalSizeRef.current = null;
    clearPassiveResizeTimer();
  }, [scopeKey, clearPassiveResizeTimer]);

  const handleStreamControllerStatus = useCallback(
    (status: TerminalStreamControllerStatus) => {
      if (!status.isAttaching && !status.error && status.terminalId && focusClaimIdentity) {
        completedAttachIdentityRef.current = focusClaimIdentity;
        paletteBinding.current = focusClaimIdentity;
        syncPalette();
      } else {
        paletteBinding.current = null;
      }
      setIsAttaching(status.isAttaching);
      setStreamError(status.error);
    },
    [focusClaimIdentity, syncPalette],
  );

  const getPreferredStreamSize = useStableEvent(() => {
    if (!lastSentTerminalSizeRef.current || !canClaimTerminalSizeRef.current) {
      return null;
    }
    return measuredTerminalSizeRef.current ?? lastSentTerminalSizeRef.current;
  });

  const handleStreamOutput = useStableEvent(
    ({ terminalId: outputTerminalId, data }: { terminalId: string; data: Uint8Array }) => {
      if (terminalIdRef.current !== outputTerminalId) {
        return;
      }
      if (nativePerformanceTrace.isEnabled()) {
        traceInstant("byspace.terminal.stream-controller-to-emulator-write", {
          size: String(data.byteLength),
        });
      }
      emulatorRef.current?.writeOutput(data);
      markResumeAnchor(outputTerminalId);
    },
  );

  const handleStreamRestore = useStableEvent(
    ({ terminalId: restoreTerminalId, data }: { terminalId: string; data: Uint8Array }) => {
      workspaceTerminalSession.snapshots.clear({ terminalId: restoreTerminalId });
      if (terminalIdRef.current !== restoreTerminalId) {
        return;
      }
      emulatorRef.current?.restoreOutput(data);
      markResumeAnchor(restoreTerminalId);
    },
  );

  const handleStreamSnapshot = useStableEvent(
    ({ terminalId: snapshotTerminalId, state }: { terminalId: string; state: TerminalState }) => {
      workspaceTerminalSession.snapshots.set({ terminalId: snapshotTerminalId, state });
      if (terminalIdRef.current !== snapshotTerminalId) {
        return;
      }
      emulatorRef.current?.renderSnapshot(state);
      markResumeAnchor(snapshotTerminalId);
    },
  );

  const getStreamRestoreOptions = useStableEvent(() => {
    const anchor = resumeAnchorRef.current;
    sentPalette.current = canClaimTerminalSizeRef.current ? paletteKey : null;
    const restoreSize = canClaimTerminalSizeRef.current ? measuredTerminalSizeRef.current : null;
    if (restoreSize) {
      lastSentTerminalSizeRef.current = restoreSize;
    }
    return resolveTerminalRestoreOptions({
      canResume:
        anchor !== null &&
        anchor.emulator === emulatorRef.current &&
        anchor.terminalId === terminalIdRef.current,
      canClaimSize: canClaimTerminalSizeRef.current,
      defaultColors,
      size: restoreSize,
    });
  });

  useEffect(() => {
    streamControllerRef.current?.dispose();
    streamControllerRef.current = null;
    setIsAttaching(false);
    setStreamError(null);

    if (!connection || !isConnected) {
      return;
    }

    const controller = new TerminalStreamController({
      connection: connection.terminal,
      getPreferredSize: getPreferredStreamSize,
      onOutput: handleStreamOutput,
      onRestore: handleStreamRestore,
      onSnapshot: handleStreamSnapshot,
      getRestoreOptions: getStreamRestoreOptions,
      onStatusChange: handleStreamControllerStatus,
    });

    streamControllerRef.current = controller;
    controller.setTerminal({
      terminalId: shouldAttachTerminalStream ? terminalIdRef.current : null,
    });

    return () => {
      controller.dispose();
      if (streamControllerRef.current === controller) {
        streamControllerRef.current = null;
      }
    };
  }, [
    connection,
    getPreferredStreamSize,
    getStreamRestoreOptions,
    handleStreamControllerStatus,
    handleStreamOutput,
    handleStreamRestore,
    handleStreamSnapshot,
    isConnected,
    shouldAttachTerminalStream,
  ]);

  useEffect(() => {
    pendingTerminalInputRef.current = [];
    const nextTerminalId = shouldAttachTerminalStream ? terminalId : null;
    streamControllerRef.current?.setTerminal({
      terminalId: nextTerminalId,
    });
  }, [shouldAttachTerminalStream, terminalId]);

  const enqueuePendingTerminalInput = useCallback((entry: PendingTerminalInput) => {
    const queue = pendingTerminalInputRef.current;
    queue.push(entry);
    if (queue.length > 512) {
      queue.splice(0, queue.length - 512);
    }
  }, []);

  const dispatchTerminalInputEntry = useCallback(
    (entry: PendingTerminalInput): boolean => {
      if (!connection) {
        return false;
      }

      const currentTerminalId = terminalIdRef.current;
      if (!currentTerminalId) {
        return false;
      }

      if (entry.type === "data") {
        connection.terminal.sendTerminalInput(currentTerminalId, {
          type: "input",
          data: entry.data,
        });
        return true;
      }

      dispatchTerminalKeyInput({
        keyInput: entry.input,
        inputMode: inputModeRef.current,
        sendData: (data) =>
          connection.terminal.sendTerminalInput(currentTerminalId, {
            type: "input",
            data,
          }),
      });
      return true;
    },
    [connection],
  );

  const flushPendingTerminalInput = useCallback(() => {
    const queue = pendingTerminalInputRef.current;
    if (queue.length === 0) {
      return;
    }

    let sentCount = 0;
    while (sentCount < queue.length) {
      const entry = queue[sentCount];
      if (!entry) {
        break;
      }
      if (!dispatchTerminalInputEntry(entry)) {
        break;
      }
      sentCount += 1;
    }

    if (sentCount > 0) {
      queue.splice(0, sentCount);
    }
  }, [dispatchTerminalInputEntry]);

  useEffect(() => {
    if (!isAttaching && !streamError) {
      flushPendingTerminalInput();
    }
  }, [flushPendingTerminalInput, isAttaching, streamError]);

  const clearPendingModifiers = useCallback(() => {
    setModifiers({ ...EMPTY_MODIFIERS });
  }, []);

  const sendTerminalKey = useCallback(
    (input: {
      key: string;
      ctrl: boolean;
      shift: boolean;
      alt: boolean;
      meta?: boolean;
    }): boolean => {
      if (!connection || !terminalIdRef.current) {
        enqueuePendingTerminalInput({
          type: "key",
          input: {
            ...createTerminalKeyInput({
              key: input.key,
              modifiers: {
                ctrl: input.ctrl,
                shift: input.shift,
                alt: input.alt,
              },
              meta: input.meta,
            }),
          },
        });
        return true;
      }

      const pendingEntry: PendingTerminalInput = {
        type: "key",
        input: createTerminalKeyInput({
          key: input.key,
          modifiers: {
            ctrl: input.ctrl,
            shift: input.shift,
            alt: input.alt,
          },
          meta: input.meta,
        }),
      };
      if (!dispatchTerminalInputEntry(pendingEntry)) {
        enqueuePendingTerminalInput(pendingEntry);
      }
      return true;
    },
    [connection, dispatchTerminalInputEntry, enqueuePendingTerminalInput],
  );

  const handleTerminalData = useCallback(
    async (data: string) => {
      if (data.length === 0) {
        return;
      }

      if (hasPendingTerminalModifiers(modifiers)) {
        const pendingResolution = resolvePendingModifierDataInput({
          data,
          pendingModifiers: modifiers,
        });
        if (pendingResolution.mode === "key") {
          if (
            sendTerminalKey({
              key: pendingResolution.key,
              ctrl: modifiers.ctrl,
              shift: modifiers.shift,
              alt: modifiers.alt,
              meta: false,
            })
          ) {
            clearPendingModifiers();
            return;
          }
        }

        if (pendingResolution.clearPendingModifiers) {
          clearPendingModifiers();
        }
      }

      if (!connection || !terminalIdRef.current) {
        enqueuePendingTerminalInput({
          type: "data",
          data,
        });
        return;
      }
      const pendingEntry: PendingTerminalInput = {
        type: "data",
        data,
      };
      if (!dispatchTerminalInputEntry(pendingEntry)) {
        enqueuePendingTerminalInput(pendingEntry);
      }
    },
    [
      clearPendingModifiers,
      connection,
      dispatchTerminalInputEntry,
      modifiers,
      sendTerminalKey,
      enqueuePendingTerminalInput,
    ],
  );

  const sendTerminalResize = useStableEvent(
    (input: { size: { rows: number; cols: number }; shouldClaim: boolean }) => {
      const claim = resolveTerminalResizeClaim({
        size: input.size,
        previousSentSize: lastSentTerminalSizeRef.current,
        shouldClaim: input.shouldClaim,
        hasClaimedSize: hasTerminalSizeClaim(),
        readiness: {
          isWorkspaceFocused: isTerminalPresented,
          isPaneFocused,
          isAppActivelyVisible,
          isConnectionReady: connection !== null,
          isConnected,
          isRendererReady: isTerminalRendererReady,
        },
      });
      let sent = false;
      if (connection && terminalId && claim.shouldSend) {
        lastSentTerminalSizeRef.current = input.size;
        connection.terminal.sendTerminalInput(terminalId, {
          type: "resize",
          rows: input.size.rows,
          cols: input.size.cols,
          intent: claim.intent,
        });
        sent = true;
      }
      const requestedKey = paneFocusResizeClaimRef.current.requestedKey;
      if (requestedKey && claim.intent === "claim") {
        paneFocusResizeClaimRef.current = settleFocusClaim(paneFocusResizeClaimRef.current, {
          key: requestedKey,
          sent,
        });
        if (sent && requestedKey === focusClaimIdentity) {
          workspaceTerminalSession.sizeClaims.set({
            terminalId,
            claimIdentity: requestedKey,
          });
        }
      }
    },
  );

  const handleTerminalResize = useStableEvent(
    (input: { rows: number; cols: number; shouldClaim: boolean; forceClaim?: boolean }) => {
      const { rows, cols } = input;
      if (rows <= 0 || cols <= 0) {
        return;
      }
      const nextSize = { rows: Math.floor(rows), cols: Math.floor(cols) };
      measuredTerminalSizeRef.current = nextSize;
      if (input.shouldClaim && canClaimTerminalSizeRef.current) {
        clearPassiveResizeTimer();
        sendTerminalResize({ size: nextSize, shouldClaim: true });
        return;
      }
      clearPassiveResizeTimer();
      passiveResizeTimerRef.current = setTimeout(() => {
        passiveResizeTimerRef.current = null;
        const settledSize = measuredTerminalSizeRef.current;
        if (settledSize) {
          sendTerminalResize({ size: settledSize, shouldClaim: false });
        }
      }, PASSIVE_TERMINAL_RESIZE_COALESCE_MS);
    },
  );

  const handleTerminalKey = useCallback(
    async (input: { key: string; ctrl: boolean; shift: boolean; alt: boolean; meta: boolean }) => {
      sendTerminalKey(input);
    },
    [sendTerminalKey],
  );

  const handlePendingModifiersConsumed = useCallback(() => {
    clearPendingModifiers();
  }, [clearPendingModifiers]);

  const handleTerminalPaste = useCallback(() => {
    requestTerminalReflow();
    void pasteTerminalClipboard({
      clipboard: { readText: () => Clipboard.readText() },
      terminal: { paste: (text) => emulatorRef.current?.paste(text) },
    }).then(() => refreshClipboardAvailability());
  }, [requestTerminalReflow, refreshClipboardAvailability]);

  const handleTerminalCopy = useCallback(() => {
    void emulatorRef.current
      ?.copySelection({
        writeText: async (text: string) => {
          await Clipboard.writeText(text);
        },
      })
      .then(() => refreshClipboardAvailability());
  }, [refreshClipboardAvailability]);

  const handleKeyboardToggle = useCallback(() => {
    if (isKeyboardToggleVisible) {
      setIsKeyboardToggleVisible(false);
      emulatorRef.current?.blur();
      requestTerminalReflow();
      return;
    }

    setIsKeyboardToggleVisible(true);
    emulatorRef.current?.showKeyboard();
    requestTerminalReflow();
  }, [isKeyboardToggleVisible, requestTerminalReflow]);

  const handleInputModeChange = useCallback((state: TerminalInputModeState) => {
    inputModeRef.current = state;
  }, []);
  const handleTerminalPasteImage = useCallback(
    async (image: TerminalClipboardImage): Promise<string | null> => {
      if (!connection || !isConnected) {
        toast.error(t("workspace.terminal.hostDisconnected"));
        return null;
      }

      try {
        const result = await connection.workspaceGit.uploadFile({
          fileName: `clipboard-image.${image.fileExtension}`,
          mimeType: image.mimeType,
          bytes: image.bytes,
        });
        if (result.error) {
          throw new Error(result.error);
        }
        if (!result.file) {
          throw new Error(t("composer.errors.uploadFailed"));
        }
        return result.file.path;
      } catch (error) {
        toast.error(
          error instanceof Error && error.message.length > 0
            ? error.message
            : t("composer.errors.uploadFailed"),
        );
        return null;
      }
    },
    [connection, isConnected, t, toast],
  );
  const handleTerminalPasteError = useCallback(
    (reason: TerminalPasteErrorReason) => {
      toast.error(
        t(
          reason === "image-too-large"
            ? "workspace.terminal.clipboardImageTooLarge"
            : "workspace.terminal.clipboardReadFailed",
        ),
      );
    },
    [t, toast],
  );
  const handleResolveLocalFileLink = useCallback(
    async (source: TerminalLocalFileLinkSource): Promise<TerminalLocalFileLinkTarget | null> => {
      const resolution = classifyForResolution(
        { href: source.text, text: source.text, sourceType: "inline-code" },
        { workspaceRoot: cwd },
      );
      if (resolution.kind === "resolved") {
        return resolution.value.kind === "file" ? resolution.value.target : null;
      }
      if (!connection) {
        return null;
      }
      try {
        return await fetchDaemonResolution({
          ambiguousQuery: resolution.ambiguousQuery,
          token: resolution.token,
          target: resolution.target,
          workspaceRoot: cwd,
          getDirectorySuggestions: (input) =>
            connection.workspaceGit.getDirectorySuggestions(input),
        });
      } catch {
        return null;
      }
    },
    [connection, cwd],
  );
  const handleOpenLocalFileLink = useCallback(
    (target: TerminalLocalFileLinkTarget, disposition: OpenFileDisposition) => {
      const location = normalizeWorkspaceFileLocation(target);
      if (!location) {
        return;
      }
      onOpenWorkspaceFile({ location, disposition });
    },
    [onOpenWorkspaceFile],
  );

  const toggleModifier = useCallback(
    (modifier: keyof ModifierState) => {
      setModifiers((current) => ({ ...current, [modifier]: !current[modifier] }));
      requestTerminalFocus();
      requestTerminalReflow();
    },
    [requestTerminalFocus, requestTerminalReflow],
  );

  const sendVirtualKey = useCallback(
    (key: string) => {
      sendTerminalKey({
        key,
        ctrl: modifiers.ctrl,
        shift: modifiers.shift,
        alt: modifiers.alt,
        meta: false,
      });
      clearPendingModifiers();
      requestTerminalFocus();
      requestTerminalReflow();
    },
    [
      clearPendingModifiers,
      modifiers.alt,
      modifiers.ctrl,
      modifiers.shift,
      requestTerminalFocus,
      requestTerminalReflow,
      sendTerminalKey,
    ],
  );

  const containerStyle = useMemo<CSSProperties>(
    () => ({ backgroundColor: terminalTheme.colors.surface0 }),
    [terminalTheme],
  );
  const outputStyle = useMemo<CSSProperties>(
    () => ({ backgroundColor: terminalTheme.colors.surface0 }),
    [terminalTheme],
  );
  const errorRowStyle = useMemo<CSSProperties>(
    () => ({
      borderTopColor: terminalTheme.colors.border,
      backgroundColor: terminalTheme.colors.surface1,
    }),
    [terminalTheme],
  );
  const mutedTextStyle = useMemo<CSSProperties>(
    () => ({ color: terminalTheme.colors.foregroundMuted }),
    [terminalTheme],
  );
  const errorTextStyle = useMemo<CSSProperties>(
    () => ({ color: terminalTheme.colors.destructive }),
    [terminalTheme],
  );
  const keyboardStyle = useMemo<CSSProperties>(
    () => ({
      borderTopColor: terminalTheme.colors.border,
      backgroundColor: terminalTheme.colors.surface0,
    }),
    [terminalTheme],
  );

  const handleSwipeRight = useCallback(() => {
    if (!swipeGesturesEnabled) return;
    emulatorRef.current?.blur();
    showMobileAgentList();
  }, [swipeGesturesEnabled, showMobileAgentList]);

  const handleSwipeLeft = useCallback(() => {
    if (!swipeGesturesEnabled) return;
    emulatorRef.current?.blur();
    onOpenFileExplorer();
  }, [swipeGesturesEnabled, onOpenFileExplorer]);
  const showFloatingCopyAction = shouldShowTerminalFloatingCopyAction({
    hasSelection,
    isCompact: isMobile,
  });

  const renderVirtualKeyboardControl = (control: TerminalVirtualKeyboardControl) => {
    const controlId = getTerminalVirtualKeyboardControlId(control);
    switch (control.type) {
      case "key":
        return (
          <VirtualKeyButton
            key={controlId}
            id={control.button.id}
            label={control.button.label}
            keyValue={control.button.key}
            onSend={sendVirtualKey}
          />
        );
      case "modifier":
        return (
          <ModifierButton
            key={controlId}
            modifier={control.modifier}
            active={modifiers[control.modifier]}
            onToggle={toggleModifier}
          />
        );
      case "paste":
        return (
          <TerminalPasteAction
            key={controlId}
            hasClipboardText={hasClipboardText}
            onPaste={handleTerminalPaste}
          />
        );
      case "keyboardToggle":
        return (
          <KeyboardToggleButton
            key={controlId}
            isKeyboardVisible={isKeyboardToggleVisible}
            onToggle={handleKeyboardToggle}
          />
        );
    }
  };
  const showLoadingOverlay = shouldShowTerminalLoadingOverlay({
    isWorkspaceFocused: isTerminalPresented,
    hasStreamError: Boolean(streamError),
    isAttaching: isAttaching && completedAttachIdentityRef.current !== focusClaimIdentity,
    rendererReadyStreamKey,
    terminalStreamKey,
  });

  const ready = !streamError && !showLoadingOverlay && isTerminalRendererReady;
  const canFind = isTerminalPresented && isPaneFocused && ready;

  if (!connection || !isConnected) {
    return (
      <div className="flex flex-1 items-center justify-center px-4">
        <span className="text-center text-sm" style={mutedTextStyle}>
          {t("workspace.terminal.hostDisconnected")}
        </span>
      </div>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col" style={containerStyle}>
      <div
        data-testid="terminal-output"
        className="relative flex min-h-0 flex-1 flex-col"
        style={outputStyle}
      >
        <div className="flex min-h-0 flex-1 flex-col">
          <TerminalEmulator
            ref={emulatorRef}
            streamKey={terminalStreamKey}
            testId="terminal-surface"
            xtermTheme={xtermTheme}
            scrollbackLines={settings.terminalScrollbackLines}
            fontFamily={terminalFontFamily}
            fontSize={settings.codeFontSize}
            keyboardInset={keyboardInset}
            isKeyboardVisible={isKeyboardVisible}
            swipeGesturesEnabled={swipeGesturesEnabled}
            initialSnapshot={initialSnapshot}
            onRendererReadyChange={handleRendererReadyChange}
            onSwipeRight={handleSwipeRight}
            onSwipeLeft={handleSwipeLeft}
            onInput={handleTerminalData}
            onFocus={handleTerminalFocus}
            onResize={handleTerminalResize}
            onTerminalKey={handleTerminalKey}
            onInputModeChange={handleInputModeChange}
            onPasteImage={handleTerminalPasteImage}
            onPasteError={handleTerminalPasteError}
            onSelectionChange={handleSelectionChange}
            onResolveLocalFileLink={handleResolveLocalFileLink}
            onOpenLocalFileLink={handleOpenLocalFileLink}
            onPendingModifiersConsumed={handlePendingModifiersConsumed}
            pendingModifiers={modifiers}
            focusRequestToken={focusRequestToken}
            resizeRequestToken={resizeRequestToken}
          />
        </div>

        <TerminalFind
          ref={findRef}
          key={terminalStreamKey}
          terminal={emulatorRef}
          active={canFind}
        />

        {showLoadingOverlay ? (
          <div
            className="pointer-events-none absolute inset-0 flex items-center justify-center bg-black/16"
            data-testid="terminal-attach-loading"
          >
            <Spinner className="size-4" style={mutedTextStyle} />
          </div>
        ) : null}

        {showFloatingCopyAction ? (
          <div className="absolute right-3 bottom-12 z-2">
            <TerminalFloatingCopyAction hasSelection={hasSelection} onCopy={handleTerminalCopy} />
          </div>
        ) : null}
      </div>

      {streamError ? (
        <div className="border-t px-3 py-1" style={errorRowStyle}>
          <span className="line-clamp-2 text-xs" style={errorTextStyle}>
            {streamError}
          </span>
        </div>
      ) : null}

      {isMobile ? (
        <div className="border-t p-2" style={keyboardStyle} data-testid="terminal-virtual-keyboard">
          <div className="flex flex-col gap-1">
            {TERMINAL_VIRTUAL_KEYBOARD_ROWS.map((row) => (
              <div
                key={row.map(getTerminalVirtualKeyboardControlId).join(":")}
                className="flex items-center gap-1"
              >
                {row.map(renderVirtualKeyboardControl)}
              </div>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
}
