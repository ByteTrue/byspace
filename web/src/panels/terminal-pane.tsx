// Port of archive/expo-app:packages/app/src/components/terminal-pane.tsx. The terminal logic is the Expo file's
// (stream attach and replay, size claims, focus, keys and modifiers, paste, copy, local file links,
// the phone's key rows); the view is DOM and Tailwind.
// Converted from the Expo file by archive/expo-app:web/scripts/port/terminal-pane.py; edit it directly.
import { TerminalFind } from "./terminal-find";
import { Toggle } from "@/ui/toggle";
import { Button } from "@/ui/button";
import { useRetainedPanelActive } from "@/widgets/retained-panel";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type CSSProperties,
  type FocusEvent,
  type PointerEvent,
} from "react";
import * as Clipboard from "@/platform/clipboard";
import { Keyboard as KeyboardIcon, KeyboardOff as KeyboardOffIcon } from "lucide-react";
import type { TerminalState } from "@/protocol/messages";
import { parseServerInfoStatusPayload } from "@/protocol/server-info";
import {
  DEFAULT_TERMINAL_INPUT_MODE_STATE,
  type TerminalInputModeState,
} from "@/protocol/terminal-input-mode";
import { useTranslation } from "react-i18next";
import {
  getHostRuntimeStore,
  useHostRuntimeConnection,
  useHostRuntimeConnectionEpoch,
  useHostRuntimeIsConnected,
  useHostRuntimeHelloRejection,
} from "@/runtime/host-runtime";
import { DaemonRpcError } from "@/rpc/error";
import { getIsAppActivelyVisible } from "@/platform/app-visibility";
import {
  TerminalEarlyTyping,
  type LiveTerminalInputAttempt,
} from "@/terminal/runtime/terminal-input-attempt";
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
import type {
  TerminalFilePasteProgress,
  TerminalPasteFile,
} from "@/terminal/runtime/terminal-file-paste";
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
  type TerminalRendererReadyChange,
} from "@/panels/terminal-renderer-readiness";
import { useAppSettings } from "@/hooks/use-settings";
import { resolveTerminalWorkspaceLink } from "./resolve-terminal-workspace-link";
import type { TerminalPasteErrorReason } from "@/terminal/runtime/terminal-emulator-runtime";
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
  workspaceId: string;
  terminalId: string;
  onLaunchTerminal?: () => void;
  isWorkspaceFocused: boolean;
  isPaneFocused: boolean;
  onOpenFileExplorer: () => void;
  onOpenWorkspaceFile: (request: WorkspaceFileOpenRequest) => void;
  onRevealTerminalDirectory: (path: string, attempt: LiveTerminalInputAttempt) => Promise<void>;
}

// Trailing window that collapses one burst of passive refits into a single PTY resize.
// ponytail: fixed delay, not adaptive — shorten only if drift correction ever feels late.
const PASSIVE_TERMINAL_RESIZE_COALESCE_MS = 250;

const TOUCH_POINTER_QUERY = "(pointer: coarse)";

function subscribeTouchPointer(onChange: () => void) {
  const media = window.matchMedia(TOUCH_POINTER_QUERY);
  media.addEventListener("change", onChange);
  return () => media.removeEventListener("change", onChange);
}

const hasTouchPointer = () => window.matchMedia(TOUCH_POINTER_QUERY).matches;

const MODIFIER_LABELS = {
  ctrl: "Ctrl",
  shift: "Shift",
  alt: "Alt",
} as const;

const EMPTY_MODIFIERS = EMPTY_TERMINAL_KEY_MODIFIERS;

type ModifierState = TerminalKeyModifierState;

type AttachPhase = "attaching" | "reconnecting" | "live" | "failed" | "ended" | "denied";

type InputDisposition = AttachPhase | "readOnly";

function useTerminalAccess(serverId: string) {
  const permissions = useSessionStore((state) => state.sessions[serverId]?.serverInfo?.permissions);
  const rejection = useHostRuntimeHelloRejection(serverId)?.reason;
  return {
    readDenied:
      permissions?.includes("workspace.read") === false ||
      rejection === "account_revoked" ||
      rejection === "invalid_credential" ||
      rejection === "auth_required",
    writeDenied: permissions?.includes("workspace.write") === false,
  };
}

