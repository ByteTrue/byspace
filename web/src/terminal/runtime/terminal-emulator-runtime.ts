import {
  pasteTerminalFiles,
  type TerminalFilePasteError,
  type TerminalFilePasteProgress,
  type TerminalPasteFile,
  type TerminalPasteSource,
} from "./terminal-file-paste";
import { encodeTerminalPaste } from "./terminal-paste";
import type { LiveTerminalInputAttempt } from "./terminal-input-attempt";
import { ClipboardAddon } from "@xterm/addon-clipboard";
import { FitAddon } from "@xterm/addon-fit";
import { ImageAddon } from "@xterm/addon-image";
import { darkTheme } from "@/styles/theme";
import { SearchAddon, type ISearchResultChangeEvent } from "@xterm/addon-search";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { LigaturesAddon } from "@xterm/addon-ligatures/lib/addon-ligatures.mjs";
import { Terminal, type ITheme } from "@xterm/xterm";
import type { TerminalState } from "@/protocol/messages";
import type { TerminalInputModeState } from "@/protocol/terminal-input-mode";
import {
  type PendingTerminalModifiers,
  isAppleHandheldPlatform,
  isTerminalModifierDomKey,
  mergeTerminalModifiers,
  normalizeDomTerminalKey,
  normalizeTerminalTransportKey,
  shouldInterceptDomTerminalKey,
} from "@/terminal/keys";
import { renderTerminalSnapshotToAnsi } from "@/protocol/terminal-snapshot";
import { TerminalOutputPipeline, type TerminalOutputSurface } from "./terminal-output-pipeline";
import {
  createTerminalLocalFileLinkProvider,
  type TerminalLocalFileLinkSource,
  type TerminalLocalFileLinkTarget,
} from "../local-links/terminal-local-link-provider";
import type { TerminalClipboardWriter } from "./terminal-clipboard-writer";
import { resolveTerminalFontFamily, resolveTerminalFontSize } from "./terminal-font";

export type TerminalOutputData = Uint8Array;

export interface TerminalLinkHandlerEvent {
  preventDefault?(): void;
}

export interface TerminalLinkHandler {
  activate(event: TerminalLinkHandlerEvent, text: string): void;
}

export function createTerminalLinkHandler(
  onOpenExternalUrl: (url: string) => void,
): TerminalLinkHandler {
  return {
    activate: (event, text) => {
      event.preventDefault?.();
      onOpenExternalUrl(text);
    },
  };
}

export interface TerminalEmulatorWebglAddon {
  activate(terminal: Terminal): void;
  onContextLoss(callback: () => void): void;
  dispose(): void;
}

export interface TerminalEmulatorRuntimeAdapters {
  createWebglAddon?: () => TerminalEmulatorWebglAddon;
}

export type TerminalPasteErrorReason = "clipboard-read-failed" | TerminalFilePasteError;

export interface TerminalEmulatorRuntimeMountInput {
  root: HTMLDivElement;
  host: HTMLDivElement;
  initialSnapshot: TerminalState | null;
  scrollback: number;
  theme: ITheme;
  fontFamily?: string;
  fontSize?: number;
  onRendererReady?: () => void;
}

export interface TerminalEmulatorRuntimeCallbacks {
  onInput?: (data: string) => Promise<void> | void;
  onResize?: (input: TerminalResizeEvent) => Promise<void> | void;
  onTerminalKey?: (input: {
    key: string;
    ctrl: boolean;
    shift: boolean;
    alt: boolean;
    meta: boolean;
  }) => Promise<void> | void;
  onPendingModifiersConsumed?: () => Promise<void> | void;
  onOpenExternalUrl?: (url: string) => Promise<void> | void;
  onResolveLocalFileLink?: (
    source: TerminalLocalFileLinkSource,
    attempt?: LiveTerminalInputAttempt,
  ) => Promise<TerminalLocalFileLinkTarget | null> | TerminalLocalFileLinkTarget | null;
  onOpenLocalFileLink?: (
    target: TerminalLocalFileLinkTarget,
    disposition: "main" | "side",
    attempt: LiveTerminalInputAttempt,
  ) => Promise<void> | void;
  onInputModeChange?: (state: TerminalInputModeState) => Promise<void> | void;
  captureInputAttempt?: () => LiveTerminalInputAttempt | null;
  onUploadPasteFile?: (
    file: TerminalPasteFile,
    attempt: LiveTerminalInputAttempt,
  ) => Promise<string>;
  onFilePasteProgress?: (progress: TerminalFilePasteProgress | null) => void;
  onFilePasteComplete?: () => void;
  onPasteError?: (reason: TerminalPasteErrorReason) => Promise<void> | void;
  onSelectionChange?: (hasSelection: boolean) => void;
}

export interface TerminalResizeEvent {
  rows: number;
  cols: number;
  shouldClaim: boolean;
  forceClaim?: boolean;
}

export interface TerminalResizeRequest {
  forceRefresh?: boolean;
  shouldClaim?: boolean;
  forceClaim?: boolean;
}

export function createTerminalResizeEvent(input: {
  rows: number;
  cols: number;
  shouldClaim: boolean;
  forceClaim: boolean;
}): TerminalResizeEvent {
  return {
    rows: input.rows,
    cols: input.cols,
    shouldClaim: input.shouldClaim,
    forceClaim: input.shouldClaim && input.forceClaim,
  };
}

interface TerminalEmulatorRuntimeDisposables {
  disposeInput: () => void;
  removePasteListener: () => void;
  disconnectResizeObserver: () => void;
  removeWindowResize: () => void;
  removeWindowFocus: () => void;
  removeDocumentVisibilityChange: () => void;
  removeVisualViewportResize: () => void;
  clearFitTimeouts: () => void;
  removeFontListeners: () => void;
  removeTouchListeners: () => void;
  restoreDocumentStyles: () => void;
  restoreViewportStyles: () => void;
  disposeFitAddon: () => void;
  disposeWebglAddon: () => void;
  disposeTerminal: () => void;
}

declare global {
  interface Window {
    __byspaceTerminal?: Terminal;
  }
}

function isMacPlatform(): boolean {
  return (
    typeof navigator !== "undefined" &&
    (/Macintosh|Mac OS/i.test(navigator.userAgent ?? "") ||
      /Mac/i.test((navigator as Navigator & { platform?: string }).platform ?? ""))
  );
}

const isAppleHandheld =
  typeof navigator !== "undefined" &&
  isAppleHandheldPlatform({
    userAgent: navigator.userAgent,
    platform: (navigator as Navigator & { platform?: string }).platform,
    maxTouchPoints: navigator.maxTouchPoints,
  });