function resolveAttachPhase(phase: AttachPhase, readDenied: boolean, online: boolean): AttachPhase {
  if (readDenied || phase === "denied") return "denied";
  if (phase === "ended") return "ended";
  return online ? phase : "reconnecting";
}

function TerminalAttachStatus({
  disposition,
  rowStyle,
  mutedStyle,
  errorStyle,
  onRetry,
  onLaunch,
}: {
  disposition: InputDisposition;
  rowStyle: CSSProperties;
  mutedStyle: CSSProperties;
  errorStyle: CSSProperties;
  onRetry: () => void;
  onLaunch?: () => void;
}) {
  const { t } = useTranslation();
  if (disposition === "live") return null;
  const failed = disposition === "failed" || disposition === "denied";
  return (
    <div className="flex shrink-0 items-center gap-2 border-t px-3 py-1" style={rowStyle}>
      <span
        data-testid={disposition === "attaching" ? "terminal-attach-loading" : undefined}
        role={failed ? "alert" : "status"}
        className="text-xs"
        style={failed ? errorStyle : mutedStyle}
      >
        {t(`workspace.terminal.attach.${disposition}`)}
      </span>
      {disposition === "failed" ? (
        <Button size="sm" variant="outline" onClick={onRetry}>
          {t("workspace.terminal.attach.retry")}
        </Button>
      ) : null}
      {disposition === "ended" && onLaunch ? (
        <Button size="sm" variant="outline" onClick={onLaunch}>
          {t("workspace.terminal.attach.launch")}
        </Button>
      ) : null}
    </div>
  );
}

function preserveTerminalFocus(event: PointerEvent<HTMLDivElement>) {
  if (document.activeElement?.classList.contains("xterm-helper-textarea")) {
    event.preventDefault();
  }
}

interface AttachAttempt {
  phase: AttachPhase;
  pendingOutput: Promise<void> | null;
  earlyTyping: TerminalEarlyTyping;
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
      className="min-w-0 flex-1 px-1"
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
      className="min-w-0 flex-1 px-1"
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
      className="min-w-0 flex-1 px-1"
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
  workspaceId,
  terminalId,
  onLaunchTerminal,
  isWorkspaceFocused,
  isPaneFocused,
  onOpenFileExplorer,
  onOpenWorkspaceFile,
  onRevealTerminalDirectory,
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
  const terminalFontFamily = useMemo(() => {
    const trimmed = settings.monoFontFamily.trim();
    return trimmed.length > 0 ? trimmed : undefined;
  }, [settings.monoFontFamily]);
  const isMobile = useIsCompactFormFactor();
  const mobileView = usePanelStore((state) => state.mobilePanel.target);
  const showMobileAgentList = usePanelStore((state) => state.showMobileAgentList);
  const touchPointer = useSyncExternalStore(
    subscribeTouchPointer,
    hasTouchPointer,
    hasTouchPointer,
  );
  const showTouchKeyboard = isMobile || touchPointer;
  const [keyboardInset, setKeyboardInset] = useState(0);

  const connection = useHostRuntimeConnection(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);
  const connectionEpoch = useHostRuntimeConnectionEpoch(serverId);
  const isTerminalPresented = retainedPanelActive && isWorkspaceFocused;
  const isTerminalStreamActive = isWorkspaceFocused && retainedPanelActive;
  const setFocusedTerminalId = useSessionStore((state) => state.setFocusedTerminalId);