const DEFAULT_TOUCH_SCROLL_LINE_HEIGHT_PX = 18;
const TOUCH_SELECTION_LONG_PRESS_MS = 500;
const FIT_TIMEOUT_DELAYS_MS = [0, 16, 48, 120, 250, 500, 1_000, 2_000];
const TERMINAL_CLIPBOARD_IMAGE_EXTENSIONS: Readonly<Record<string, string>> = {
  "image/png": "png",
  "image/jpeg": "jpg",
  "image/gif": "gif",
  "image/webp": "webp",
};
const TERMINAL_LINE_BREAK_RE = /[\r\n]/;
const terminalOutputEncoder = new TextEncoder();

async function readTerminalClipboard(
  items: readonly ClipboardItem[],
  isCurrent: () => boolean,
): Promise<{ files: TerminalPasteSource[]; text: string }> {
  const files: TerminalPasteSource[] = [];
  for (const item of items) {
    const mimeType = item.types.find((type) => TERMINAL_CLIPBOARD_IMAGE_EXTENSIONS[type]);
    if (!mimeType) continue;
    if (!isCurrent()) return { files: [], text: "" };
    const blob = await item.getType(mimeType);
    if (!isCurrent()) return { files: [], text: "" };
    files.push({
      name: `clipboard-image.${TERMINAL_CLIPBOARD_IMAGE_EXTENSIONS[mimeType]}`,
      type: mimeType,
      size: blob.size,
      arrayBuffer: () => blob.arrayBuffer(),
    });
  }
  if (files.length || !isCurrent()) return { files, text: "" };

  const textItem = items.find((item) => item.types.includes("text/plain"));
  if (!textItem) return { files, text: "" };
  const blob = await textItem.getType("text/plain");
  if (!isCurrent()) return { files, text: "" };
  const text = await blob.text();
  return { files, text: isCurrent() ? text : "" };
}

function getClipboardEventFiles(data: DataTransfer | null): File[] {
  const files = Array.from(data?.files ?? []);
  if (files.length) return files;
  // Some clipboard implementations expose File objects only through their items list.
  for (const item of data?.items ?? []) {
    if (item.kind !== "file") continue;
    const file = item.getAsFile();
    if (file) files.push(file);
  }
  return files;
}

function isTerminalPasteShortcut(event: KeyboardEvent): boolean {
  return (
    event.key.toLowerCase() === "v" &&
    !event.shiftKey &&
    !event.altKey &&
    (isMacPlatform() ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey)
  );
}

function isTerminalWindowsImagePasteShortcut(event: KeyboardEvent): boolean {
  return (
    isWindowsPlatform() &&
    event.key.toLowerCase() === "v" &&
    event.altKey &&
    !event.ctrlKey &&
    !event.metaKey &&
    !event.shiftKey
  );
}

function isWindowsPlatform(): boolean {
  if (typeof navigator === "undefined") return false;
  const platform = (navigator as Navigator & { platform?: string }).platform;
  return platform ? /^Win/i.test(platform) : /Windows/i.test(navigator.userAgent ?? "");
}

export function encodeTerminalOutput(text: string): TerminalOutputData {
  return terminalOutputEncoder.encode(text);
}

function withOverviewRulerBorderHidden(theme: ITheme): ITheme {
  return {
    ...theme,
    overviewRulerBorder: theme.background ?? "transparent",
  };
}

export type TerminalFindDirection = "next" | "previous" | "incremental";

interface TerminalFindRequest {
  query: string;
  direction: TerminalFindDirection;
  onResult: (result: ISearchResultChangeEvent) => void;
}

export const TERMINAL_FIND_LIMIT = 20_000;

export class TerminalEmulatorRuntime {
  private callbacks: TerminalEmulatorRuntimeCallbacks = {};
  private pendingModifiers: PendingTerminalModifiers = {
    ctrl: false,
    shift: false,
    alt: false,
  };
  private terminal: Terminal | null = null;
  private searchAddon: SearchAddon | null = null;
  private movingFindFocus = false;
  private fitAddon: FitAddon | null = null;
  private fitAndEmitResize: ((input?: TerminalResizeRequest) => void) | null = null;
  private lastSize: { rows: number; cols: number } | null = null;
  private cleanup: (() => void) | null = null;
  private readonly outputPipeline: TerminalOutputPipeline;
  private readonly createWebglAddon: () => TerminalEmulatorWebglAddon;
  private themeBackgroundElements: HTMLElement[] = [];
  private touchSelectionEnabled = false;
  private clipboardPasteQueue: Promise<void> = Promise.resolve();

  constructor(input?: { adapters?: TerminalEmulatorRuntimeAdapters }) {
    this.createWebglAddon =
      input?.adapters?.createWebglAddon ??
      (() => new WebglAddon() satisfies TerminalEmulatorWebglAddon);
    this.outputPipeline = new TerminalOutputPipeline({
      onInputModeChange: (state) => {
        this.callbacks.onInputModeChange?.(state);
      },
    });
  }

  private handleVisibilityRestore = (): void => {
    if (typeof document !== "undefined" && document.visibilityState !== "visible") {
      return;
    }

    this.fitAndEmitResize?.({ forceRefresh: true, shouldClaim: false });
    if (typeof window.requestAnimationFrame === "function") {
      window.requestAnimationFrame(() => {
        this.fitAndEmitResize?.({ forceRefresh: true, shouldClaim: false });
      });
    }
  };

  setCallbacks(input: { callbacks: TerminalEmulatorRuntimeCallbacks }): void {
    this.callbacks = input.callbacks;
  }

  setTouchSelectionEnabled(input: { enabled: boolean }): void {
    this.touchSelectionEnabled = input.enabled;
  }

  private standalonePasteController = new AbortController();
  private pasteQueueSignal: AbortSignal | null = null;

  private capturePasteAttempt(terminal: Terminal): LiveTerminalInputAttempt | null {
    const capture = this.callbacks.captureInputAttempt;
    if (capture) return capture();
    const signal = this.standalonePasteController.signal;
    const isCurrent = () => !signal.aborted && terminal === this.terminal;
    return {
      serverId: "",
      workspaceId: "",
      terminalId: "",
      signal,
      isCurrent,
      send: (data) => {
        if (!isCurrent()) return false;
        terminal.input(data, true);
        return true;
      },
    };
  }

  private queuePaste(
    attempt: LiveTerminalInputAttempt,
    operation: () => Promise<void> | void,
  ): void {
    if (this.pasteQueueSignal !== attempt.signal) {
      this.pasteQueueSignal = attempt.signal;
      this.clipboardPasteQueue = Promise.resolve();
    }
    const queued = this.clipboardPasteQueue.then(() =>
      attempt.isCurrent() ? operation() : undefined,
    );
    this.clipboardPasteQueue = queued.catch(() => {
      if (attempt.isCurrent()) this.callbacks.onPasteError?.("clipboard-read-failed");
    });
  }

  private pasteFilesForAttempt(
    terminal: Terminal,
    files: TerminalPasteSource[],
    attempt: LiveTerminalInputAttempt,
  ): Promise<void> {
    const upload = this.callbacks.onUploadPasteFile;
    if (!upload) return Promise.resolve();
    const onProgress = this.callbacks.onFilePasteProgress;
    const onComplete = this.callbacks.onFilePasteComplete;
    const onError = this.callbacks.onPasteError;
    const clearProgress = () => onProgress?.(null);
    attempt.signal.addEventListener("abort", clearProgress, { once: true });
    return pasteTerminalFiles({
      files,
      attempt,
      upload,
      isBracketedPaste: () => terminal.modes.bracketedPasteMode,
      progress: (value) => {
        if (attempt.isCurrent()) onProgress?.(value);
      },
      complete: () => onComplete?.(),
      fail: (error) => void onError?.(error),
    }).finally(() => attempt.signal.removeEventListener("abort", clearProgress));
  }

  pasteFiles(files: File[]): void {
    const terminal = this.terminal;
    if (!terminal || !this.callbacks.onUploadPasteFile) return;
    const attempt = this.capturePasteAttempt(terminal);
    if (attempt)
      this.queuePaste(attempt, () => this.pasteFilesForAttempt(terminal, files, attempt));
  }

  private sendPastedText(
    terminal: Terminal,
    text: string,
    attempt: LiveTerminalInputAttempt,
  ): void {
    if (!text || !attempt.isCurrent()) return;
    const forceBracketed = isWindowsPlatform() && TERMINAL_LINE_BREAK_RE.test(text);
    const normalized = text.replace(/\r?\n/g, "\r");
    attempt.send(
      encodeTerminalPaste({
        text: forceBracketed ? normalized.replaceAll("\x1b", "\u241b") : normalized,
        bracketedPaste: forceBracketed || terminal.modes.bracketedPasteMode,
      }),
    );
  }

  pasteFromClipboard(windowsImageShortcut = false): void {
    const terminal = this.terminal;
    if (!terminal) return;
    const attempt = this.capturePasteAttempt(terminal);
    if (!attempt) return;

    // Ask the browser during the initiating gesture. Commit in order once the read is available.
    const clipboard = navigator.clipboard;
    const read = async () => {
      if (typeof clipboard?.read === "function") {
        const items = await clipboard.read();
        if (!attempt.isCurrent()) return null;
        return readTerminalClipboard(items, attempt.isCurrent);
      }
      if (windowsImageShortcut) return { files: [], text: "" };
      const text = await clipboard.readText();
      return attempt.isCurrent() ? { files: [], text } : null;
    };
    const result = read().then(
      (payload) => ({ payload }),
      () => ({ payload: null, failed: true }),
    );
    this.queuePaste(attempt, async () => {
      const outcome = await result;
      if (!attempt.isCurrent()) return;
      if ("failed" in outcome) {
        this.callbacks.onPasteError?.("clipboard-read-failed");
      } else if (outcome.payload?.files.length && this.callbacks.onUploadPasteFile) {
        await this.pasteFilesForAttempt(terminal, outcome.payload.files, attempt);
      } else if (windowsImageShortcut) {
        this.forwardWindowsImagePasteShortcut(terminal);
      } else if (outcome.payload?.text) {
        this.sendPastedText(terminal, outcome.payload.text, attempt);
      }
    });
  }

  private async activateLocalLink(
    source: TerminalLocalFileLinkSource,
    target: TerminalLocalFileLinkTarget,
    disposition: "main" | "side",
    attempt: LiveTerminalInputAttempt,
  ): Promise<void> {
    const current = await this.callbacks.onResolveLocalFileLink?.(source, attempt);
    if (!attempt.isCurrent() || current?.path !== target.path || current.kind !== target.kind)
      return;
    await this.callbacks.onOpenLocalFileLink?.(current, disposition, attempt);
  }

  private forwardWindowsImagePasteShortcut(terminal: Terminal): void {
    if (this.terminal !== terminal) {
      return;
    }
    const onTerminalKey = this.callbacks.onTerminalKey;
    if (!onTerminalKey) {
      return;
    }
    onTerminalKey({
      key: "v",
      ctrl: false,
      shift: false,
      alt: true,
      meta: false,
    });
  }

  private handleClipboardKeyEvent(event: KeyboardEvent, terminal: Terminal): boolean | null {
    if (isTerminalPasteShortcut(event)) {
      return true;
    }

    if (isTerminalWindowsImagePasteShortcut(event)) {
      if (!this.callbacks.onUploadPasteFile || typeof navigator.clipboard?.read !== "function") {
        return true;
      }
      event.preventDefault();
      this.pasteFromClipboard(true);
      return false;
    }

    const pendingCtrl =
      this.pendingModifiers.ctrl && !this.pendingModifiers.shift && !this.pendingModifiers.alt;
    if (
      ((!isMacPlatform() && event.ctrlKey) || pendingCtrl) &&
      !event.shiftKey &&
      !event.altKey &&
      !event.metaKey
    ) {
      const key = event.key.toLowerCase();

      // Ctrl+C: copy selection to clipboard if text is selected, otherwise let xterm send SIGINT
      if (key === "c" && terminal.hasSelection()) {
        void navigator.clipboard.writeText(terminal.getSelection()).catch(() => {});
        if (pendingCtrl) this.callbacks.onPendingModifiersConsumed?.();
        return false;
      }

      return true;
    }

    return null;
  }

  setPendingModifiers(input: { pendingModifiers: PendingTerminalModifiers }): void {
    this.pendingModifiers = input.pendingModifiers;
  }

  getInputModeState(): TerminalInputModeState {
    return this.outputPipeline.getInputModeState();
  }