  const scopeKey = `${serverId}:${workspaceId}`;
  const [authorityEpoch, setAuthorityEpoch] = useState(0);
  const terminalStreamKey = `${scopeKey}:${terminalId}:${authorityEpoch}`;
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
  const { readDenied, writeDenied } = useTerminalAccess(serverId);
  const [attachPhase, setAttachPhase] = useState<AttachPhase>("attaching");
  const [retryCount, setRetryCount] = useState(0);
  const scopeChangedRef = useRef(false);
  const endedRef = useRef(false);
  const attachedBeforeRef = useRef(false);
  const attachAttemptRef = useRef<AttachAttempt | null>(null);
  const gestureRef = useRef<AbortController | null>(null);
  const [rendererReadyStreamKey, setRendererReadyStreamKey] = useState<string | null>(null);
  const isTerminalRendererReady = rendererReadyStreamKey === terminalStreamKey;
  const canClaimTerminalSize =
    !readDenied &&
    !writeDenied &&
    isPaneFocused &&
    canRequestFocusClaim({
      isWorkspaceFocused: isTerminalPresented,
      isPaneFocused,
      isAppActivelyVisible,
      isConnectionReady: connection !== null,
      isConnected,
      isRendererReady: isTerminalRendererReady,
    });
  const shouldAttachTerminalStream =
    isTerminalStreamActive && isTerminalRendererReady && !readDenied;
  const [modifiers, setModifiers] = useState<ModifierState>(EMPTY_MODIFIERS);
  const [hasSelection, setHasSelection] = useState(false);
  const [filePasteProgress, setFilePasteProgress] = useState<TerminalFilePasteProgress | null>(
    null,
  );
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

  useEffect(() => {
    const viewport = window.visualViewport;
    if (!showTouchKeyboard || !viewport) return;
    const resize = () => {
      const inset = viewport.scale === 1 ? window.innerHeight - viewport.height : 0;
      setKeyboardInset(inset > 80 ? inset : 0);
    };
    resize();
    viewport.addEventListener("resize", resize);
    return () => viewport.removeEventListener("resize", resize);
  }, [showTouchKeyboard]);

  useEffect(() => {
    setIsKeyboardToggleVisible(keyboardInset > 0);
  }, [keyboardInset]);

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
      if (isTerminalStreamActive) return;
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
      attachAttemptRef.current?.phase !== "live" ||
      !connectionIsCurrent()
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

  const clearPendingModifiers = useCallback(() => setModifiers(EMPTY_MODIFIERS), []);
  const cancelGesture = useCallback(() => {
    gestureRef.current?.abort();
    gestureRef.current = null;
    attachAttemptRef.current?.earlyTyping.clear();
    clearPendingModifiers();
  }, [clearPendingModifiers]);

  useLayoutEffect(() => {
    if (!isPaneFocused || !isTerminalPresented || !isAppActivelyVisible || writeDenied) {
      cancelGesture();
    }
  }, [cancelGesture, isAppActivelyVisible, isPaneFocused, isTerminalPresented, writeDenied]);

  useLayoutEffect(() => {
    if (readDenied) {
      cancelGesture();
      workspaceTerminalSession.snapshots.clear({ terminalId });
      resumeAnchorRef.current = null;
    }
  }, [cancelGesture, readDenied, terminalId, workspaceTerminalSession.snapshots]);

  const connectionIsCurrent = useStableEvent(() => {
    const host = getHostRuntimeStore().getSnapshot(serverId);
    return Boolean(
      isConnected &&
      connection &&
      host?.daemonConnection === connection &&
      host.connectionEpoch === connectionEpoch &&
      connection.getConnectionState().status === "connected",
    );
  });

  const canUseInput = useStableEvent(() => {
    const currentPermissions =
      useSessionStore.getState().sessions[serverId]?.serverInfo?.permissions;
    return (
      isTerminalPresented &&
      isPaneFocused &&
      getIsAppActivelyVisible() &&
      !readDenied &&
      !writeDenied &&
      currentPermissions?.includes("workspace.read") !== false &&
      currentPermissions?.includes("workspace.write") !== false &&
      connectionIsCurrent()
    );
  });

  const sendLiveInput = useStableEvent((data: string): boolean => {
    if (!data || attachAttemptRef.current?.phase !== "live" || !canUseInput()) return false;
    try {
      connection?.terminal.sendTerminalInput(terminalId, { type: "input", data });
      return true;
    } catch {
      // A disconnect may race the final transport write. Never replay those bytes.
      cancelGesture();
      return false;
    }
  });