  mount(input: TerminalEmulatorRuntimeMountInput): void {
    this.unmount();

    input.host.innerHTML = "";
    this.lastSize = null;
    this.outputPipeline.resetAfterUnmount();

    const terminal = new Terminal({
      allowProposedApi: true,
      convertEol: false,
      cursorBlink: true,
      cursorStyle: "bar",
      fontFamily: resolveTerminalFontFamily(input.fontFamily),
      fontSize: resolveTerminalFontSize(input.fontSize),
      lineHeight: 1.0,
      linkHandler: createTerminalLinkHandler((text) => {
        void this.callbacks.onOpenExternalUrl?.(text);
      }),
      macOptionIsMeta: true,
      minimumContrastRatio: 1,
      rescaleOverlappingGlyphs: true,
      scrollbar: {
        width: 8,
      },
      scrollback: input.scrollback,
      theme: withOverviewRulerBorderHidden(input.theme),
    });
    const fitAddon = new FitAddon();
    const unicode11Addon = new Unicode11Addon();
    let webglAddon: TerminalEmulatorWebglAddon | null = null;
    let imageAddon: ImageAddon | null = null;
    let canSignalRendererReady = false;
    let didSignalRendererReady = false;
    const signalRendererReady = (): void => {
      if (!canSignalRendererReady || didSignalRendererReady) return;
      didSignalRendererReady = true;
      input.onRendererReady?.();
    };
    terminal.loadAddon(fitAddon);
    terminal.loadAddon(unicode11Addon);
    terminal.loadAddon(
      new WebLinksAddon((event, uri) => {
        event.preventDefault();
        void this.callbacks.onOpenExternalUrl?.(uri);
      }),
    );
    const localFileLinkProvider = terminal.registerLinkProvider(
      createTerminalLocalFileLinkProvider(terminal, {
        resolveLink: async (source) => {
          const target = await this.callbacks.onResolveLocalFileLink?.(source);
          return target ?? null;
        },
        openLink: (target, disposition, _event, source) => {
          const attempt = this.capturePasteAttempt(terminal);
          if (!attempt) return;
          void this.activateLocalLink(source, target, disposition, attempt);
        },
      }),
    );
    terminal.loadAddon(new ClipboardAddon());
    try {
      terminal.loadAddon(new LigaturesAddon());
    } catch {
      // Ligatures require Font Access API or compatible environment
    }
    terminal.open(input.host);
    this.themeBackgroundElements = this.collectThemeBackgroundElements(input);
    this.applyThemeBackground(input.theme);
    try {
      terminal.unicode.activeVersion = "11";
    } catch {
      // Ignore if unicode API isn't available in this build/runtime.
    }

    const disposeImageAddon = (): void => {
      try {
        imageAddon?.dispose();
      } catch {
        // ignore
      }
      imageAddon = null;
    };
    const disposeWebglRenderer = (): void => {
      if (!webglAddon) {
        return;
      }
      try {
        webglAddon.dispose();
      } catch {
        // ignore
      }
      webglAddon = null;
      disposeImageAddon();
      // WebGL and DOM renderers can have different cell dimensions.
      this.fitAndEmitResize?.({ forceRefresh: true, shouldClaim: false });
    };

    // Browser xterm is a renderer only; it never replies to terminal protocol queries.
    // Replies live on the daemon (one process boundary from the PTY) so they arrive
    // before the foreground app exits, instead of racing back over the websocket.
    // Re-registered after the image addon loads so our handlers stay last in the
    // LIFO dispatch (the image addon registers its own {final:"c"} for sixel DA1).
    const registerProtocolQuerySuppression = (): void => {
      terminal.parser.registerCsiHandler({ final: "c" }, () => true);
      terminal.parser.registerCsiHandler({ prefix: ">", final: "c" }, () => true);
      terminal.parser.registerCsiHandler({ prefix: "=", final: "c" }, () => true);
      terminal.parser.registerCsiHandler({ final: "n" }, () => true);
      terminal.parser.registerCsiHandler({ prefix: "?", final: "n" }, () => true);
      terminal.parser.registerCsiHandler({ final: "R" }, () => true);
      terminal.parser.registerCsiHandler({ intermediates: "$", final: "p" }, () => true);
      terminal.parser.registerCsiHandler(
        { prefix: "?", intermediates: "$", final: "p" },
        () => true,
      );
      for (const code of [10, 11, 12]) {
        terminal.parser.registerOscHandler(code, (data) => data.trim() === "?");
      }
    };
    registerProtocolQuerySuppression();

    let webglAddonRaf: number | null = requestAnimationFrame(() => {
      webglAddonRaf = null;
      try {
        disposeWebglRenderer();
        webglAddon = this.createWebglAddon();
        webglAddon.onContextLoss(() => {
          disposeWebglRenderer();
        });
        terminal.loadAddon(webglAddon);
        imageAddon = new ImageAddon();
        terminal.loadAddon(imageAddon);
        registerProtocolQuerySuppression();
      } catch {
        disposeWebglRenderer();
      }
      canSignalRendererReady = true;
      this.fitAndEmitResize?.({ forceRefresh: true, shouldClaim: false });
    });

    const restoreDocumentStyles = this.applyDocumentBoundsStyles({
      root: input.root,
    });
    const restoreViewportStyles = this.applyViewportTouchStyles({
      host: input.host,
    });

    this.terminal = terminal;
    this.fitAddon = fitAddon;
    this.outputPipeline.attach(terminal satisfies TerminalOutputSurface);
    window.__byspaceTerminal = terminal;

    const fitAndEmitResize = (resizeInput?: TerminalResizeRequest): void => {
      const forceRefresh = resizeInput?.forceRefresh ?? false;
      const shouldClaim = resizeInput?.shouldClaim ?? true;
      const forceClaim = resizeInput?.forceClaim ?? false;
      const currentTerminal = this.terminal;
      const currentFitAddon = this.fitAddon;
      if (!currentTerminal || !currentFitAddon) {
        return;
      }

      if (input.root.offsetWidth === 0 || input.root.offsetHeight === 0) {
        return;
      }

      try {
        currentFitAddon.fit();
      } catch {
        return;
      }

      const nextRows = currentTerminal.rows;
      const nextCols = currentTerminal.cols;
      const previous = this.lastSize;
      if (
        !forceRefresh &&
        !forceClaim &&
        previous &&
        previous.rows === nextRows &&
        previous.cols === nextCols
      ) {
        signalRendererReady();
        return;
      }

      this.lastSize = { rows: nextRows, cols: nextCols };
      this.refreshVisibleRows();
      this.callbacks.onResize?.(
        createTerminalResizeEvent({
          rows: nextRows,
          cols: nextCols,
          shouldClaim,
          forceClaim,
        }),
      );
      signalRendererReady();
    };
    this.fitAndEmitResize = fitAndEmitResize;

    fitAndEmitResize({ forceRefresh: true, shouldClaim: false });

    const inputDisposable = terminal.onData((data) => {
      // DECSET 1004 reports DOM focus transfers as input. Find stays inside this pane.
      const focusReport = data === "\x1b[I" || data === "\x1b[O";
      const localTransfer = this.movingFindFocus && focusReport;
      if (localTransfer) return;
      if (this.outputPipeline.inputSuppressed) {
        return;
      }
      this.callbacks.onInput?.(data);
    });
    const selectionDisposable = terminal.onSelectionChange(() => {
      this.callbacks.onSelectionChange?.(terminal.hasSelection());
    });

    const pasteEventHandler = (event: ClipboardEvent): void => {
      event.preventDefault();
      event.stopPropagation();
      const attempt = this.capturePasteAttempt(terminal);
      if (!attempt) return;

      const files = getClipboardEventFiles(event.clipboardData);
      if (files.length && this.callbacks.onUploadPasteFile) {
        this.queuePaste(attempt, () => this.pasteFilesForAttempt(terminal, files, attempt));
        return;
      }
      const text = event.clipboardData?.getData("text/plain") ?? "";
      this.queuePaste(attempt, () => this.sendPastedText(terminal, text, attempt));
    };
    input.host.addEventListener("paste", pasteEventHandler, true);

    terminal.attachCustomKeyEventHandler((event) => {
      if (event.type !== "keydown" || event.isComposing) {
        return true;
      }

      const clipboardKeyResult = this.handleClipboardKeyEvent(event, terminal);
      if (clipboardKeyResult !== null) {
        return clipboardKeyResult;
      }

      const normalizedKey = normalizeDomTerminalKey(event.key);
      if (!normalizedKey || isTerminalModifierDomKey(event.key)) {
        return true;
      }

      const inputModeState = this.outputPipeline.getInputModeState();
      if (
        !shouldInterceptDomTerminalKey({
          key: normalizedKey,
          ctrlKey: event.ctrlKey,
          shiftKey: event.shiftKey,
          altKey: event.altKey,
          metaKey: event.metaKey,
          pendingModifiers: this.pendingModifiers,
          enhancedInputActive: this.outputPipeline.supportsModifiedEnter(),
          win32InputMode: inputModeState.win32InputMode,
          kittyKeyboardFlags: inputModeState.kittyKeyboardFlags,
          altGraph: event.getModifierState("AltGraph"),
          isAppleHandheld,
        })
      ) {
        return true;
      }

      const modifiers = mergeTerminalModifiers({
        pendingModifiers: this.pendingModifiers,
        ctrlKey: event.ctrlKey,
        shiftKey: event.shiftKey,
        altKey: event.altKey,
        metaKey: event.metaKey,
      });
      this.callbacks.onTerminalKey?.({
        key: normalizeTerminalTransportKey(normalizedKey),
        ...modifiers,
      });

      if (this.pendingModifiers.ctrl || this.pendingModifiers.shift || this.pendingModifiers.alt) {
        this.callbacks.onPendingModifiersConsumed?.();
      }

      event.preventDefault();
      event.stopPropagation();
      return false;
    });

    const removeTouchListeners = this.setupTouchScrollHandlers({
      root: input.root,
      host: input.host,
      terminal,
    });
    const resizeObserver = new ResizeObserver(() => {
      fitAndEmitResize({ shouldClaim: false });
    });
    resizeObserver.observe(input.root);
    resizeObserver.observe(input.host);

    const windowResizeHandler = () => {
      fitAndEmitResize({ shouldClaim: false });
    };
    window.addEventListener("resize", windowResizeHandler);
    const windowFocusHandler = () => {
      this.handleVisibilityRestore();
    };
    window.addEventListener("focus", windowFocusHandler);

    const documentVisibilityChangeHandler = () => {
      this.handleVisibilityRestore();
    };
    document.addEventListener("visibilitychange", documentVisibilityChangeHandler);

    const visualViewport = window.visualViewport;
    const visualViewportResizeHandler = () => {
      fitAndEmitResize({ shouldClaim: false });
    };
    visualViewport?.addEventListener("resize", visualViewportResizeHandler);

    const fitTimeouts = FIT_TIMEOUT_DELAYS_MS.map((delayMs) =>
      window.setTimeout(() => {
        fitAndEmitResize({ forceRefresh: true, shouldClaim: false });
      }, delayMs),
    );

    const fontSet = document.fonts;
    const fontReadyHandler = () => {
      fitAndEmitResize({ forceRefresh: true, shouldClaim: false });
    };
    fontSet?.addEventListener?.("loadingdone", fontReadyHandler);
    void fontSet?.ready
      .then(() => {
        fitAndEmitResize({ forceRefresh: true, shouldClaim: false });
        return;
      })
      .catch(() => {
        // no-op
      });

    window.setTimeout(() => {
      fitAndEmitResize({ forceRefresh: true, shouldClaim: false });
    }, 0);

    if (input.initialSnapshot) {
      this.renderSnapshot({ state: input.initialSnapshot });
    }

    this.outputPipeline.resume();

    const disposables: TerminalEmulatorRuntimeDisposables = {
      disposeInput: () => {
        inputDisposable.dispose();
        selectionDisposable.dispose();
      },
      removePasteListener: () => {
        input.host.removeEventListener("paste", pasteEventHandler, true);
      },
      disconnectResizeObserver: () => {
        resizeObserver.disconnect();
      },
      removeWindowResize: () => {
        window.removeEventListener("resize", windowResizeHandler);
      },
      removeWindowFocus: () => {
        window.removeEventListener("focus", windowFocusHandler);
      },
      removeDocumentVisibilityChange: () => {
        document.removeEventListener("visibilitychange", documentVisibilityChangeHandler);
      },
      removeVisualViewportResize: () => {
        visualViewport?.removeEventListener("resize", visualViewportResizeHandler);
      },
      clearFitTimeouts: () => {
        for (const handle of fitTimeouts) {
          window.clearTimeout(handle);
        }
      },
      removeFontListeners: () => {
        fontSet?.removeEventListener?.("loadingdone", fontReadyHandler);
      },
      removeTouchListeners,
      restoreDocumentStyles,
      restoreViewportStyles,
      disposeFitAddon: () => {
        fitAddon.dispose();
      },
      disposeWebglAddon: () => {
        if (webglAddonRaf !== null) {
          cancelAnimationFrame(webglAddonRaf);
          webglAddonRaf = null;
        }
        disposeWebglRenderer();
        disposeImageAddon();
      },
      disposeTerminal: () => {
        localFileLinkProvider.dispose();
        terminal.dispose();
      },
    };

    this.cleanup = () => {
      disposables.disposeInput();
      disposables.removePasteListener();
      disposables.disconnectResizeObserver();
      disposables.removeWindowResize();
      disposables.removeWindowFocus();
      disposables.removeDocumentVisibilityChange();
      disposables.removeVisualViewportResize();
      disposables.clearFitTimeouts();
      disposables.removeFontListeners();
      disposables.removeTouchListeners();
      disposables.disposeFitAddon();
      disposables.disposeWebglAddon();
      disposables.disposeTerminal();
      disposables.restoreDocumentStyles();
      disposables.restoreViewportStyles();
    };
  }

  write(input: {
    data: TerminalOutputData;
    suppressInput?: boolean;
    onCommitted?: () => void;
  }): void {
    this.outputPipeline.write(input);
  }

  clear(input?: { onCommitted?: () => void }): void {
    this.outputPipeline.clear(input);
  }

  paste(text: string): void {
    const terminal = this.terminal;
    if (!terminal) {
      return;
    }

    const attempt = this.capturePasteAttempt(terminal);
    if (attempt) this.queuePaste(attempt, () => this.sendPastedText(terminal, text, attempt));
  }

  hasSelection(): boolean {
    return this.terminal?.hasSelection() ?? false;
  }

  async copySelection(clipboard: TerminalClipboardWriter): Promise<string> {
    const terminal = this.terminal;
    if (!terminal || !terminal.hasSelection()) {
      return "";
    }

    const selection = terminal.getSelection();
    if (selection.length === 0) {
      return "";
    }

    await clipboard.writeText(selection);
    if (this.terminal === terminal) {
      terminal.clearSelection();
    }
    return selection;
  }

  renderSnapshot(input: { state: TerminalState | null; onCommitted?: () => void }): void {
    if (!input.state) {
      this.clear(input);
      return;
    }
    const screen = encodeTerminalOutput(renderTerminalSnapshotToAnsi(input.state));
    // Complete the parser prefix with the next live frame, including partial UTF-8.
    const tail = atob(input.state.pendingBytes ?? "");
    const data = new Uint8Array(screen.length + tail.length);
    data.set(screen);
    for (let i = 0; i < tail.length; i++) data[screen.length + i] = tail.charCodeAt(i);
    this.restoreOutput({
      data,
      rows: input.state.rows,
      cols: input.state.cols,
      ...(input.onCommitted ? { onCommitted: input.onCommitted } : {}),
    });
  }