  const captureLiveTerminalInputAttempt = useStableEvent((): LiveTerminalInputAttempt | null => {
    const attempt = attachAttemptRef.current;
    if (attempt?.phase !== "live" || !canUseInput()) return null;
    const gesture = gestureRef.current ?? new AbortController();
    gestureRef.current = gesture;
    const isCurrent = () =>
      !gesture.signal.aborted &&
      attachAttemptRef.current === attempt &&
      attempt.phase === "live" &&
      canUseInput();
    return {
      serverId,
      workspaceId,
      terminalId,
      signal: gesture.signal,
      isCurrent,
      send: (data) => isCurrent() && sendLiveInput(data),
    };
  });

  useLayoutEffect(() => {
    if (!connection || !isConnected || !isWorkspaceFocused) return;

    const unsubscribeExit = connection.host.on("terminal_stream_exit", (message) => {
      if (message.type !== "terminal_stream_exit" || message.payload.terminalId !== terminalId)
        return;
      endedRef.current = true;
      const attempt = attachAttemptRef.current;
      if (attempt) attempt.phase = "ended";
      cancelGesture();
      workspaceTerminalSession.snapshots.clear({ terminalId });
      resumeAnchorRef.current = null;
      streamControllerRef.current?.handleTerminalExit({ terminalId });
      setAttachPhase("ended");
    });
    const unsubscribeAuthority = connection.host.on("status", (message) => {
      if (message.type !== "status" || !parseServerInfoStatusPayload(message.payload)?.scopeChanged)
        return;
      scopeChangedRef.current = true;
      const attempt = attachAttemptRef.current;
      if (attempt) attempt.phase = "denied";
      cancelGesture();
      workspaceTerminalSession.snapshots.clear({ terminalId });
      resumeAnchorRef.current = null;
      setAttachPhase("attaching");
      setAuthorityEpoch((value) => value + 1);
    });
    return () => {
      unsubscribeExit();
      unsubscribeAuthority();
    };
  }, [
    cancelGesture,
    connection,
    isConnected,
    isWorkspaceFocused,
    terminalId,
    workspaceTerminalSession.snapshots,
  ]);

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

  const getPreferredStreamSize = useStableEvent(() => {
    if (!lastSentTerminalSizeRef.current || !canClaimTerminalSizeRef.current) {
      return null;
    }
    return measuredTerminalSizeRef.current ?? lastSentTerminalSizeRef.current;
  });