  restoreOutput(input: {
    data: TerminalOutputData;
    rows?: number;
    cols?: number;
    onCommitted?: () => void;
  }): void {
    this.outputPipeline.restoreOutput(input);
  }

  resize(input?: TerminalResizeRequest): boolean {
    if (!this.fitAndEmitResize) {
      return false;
    }
    this.fitAndEmitResize(input);
    return true;
  }

  resizeAfterLayout(input?: TerminalResizeRequest): void {
    const terminal = this.terminal;
    const fitSucceeded = this.resize(input);
    if (typeof window.requestAnimationFrame === "function") {
      window.requestAnimationFrame(() => {
        if (this.terminal === terminal) {
          this.resize(fitSucceeded && input ? { ...input, forceRefresh: false } : input);
        }
      });
    }
  }

  setTheme(input: { theme: ITheme }): void {
    const terminal = this.terminal;
    if (!terminal) {
      return;
    }

    try {
      terminal.options.theme = withOverviewRulerBorderHidden(input.theme);
    } catch {
      // ignore
      return;
    }

    this.applyThemeBackground(input.theme);
    this.refreshVisibleRows();
  }

  setScrollback(input: { lines: number }): void {
    const terminal = this.terminal;
    if (!terminal) {
      return;
    }

    try {
      terminal.options.scrollback = input.lines;
    } catch {
      // ignore
      return;
    }

    this.refreshVisibleRows();
  }

  setFont(input: { fontFamily?: string; fontSize?: number }): void {
    const terminal = this.terminal;
    if (!terminal) {
      return;
    }

    try {
      terminal.options.fontFamily = resolveTerminalFontFamily(input.fontFamily);
      terminal.options.fontSize = resolveTerminalFontSize(input.fontSize);
    } catch {
      // ignore
      return;
    }

    this.fitAndEmitResize?.({ forceRefresh: true, shouldClaim: false });
    this.refreshVisibleRows();
  }

  focusFind(field: HTMLInputElement | null): void {
    this.movingFindFocus = true;
    try {
      if (field) field.focus();
      else this.focus();
    } finally {
      this.movingFindFocus = false;
    }
  }

  find({ query, direction, onResult }: TerminalFindRequest): void {
    const terminal = this.terminal;
    if (!terminal) return;
    if (!this.searchAddon) {
      this.searchAddon = new SearchAddon({ highlightLimit: TERMINAL_FIND_LIMIT });
      terminal.loadAddon(this.searchAddon);
      this.searchAddon.onDidChangeResults(onResult);
    }
    const theme = terminal.options.theme;
    const match = theme?.yellow ?? darkTheme.colors.terminal.yellow;
    const active = theme?.blue ?? darkTheme.colors.terminal.blue;
    const incremental = direction === "incremental";
    const options = {
      incremental,
      decorations: {
        matchBorder: match,
        matchOverviewRuler: match,
        activeMatchBorder: active,
        activeMatchColorOverviewRuler: active,
      },
    };
    if (direction === "next") this.searchAddon.findNext(query, options);
    else this.searchAddon.findPrevious(query, options);
  }

  clearFind(): void {
    if (!this.searchAddon) return;
    // Disposal also cancels pending highlight refreshes after output or resize.
    this.searchAddon.dispose();
    this.searchAddon = null;
    this.terminal?.clearSelection();
  }

  focus(input?: { forceRefocus?: boolean }): void {
    const terminal = this.terminal;
    if (!terminal) {
      return;
    }
    if (input?.forceRefocus) {
      terminal.blur();
    }
    terminal.focus();
  }

  blur(): void {
    this.terminal?.blur();
  }

  private refreshVisibleRows(): void {
    const terminal = this.terminal;
    if (!terminal || terminal.rows <= 0) {
      return;
    }

    try {
      terminal.refresh(0, terminal.rows - 1);
    } catch {
      // ignore
    }
  }

  private collectThemeBackgroundElements(input: {
    root: HTMLDivElement;
    host: HTMLDivElement;
  }): HTMLElement[] {
    return [
      input.root,
      input.host,
      ...Array.from(
        input.host.querySelectorAll<HTMLElement>(".xterm, .xterm-screen, .xterm-viewport"),
      ),
    ];
  }

  private applyThemeBackground(theme: ITheme): void {
    const background = theme.background ?? "#0b0b0b";
    for (const element of this.themeBackgroundElements) {
      element.style.backgroundColor = background;
    }
  }

  unmount(): void {
    this.standalonePasteController.abort();
    this.standalonePasteController = new AbortController();
    this.pasteQueueSignal = null;
    this.clipboardPasteQueue = Promise.resolve();
    this.outputPipeline.flushForUnmount();

    if (this.terminal?.hasSelection()) {
      this.callbacks.onSelectionChange?.(false);
    }
    this.cleanup?.();
    this.cleanup = null;
    if (window.__byspaceTerminal === this.terminal) {
      window.__byspaceTerminal = undefined;
    }
    this.searchAddon = null;
    this.terminal = null;
    this.fitAddon = null;
    this.fitAndEmitResize = null;
    this.lastSize = null;
    this.themeBackgroundElements = [];
    this.outputPipeline.detach();
    this.outputPipeline.resetAfterUnmount();
  }

  private applyDocumentBoundsStyles(input: { root: HTMLDivElement }): () => void {
    const documentElement = document.documentElement;
    const body = document.body;
    const rootContainer = input.root.parentElement;

    const previousDocumentElementOverflow = documentElement.style.overflow;
    const previousDocumentElementWidth = documentElement.style.width;
    const previousDocumentElementHeight = documentElement.style.height;
    const previousDocumentElementTextSizeAdjust =
      documentElement.style.getPropertyValue("text-size-adjust");
    const previousDocumentElementWebkitTextSizeAdjust = documentElement.style.getPropertyValue(
      "-webkit-text-size-adjust",
    );

    const previousBodyOverflow = body.style.overflow;
    const previousBodyWidth = body.style.width;
    const previousBodyHeight = body.style.height;
    const previousBodyMargin = body.style.margin;
    const previousBodyPadding = body.style.padding;
    const previousBodyTextSizeAdjust = body.style.getPropertyValue("text-size-adjust");
    const previousBodyWebkitTextSizeAdjust = body.style.getPropertyValue(
      "-webkit-text-size-adjust",
    );

    const previousRootOverflow = rootContainer?.style.overflow ?? "";
    const previousRootWidth = rootContainer?.style.width ?? "";
    const previousRootHeight = rootContainer?.style.height ?? "";

    documentElement.style.overflow = "hidden";
    documentElement.style.width = "100%";
    documentElement.style.height = "100%";
    documentElement.style.setProperty("text-size-adjust", "100%");
    documentElement.style.setProperty("-webkit-text-size-adjust", "100%");

    body.style.overflow = "hidden";
    body.style.width = "100%";
    body.style.height = "100%";
    body.style.margin = "0";
    body.style.padding = "0";
    body.style.setProperty("text-size-adjust", "100%");
    body.style.setProperty("-webkit-text-size-adjust", "100%");

    if (rootContainer) {
      rootContainer.style.overflow = "hidden";
      rootContainer.style.width = "100%";
      rootContainer.style.height = "100%";
    }

    return () => {
      documentElement.style.overflow = previousDocumentElementOverflow;
      documentElement.style.width = previousDocumentElementWidth;
      documentElement.style.height = previousDocumentElementHeight;
      documentElement.style.setProperty("text-size-adjust", previousDocumentElementTextSizeAdjust);
      documentElement.style.setProperty(
        "-webkit-text-size-adjust",
        previousDocumentElementWebkitTextSizeAdjust,
      );

      body.style.overflow = previousBodyOverflow;
      body.style.width = previousBodyWidth;
      body.style.height = previousBodyHeight;
      body.style.margin = previousBodyMargin;
      body.style.padding = previousBodyPadding;
      body.style.setProperty("text-size-adjust", previousBodyTextSizeAdjust);
      body.style.setProperty("-webkit-text-size-adjust", previousBodyWebkitTextSizeAdjust);

      if (rootContainer) {
        rootContainer.style.overflow = previousRootOverflow;
        rootContainer.style.width = previousRootWidth;
        rootContainer.style.height = previousRootHeight;
      }
    };
  }

  private applyViewportTouchStyles(input: { host: HTMLDivElement }): () => void {
    const viewportElement = input.host.querySelector<HTMLElement>(".xterm-viewport");

    const previousViewportOverscroll = viewportElement?.style.overscrollBehavior ?? "";
    const previousViewportTouchAction = viewportElement?.style.touchAction ?? "";
    const previousViewportOverflowY = viewportElement?.style.overflowY ?? "";
    const previousViewportOverflowX = viewportElement?.style.overflowX ?? "";
    const previousViewportPointerEvents = viewportElement?.style.pointerEvents ?? "";
    const previousViewportWebkitOverflowScrolling =
      viewportElement?.style.getPropertyValue("-webkit-overflow-scrolling") ?? "";
    if (viewportElement) {
      viewportElement.style.overscrollBehavior = "none";
      viewportElement.style.touchAction = "pan-y";
      viewportElement.style.overflowY = "auto";
      viewportElement.style.overflowX = "hidden";
      viewportElement.style.pointerEvents = "auto";
      viewportElement.style.setProperty("-webkit-overflow-scrolling", "touch");
    }

    return () => {
      if (viewportElement) {
        viewportElement.style.overscrollBehavior = previousViewportOverscroll;
        viewportElement.style.touchAction = previousViewportTouchAction;
        viewportElement.style.overflowY = previousViewportOverflowY;
        viewportElement.style.overflowX = previousViewportOverflowX;
        viewportElement.style.pointerEvents = previousViewportPointerEvents;
        viewportElement.style.setProperty(
          "-webkit-overflow-scrolling",
          previousViewportWebkitOverflowScrolling,
        );
      }
    };
  }