  const commitAttachOutput = (write: (onCommitted?: () => void) => void) => {
    const attempt = attachAttemptRef.current;
    if (attempt?.phase !== "attaching") {
      write();
      return;
    }
    attempt.pendingOutput = new Promise<void>((resolve) => write(resolve));
  };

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
      const emulator = emulatorRef.current;
      if (emulator) commitAttachOutput((done) => emulator.writeOutput(data, done));
      markResumeAnchor(outputTerminalId);
    },
  );

  const handleStreamRestore = useStableEvent(
    ({ terminalId: restoreTerminalId, data }: { terminalId: string; data: Uint8Array }) => {
      workspaceTerminalSession.snapshots.clear({ terminalId: restoreTerminalId });
      if (terminalIdRef.current !== restoreTerminalId) {
        return;
      }
      const emulator = emulatorRef.current;
      if (emulator) commitAttachOutput((done) => emulator.restoreOutput(data, done));
      markResumeAnchor(restoreTerminalId);
    },
  );

  const handleStreamSnapshot = useStableEvent(
    ({ terminalId: snapshotTerminalId, state }: { terminalId: string; state: TerminalState }) => {
      workspaceTerminalSession.snapshots.set({ terminalId: snapshotTerminalId, state });
      if (terminalIdRef.current !== snapshotTerminalId) {
        return;
      }
      const emulator = emulatorRef.current;
      if (emulator) commitAttachOutput((done) => emulator.renderSnapshot(state, done));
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

  useLayoutEffect(() => {
    if (endedRef.current || !connection || !isConnected || !shouldAttachTerminalStream) return;

    const attempt: AttachAttempt = {
      phase: "attaching",
      earlyTyping: new TerminalEarlyTyping(),
      pendingOutput: null,
    };
    attachAttemptRef.current = attempt;
    setAttachPhase(attachedBeforeRef.current ? "reconnecting" : "attaching");

    const isCurrent = () =>
      attachAttemptRef.current === attempt &&
      attempt.phase === "attaching" &&
      connectionIsCurrent();
    const settle = (phase: AttachPhase) => {
      if (!isCurrent()) return;
      attempt.phase = phase;
      setAttachPhase(phase);
      if (phase === "denied") {
        workspaceTerminalSession.snapshots.clear({ terminalId });
        resumeAnchorRef.current = null;
      }
      if (phase === "ended") endedRef.current = true;
      if (phase !== "live") {
        cancelGesture();
        return;
      }
      attachedBeforeRef.current = true;
      syncPalette();
      attempt.earlyTyping.drain((key) => {
        dispatchTerminalKeyInput({
          keyInput: createTerminalKeyInput({ key, modifiers: EMPTY_MODIFIERS }),
          inputMode: inputModeRef.current,
          sendData: sendLiveInput,
        });
      });
    };

    const hasScopedTerminal = async () => {
      const list = await connection.terminal.listTerminals(cwd, undefined, { workspaceId });
      return list.terminals.some((terminal) => terminal.id === terminalId);
    };
    const failAttachment = (error: unknown) =>
      settle(
        error instanceof DaemonRpcError && error.code === "access_denied" ? "denied" : "failed",
      );

    const resolveAttachment = async (status: TerminalStreamControllerStatus) => {
      if (!isCurrent() || status.isAttaching || status.terminalId !== terminalId) return;
      if (status.denied) {
        settle("denied");
        return;
      }
      if (status.error && status.error !== "Terminal not found") {
        settle("failed");
        return;
      }
      try {
        // The Host handles this scoped read after the subscribe and its initial restore frames.
        // Wait for the renderer to parse those frames before interpreting keys or paste modes.
        const exists = await hasScopedTerminal();
        if (!isCurrent()) return;
        if (!exists) {
          settle("ended");
          return;
        }
        if (status.error) {
          settle("failed");
          return;
        }
        await attempt.pendingOutput;
        settle("live");
      } catch (error) {
        failAttachment(error);
      }
    };

    const controller = new TerminalStreamController({
      connection: connection.terminal,
      getPreferredSize: getPreferredStreamSize,
      onOutput: handleStreamOutput,
      onRestore: handleStreamRestore,
      onSnapshot: handleStreamSnapshot,
      getRestoreOptions: getStreamRestoreOptions,
      onStatusChange: (status) => void resolveAttachment(status),
    });
    streamControllerRef.current = controller;
    // A restored tab can contain an ID that belongs to a different Workspace.
    // Membership must be confirmed before exposing any output for that ID.
    async function startAttachment() {
      try {
        const exists = await hasScopedTerminal();
        if (!isCurrent()) return;
        if (!exists) {
          settle(scopeChangedRef.current ? "denied" : "ended");
          return;
        }
        scopeChangedRef.current = false;
        controller.setTerminal({ terminalId });
      } catch (error) {
        failAttachment(error);
      }
    }
    void startAttachment();

    return () => {
      attachAttemptRef.current = null;
      attempt.earlyTyping.clear();
      cancelGesture();
      streamControllerRef.current = null;
      controller.dispose();
    };
  }, [
    authorityEpoch,
    cancelGesture,
    connection,
    connectionEpoch,
    connectionIsCurrent,
    cwd,
    getPreferredStreamSize,
    getStreamRestoreOptions,
    handleStreamOutput,
    handleStreamRestore,
    handleStreamSnapshot,
    isConnected,
    retryCount,
    sendLiveInput,
    shouldAttachTerminalStream,
    syncPalette,
    terminalId,
    workspaceId,
    workspaceTerminalSession.snapshots,
  ]);

  const sendTerminalKey = useStableEvent(
    (input: {
      key: string;
      ctrl: boolean;
      shift: boolean;
      alt: boolean;
      meta?: boolean;
    }): boolean => {
      const attempt = attachAttemptRef.current;
      if (!attempt || !canUseInput()) return false;
      if (
        attempt.phase === "attaching" &&
        !input.ctrl &&
        !input.shift &&
        !input.alt &&
        !input.meta
      ) {
        return attempt.earlyTyping.enqueue(input.key);
      }
      if (attempt.phase !== "live") return false;
      dispatchTerminalKeyInput({
        keyInput: createTerminalKeyInput({ key: input.key, modifiers: input, meta: input.meta }),
        inputMode: inputModeRef.current,
        sendData: sendLiveInput,
      });
      return true;
    },
  );

  const handleTerminalData = useStableEvent((data: string) => {
    if (!data || !canUseInput()) return;
    if (hasPendingTerminalModifiers(modifiers)) {
      const pending = resolvePendingModifierDataInput({ data, pendingModifiers: modifiers });
      if (pending.clearPendingModifiers) clearPendingModifiers();
      if (pending.mode === "key") {
        sendTerminalKey({ key: pending.key, ...modifiers });
        return;
      }
    }
    const attempt = attachAttemptRef.current;
    if (attempt?.phase === "attaching") {
      attempt.earlyTyping.enqueue(data);
    } else {
      sendLiveInput(data);
    }
  });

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

  const handleTerminalPaste = useStableEvent(() => {
    emulatorRef.current?.pasteFromClipboard();
    requestTerminalReflow();
  });

  const handleTerminalCopy = useCallback(() => {
    void emulatorRef.current?.copySelection({
      writeText: async (text) => {
        await Clipboard.writeText(text);
      },
    });
  }, []);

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
  const handleUploadPasteFile = useStableEvent(
    async (file: TerminalPasteFile, attempt: LiveTerminalInputAttempt): Promise<string> => {
      if (
        !connection ||
        !attempt.isCurrent() ||
        attempt.terminalId !== terminalId ||
        attempt.workspaceId !== workspaceId ||
        attempt.serverId !== serverId
      ) {
        throw new Error("Terminal input attempt changed");
      }
      const result = await connection.workspaceGit.uploadFile({
        ...file,
        // An explicit request ID disables automatic replay across connections.
        requestId: crypto.randomUUID(),
      });
      if (!attempt.isCurrent() || result.error || !result.file) {
        throw new Error("Terminal file upload did not complete");
      }
      return result.file.path;
    },
  );
  const handleTerminalPasteError = useStableEvent((reason: TerminalPasteErrorReason) => {
    const message = {
      "file-too-large": "workspace.terminal.pasteFileTooLarge",
      "file-paste-failed": "workspace.terminal.pasteFileFailed",
      "clipboard-read-failed": "workspace.terminal.clipboardReadFailed",
    } as const;
    toast.error(t(message[reason]));
  });
  const handleFilePasteComplete = useStableEvent(() => {
    toast.show(t("workspace.terminal.pasteFilesComplete"), { variant: "success" });
  });
  const handleResolveLocalFileLink = useStableEvent(
    (source: TerminalLocalFileLinkSource, attempt?: LiveTerminalInputAttempt) => {
      if (!connection) return null;
      return resolveTerminalWorkspaceLink({
        source,
        cwd,
        connection: connection.workspaceGit,
        isCurrent: attempt?.isCurrent,
      });
    },
  );
  const handleOpenLocalFileLink = useStableEvent(
    async (
      target: TerminalLocalFileLinkTarget,
      disposition: OpenFileDisposition,
      attempt: LiveTerminalInputAttempt,
    ) => {
      if (!attempt.isCurrent()) return;
      if (target.kind === "directory") {
        await onRevealTerminalDirectory(target.path, attempt);
        return;
      }
      const location = normalizeWorkspaceFileLocation(target);
      if (location) onOpenWorkspaceFile({ location, disposition });
    },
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
    if (!isMobile) return;
    emulatorRef.current?.blur();
    showMobileAgentList();
  }, [isMobile, showMobileAgentList]);

  const handleSwipeLeft = useCallback(() => {
    if (!isMobile) return;
    emulatorRef.current?.blur();
    onOpenFileExplorer();
  }, [isMobile, onOpenFileExplorer]);
  const showFloatingCopyAction = shouldShowTerminalFloatingCopyAction({
    hasSelection,
    isCompact: showTouchKeyboard,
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
            enabled={inputDisposition === "live"}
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
  const phase = resolveAttachPhase(attachPhase, readDenied, isConnected);
  const inputDisposition = phase === "live" && writeDenied ? "readOnly" : phase;
  const canFind = useMemo(
    () => isTerminalPresented && isPaneFocused && isTerminalRendererReady && phase !== "denied",
    [isTerminalPresented, isPaneFocused, isTerminalRendererReady, phase],
  );
  const paneStyle = useMemo(
    () => (keyboardInset ? { ...containerStyle, paddingBottom: keyboardInset } : containerStyle),
    [containerStyle, keyboardInset],
  );
  const handlePaneBlur = useCallback(
    (event: FocusEvent<HTMLDivElement>) => {
      if (!event.currentTarget.contains(event.relatedTarget)) cancelGesture();
    },
    [cancelGesture],
  );
  const retryAttach = useCallback(() => setRetryCount((count) => count + 1), []);

  return (
    <div
      className="flex min-h-0 flex-1 flex-col"
      style={paneStyle}
      data-terminal-input={inputDisposition}
      onBlurCapture={handlePaneBlur}
    >
      <div
        data-testid="terminal-output"
        className="relative flex min-h-0 flex-1 flex-col"
        style={outputStyle}
      >
        <div className="flex min-h-0 flex-1 flex-col">
          {phase !== "denied" ? (
            <TerminalEmulator
              key={terminalStreamKey}
              ref={emulatorRef}
              streamKey={terminalStreamKey}
              testId="terminal-surface"
              xtermTheme={xtermTheme}
              scrollbackLines={settings.terminalScrollbackLines}
              fontFamily={terminalFontFamily}
              fontSize={settings.codeFontSize}
              swipeGesturesEnabled={isMobile}
              touchSelectionEnabled={showTouchKeyboard}
              initialSnapshot={initialSnapshot}
              onRendererReadyChange={handleRendererReadyChange}
              onSwipeRight={handleSwipeRight}
              onSwipeLeft={handleSwipeLeft}
              onInput={handleTerminalData}
              captureInputAttempt={captureLiveTerminalInputAttempt}
              onFocus={handleTerminalFocus}
              onResize={handleTerminalResize}
              onTerminalKey={handleTerminalKey}
              onInputModeChange={handleInputModeChange}
              onUploadPasteFile={handleUploadPasteFile}
              onFilePasteProgress={setFilePasteProgress}
              onFilePasteComplete={handleFilePasteComplete}
              onPasteError={handleTerminalPasteError}
              onSelectionChange={handleSelectionChange}
              onResolveLocalFileLink={handleResolveLocalFileLink}
              onOpenLocalFileLink={handleOpenLocalFileLink}
              onPendingModifiersConsumed={handlePendingModifiersConsumed}
              pendingModifiers={modifiers}
              focusRequestToken={focusRequestToken}
              resizeRequestToken={resizeRequestToken}
            />
          ) : null}
        </div>

        <TerminalFind
          ref={findRef}
          key={terminalStreamKey}
          terminal={emulatorRef}
          active={canFind}
        />

        {showFloatingCopyAction ? (
          <div className="absolute right-3 bottom-12 z-2">
            <TerminalFloatingCopyAction hasSelection={hasSelection} onCopy={handleTerminalCopy} />
          </div>
        ) : null}
      </div>

      <TerminalAttachStatus
        disposition={inputDisposition}
        rowStyle={errorRowStyle}
        mutedStyle={mutedTextStyle}
        errorStyle={errorTextStyle}
        onRetry={retryAttach}
        onLaunch={onLaunchTerminal}
      />

      {filePasteProgress ? (
        <div
          className="flex items-center gap-2 border-t px-3 py-1"
          onPointerDown={preserveTerminalFocus}
        >
          <span role="status">
            {t("workspace.terminal.pasteFilesProgress", {
              uploaded: filePasteProgress.uploaded,
              total: filePasteProgress.total,
            })}
          </span>
          <Button type="button" size="sm" variant="ghost" onClick={filePasteProgress.cancel}>
            {t("workspace.terminal.cancelPasteFiles")}
          </Button>
        </div>
      ) : null}

      {showTouchKeyboard ? (
        <div
          className="border-t p-2"
          style={keyboardStyle}
          data-testid="terminal-virtual-keyboard"
          onPointerDown={preserveTerminalFocus}
        >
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