  private setupTouchScrollHandlers(input: {
    root: HTMLDivElement;
    host: HTMLDivElement;
    terminal: Terminal;
  }): () => void {
    let touchScrollRemainderPx = 0;
    let longPressTimer: number | null = null;
    let selectionAnchor: { startIndex: number; endIndex: number } | null = null;
    const terminalScreen = input.host.querySelector<HTMLElement>(".xterm-screen");
    let swipeAttempt: LiveTerminalInputAttempt | null = null;
    let deliveringTouchWheel = false;
    const binaryWheel = input.terminal.onBinary((data) => {
      // The legacy report is a byte string. ASCII reports survive the UTF-8 input transport.
      if (deliveringTouchWheel && Array.from(data).every((byte) => byte.charCodeAt(0) < 128)) {
        this.callbacks.onInput?.(data);
      }
    });

    const activeTouch = {
      identifier: -1,
      startX: 0,
      startY: 0,
      lastX: 0,
      lastY: 0,
      mode: null as "vertical" | "horizontal" | "selection" | null,
    };

    const clearLongPressTimer = (): void => {
      if (longPressTimer !== null) {
        window.clearTimeout(longPressTimer);
        longPressTimer = null;
      }
    };

    const dispatchSelectionMouseEvent = (
      type: "mousedown" | "mouseup",
      x: number,
      y: number,
    ): boolean => {
      const terminalElement = input.terminal.element;
      if (!terminalElement) {
        return false;
      }
      const ownerDocument = terminalElement.ownerDocument;
      const MouseEventConstructor = ownerDocument.defaultView?.MouseEvent ?? MouseEvent;
      const forceSelection = input.terminal.modes.mouseTrackingMode !== "none";
      const event = new MouseEventConstructor(type, {
        bubbles: true,
        cancelable: true,
        clientX: x,
        clientY: y,
        button: 0,
        buttons: type === "mousedown" ? 1 : 0,
        detail: type === "mousedown" ? 2 : 0,
        altKey: forceSelection,
        shiftKey: forceSelection,
      });
      (type === "mousedown" ? terminalElement : ownerDocument).dispatchEvent(event);
      return true;
    };

    const getTouchBufferRange = (
      x: number,
      y: number,
    ): { startIndex: number; endIndex: number } | null => {
      const screen = input.host.querySelector<HTMLElement>(".xterm-screen");
      const cell = input.terminal.dimensions?.css.cell;
      if (!screen || !cell || cell.width <= 0 || cell.height <= 0) {
        return null;
      }
      const bounds = screen.getBoundingClientRect();
      const column = Math.max(
        0,
        Math.min(input.terminal.cols - 1, Math.floor((x - bounds.left) / cell.width)),
      );
      const viewportRow = Math.max(
        0,
        Math.min(input.terminal.rows - 1, Math.floor((y - bounds.top) / cell.height)),
      );
      const buffer = input.terminal.buffer.active;
      const absoluteRow = buffer.viewportY + viewportRow;
      const line = buffer.getLine(absoluteRow);
      let startColumn = column;
      let width = line?.getCell(startColumn)?.getWidth() ?? 1;
      while (width === 0 && startColumn > 0) {
        startColumn -= 1;
        width = line?.getCell(startColumn)?.getWidth() ?? 1;
      }
      const rowStartIndex = absoluteRow * input.terminal.cols;
      return {
        startIndex: rowStartIndex + startColumn,
        endIndex: rowStartIndex + Math.min(input.terminal.cols, startColumn + Math.max(1, width)),
      };
    };

    const finishActiveTouch = (): void => {
      clearLongPressTimer();
      selectionAnchor = null;
      touchScrollRemainderPx = 0;
      activeTouch.identifier = -1;
      activeTouch.mode = null;
    };

    const touchStartHandler = (event: TouchEvent) => {
      finishActiveTouch();
      if (event.touches.length !== 1) {
        return;
      }

      const touch = event.touches[0];
      if (!touch) {
        return;
      }

      swipeAttempt = this.callbacks.captureInputAttempt?.() ?? null;
      activeTouch.identifier = touch.identifier;
      activeTouch.startX = touch.clientX;
      activeTouch.startY = touch.clientY;
      activeTouch.lastX = touch.clientX;
      activeTouch.lastY = touch.clientY;
      if (!this.touchSelectionEnabled) {
        return;
      }
      longPressTimer = window.setTimeout(() => {
        longPressTimer = null;
        if (
          !this.touchSelectionEnabled ||
          activeTouch.identifier !== touch.identifier ||
          activeTouch.mode !== null
        ) {
          return;
        }
        const previousMacOptionClickForcesSelection =
          input.terminal.options.macOptionClickForcesSelection;
        input.terminal.options.macOptionClickForcesSelection = true;
        try {
          if (dispatchSelectionMouseEvent("mousedown", touch.clientX, touch.clientY)) {
            dispatchSelectionMouseEvent("mouseup", touch.clientX, touch.clientY);
            const range = input.terminal.getSelectionPosition();
            const touchRange = getTouchBufferRange(touch.clientX, touch.clientY);
            if (range) {
              selectionAnchor = {
                startIndex: range.start.y * input.terminal.cols + range.start.x,
                endIndex: range.end.y * input.terminal.cols + range.end.x,
              };
            } else {
              selectionAnchor = touchRange;
            }
            activeTouch.mode = "selection";
          }
        } finally {
          input.terminal.options.macOptionClickForcesSelection =
            previousMacOptionClickForcesSelection;
        }
      }, TOUCH_SELECTION_LONG_PRESS_MS);
    };

    const scrollVertically = (touch: Touch, deltaY: number): void => {
      const lineHeight =
        (terminalScreen?.getBoundingClientRect().height ?? 0) / input.terminal.rows ||
        DEFAULT_TOUCH_SCROLL_LINE_HEIGHT_PX;
      touchScrollRemainderPx += deltaY;
      const lineDelta = Math.trunc(touchScrollRemainderPx / lineHeight);
      touchScrollRemainderPx -= lineDelta * lineHeight;

      const tracking = input.terminal.modes.mouseTrackingMode;
      if (tracking === "none" || input.terminal.buffer.active.type !== "alternate") {
        if (lineDelta) input.terminal.scrollLines(-lineDelta);
      } else if (tracking !== "x10" && terminalScreen && swipeAttempt?.isCurrent()) {
        // Let xterm encode the wheel in the program's active tracking/encoding mode.
        deliveringTouchWheel = true;
        try {
          for (let line = 0; line < Math.abs(lineDelta); line += 1) {
            terminalScreen.dispatchEvent(
              new WheelEvent("wheel", {
                bubbles: true,
                cancelable: true,
                clientX: touch.clientX,
                clientY: touch.clientY,
                deltaY: -Math.sign(lineDelta),
                deltaMode: WheelEvent.DOM_DELTA_LINE,
              }),
            );
          }
        } finally {
          deliveringTouchWheel = false;
        }
      }
    };

    const touchMoveHandler = (event: TouchEvent) => {
      if (event.touches.length !== 1) {
        return;
      }

      const touch = Array.from(event.touches).find(
        (candidate) => candidate.identifier === activeTouch.identifier,
      );
      if (!touch) {
        return;
      }

      // xterm also handles touch moves at document level. One handler owns this gesture.
      event.stopPropagation();
      if (activeTouch.mode === "selection") {
        activeTouch.lastX = touch.clientX;
        activeTouch.lastY = touch.clientY;
        const touchRange = getTouchBufferRange(touch.clientX, touch.clientY);
        if (selectionAnchor && touchRange) {
          const startIndex = Math.min(selectionAnchor.startIndex, touchRange.startIndex);
          const endIndex = Math.max(selectionAnchor.endIndex, touchRange.endIndex);
          input.terminal.select(
            startIndex % input.terminal.cols,
            Math.floor(startIndex / input.terminal.cols),
            endIndex - startIndex,
          );
        }
        event.preventDefault();
        return;
      }

      const totalDeltaX = touch.clientX - activeTouch.startX;
      const totalDeltaY = touch.clientY - activeTouch.startY;
      if (activeTouch.mode === null) {
        const absX = Math.abs(totalDeltaX);
        const absY = Math.abs(totalDeltaY);
        if (absX > 8 || absY > 8) {
          clearLongPressTimer();
          activeTouch.mode = absY >= absX ? "vertical" : "horizontal";
        }
      }

      const deltaY = touch.clientY - activeTouch.lastY;
      activeTouch.lastX = touch.clientX;
      activeTouch.lastY = touch.clientY;

      if (activeTouch.mode !== "vertical") {
        return;
      }

      scrollVertically(touch, deltaY);
      event.preventDefault();
    };

    const touchEndHandler = (event: TouchEvent) => {
      const activeTouchEnded = Array.from(event.changedTouches).some(
        (touch) => touch.identifier === activeTouch.identifier,
      );
      if (activeTouchEnded || event.touches.length === 0) {
        const handled = activeTouch.mode === "selection" || activeTouch.mode === "vertical";
        swipeAttempt = null;
        finishActiveTouch();
        if (handled) {
          event.preventDefault();
        }
      }
    };

    const touchCancelHandler = () => {
      swipeAttempt = null;
      finishActiveTouch();
    };

    input.root.addEventListener("touchstart", touchStartHandler, { passive: true });
    input.root.addEventListener("touchmove", touchMoveHandler, { passive: false });
    input.root.addEventListener("touchend", touchEndHandler, { passive: false });
    input.root.addEventListener("touchcancel", touchCancelHandler, { passive: true });

    return () => {
      finishActiveTouch();
      binaryWheel.dispose();
      input.root.removeEventListener("touchstart", touchStartHandler);
      input.root.removeEventListener("touchmove", touchMoveHandler);
      input.root.removeEventListener("touchend", touchEndHandler);
      input.root.removeEventListener("touchcancel", touchCancelHandler);
    };
  }
}
