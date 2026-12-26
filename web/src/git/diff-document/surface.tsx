// Port of archive/expo-app:packages/app/src/git/diff-document/surface.web.tsx: unchanged but for `@/` imports
// and the context-menu trigger's layout (a flex column, as the React Native View was).
// Converted from the Expo file by archive/expo-app:web/scripts/port/diff-document.py; edit it directly.
import {
  type CSSProperties,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useIsCompactFormFactor } from "@/constants/layout";
import { CompactNavigation } from "./compact-navigation";
import { useToast } from "@/contexts/toast-context";
import { InlineReviewAddButton, InlineReviewThread } from "@/review/surface";
import * as Clipboard from "@/platform/clipboard";
import type { ReviewableDiffTarget } from "@/git/diff-layout";
import { deviceCanvasPixels, fillCanvas, opaqueContext } from "@/git/diff-document/device-canvas";
import { DocumentFileHeader } from "@/git/diff-document/document-file-header";
import {
  diffInteractionWindowTop,
  diffMaterializationWindow,
  resolveVisibleFileSections,
} from "@/git/diff-document/header-layout";
import {
  hitTestDiffDocument,
  selectAllSource,
  selectCellSource,
  selectedSourceText,
} from "@/git/diff-document/hit-testing";
import { retainHorizontalOffsetMapForPaths } from "@/git/diff-document/horizontal-offsets";
import { HorizontalScroll } from "@/git/diff-document/horizontal-scroll";
import {
  buildDiffDocumentModel,
  fileAtDocumentOffset,
  FILE_HEADER_HEIGHT,
  resolveRelayoutScrollTop,
} from "@/git/diff-document/model";
import { paintWebFileHeader, paintWebViewport } from "@/git/diff-document/paint";
import { hasPointerDragStarted } from "@/git/diff-document/pointer-gesture";
import { createMeasuredAdvances } from "@/git/diff-document/text-measurement";
import { retainDiffViewport } from "@/git/diff-document/viewport";
import type {
  DiffHit,
  DiffFileSection,
  DiffSelection,
  DiffSurfaceProps,
  DiffTypography,
  TextMeasurer,
} from "@/git/diff-document/types";
import { useDiffDocumentWorkspaceCache } from "@/git/diff-document/workspace-cache";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
} from "@/ui/context-menu";
import { ContextMenuTrigger } from "@/widgets/context-menu";
import { keepFocusElsewhere } from "@/platform/menu-focus";

const DEFAULT_MONO_STACK = "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace";
const RESIZE_SETTLE_DELAY_MS = 120;

interface StickyHeaderCanvasSlot {
  section: HTMLDivElement | null;
  canvas: HTMLCanvasElement | null;
  file: DiffFileSection | null;
  active: boolean;
  width: number;
  ratio: number;
  palette: DiffSurfaceProps["palette"] | null;
  typography: DiffSurfaceProps["headerTypography"] | null;
}

function emptyStickyHeaderCanvasSlot(): StickyHeaderCanvasSlot {
  return {
    section: null,
    canvas: null,
    file: null,
    active: false,
    width: 0,
    ratio: 0,
    palette: null,
    typography: null,
  };
}

export function DiffSurface(props: DiffSurfaceProps) {
  const { t } = useTranslation();
  const toast = useToast();
  const compact = useIsCompactFormFactor() && props.mode.kind === "working";
  const [currentFile, setCurrentFile] = useState(0);
  const workspaceCache = useDiffDocumentWorkspaceCache();
  const rootRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const canvasClipRef = useRef<HTMLDivElement>(null);
  const stickyHeaderSlotsRef = useRef<[StickyHeaderCanvasSlot, StickyHeaderCanvasSlot]>([
    emptyStickyHeaderCanvasSlot(),
    emptyStickyHeaderCanvasSlot(),
  ]);
  const canvasScratchRef = useRef<HTMLCanvasElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const modelRef = useRef<ReturnType<typeof buildDiffDocumentModel> | null>(null);
  const previousModelRef = useRef<ReturnType<typeof buildDiffDocumentModel> | null>(null);
  const consumedFocusRef = useRef<string | null>(null);
  const scrollTopRef = useRef(0);
  const horizontalOffsetsRef = useRef(new Map<string, number>());
  const selectionRef = useRef<DiffSelection | null>(null);
  const dragRef = useRef<{
    anchor: DiffSelection["anchor"];
    startX: number;
    startY: number;
    moved: boolean;
    dismissSelectionOnClick: boolean;
  } | null>(null);
  const frameRef = useRef<number | null>(null);
  const activeHeaderPathRef = useRef<string | null>(null);
  const resizeSettleTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const resizeReleaseFrameRef = useRef<number | null>(null);
  const resizePointerActiveRef = useRef(false);
  const pendingViewportRef = useRef({ width: 0, height: 0 });
  const forcePaintRef = useRef(true);
  const canvasWindowRef = useRef({ top: 0, height: 0 });
  const [viewport, setViewport] = useState({ width: 0, height: 0 });
  const [fileWindowTop, setFileWindowTop] = useState(0);
  const [interactionFiles, setInteractionFiles] = useState<
    ReturnType<typeof buildDiffDocumentModel>["files"]
  >([]);
  const [hasSelection, setHasSelection] = useState(false);
  const [contextHit, setContextHit] = useState<Extract<DiffHit, { kind: "cell" }> | null>(null);
  const [hoveredAffordance, setHoveredAffordance] = useState<{
    hit: Extract<DiffHit, { kind: "cell" }>;
    left: number;
    top: number;
  } | null>(null);
  const hasHoveredAffordanceRef = useRef(false);
  const family = props.displayPreferences.monoFontFamily.trim() || DEFAULT_MONO_STACK;
  useLayoutEffect(() => {
    const stats = (window as typeof window & { __BYSPACE_DIFF_REACT_STATS__?: { commits: number } })
      .__BYSPACE_DIFF_REACT_STATS__;
    if (stats) stats.commits += 1;
  });
  const desiredTypography = useMemo<DiffTypography>(
    () => ({
      family,
      size: props.displayPreferences.codeFontSize,
      lineHeight: Math.round(props.displayPreferences.codeFontSize * 1.5),
    }),
    [family, props.displayPreferences.codeFontSize],
  );
  const typographyResource = useMemo(
    () =>
      workspaceCache.typography({
        typography: desiredTypography,
        load: async () => {
          await Promise.all([
            document.fonts.load(`400 ${desiredTypography.size}px ${desiredTypography.family}`),
            document.fonts.load(`600 ${desiredTypography.size}px ${desiredTypography.family}`),
            document.fonts.load(
              `400 ${props.headerTypography.size}px ${props.headerTypography.family}`,
            ),
            document.fonts.load(
              `400 ${props.headerTypography.statSize}px ${props.headerTypography.family}`,
            ),
          ]);
          await document.fonts.ready;
        },
        createMeasurer: () => createWebTextMeasurer(desiredTypography),
      }),
    [desiredTypography, props.headerTypography, workspaceCache],
  );
  const [readyTypographyResource, setReadyTypographyResource] = useState<ReturnType<
    typeof workspaceCache.typography
  > | null>(() => (typographyResource.isReady() ? typographyResource : null));
  const loadedTypography =
    readyTypographyResource === typographyResource ? typographyResource.typography : null;
  const measurement =
    readyTypographyResource === typographyResource ? typographyResource.measureText : null;
  const reviewActions = props.mode.kind === "working" ? props.mode.reviewActions : undefined;
  const model = useMemo(() => {
    if (!loadedTypography || !measurement) {
      return emptyDiffDocumentModel({
        layout: props.displayPreferences.layout,
        wrapLines: props.displayPreferences.wrapLines,
        viewportWidth: viewport.width,
        lineHeight: desiredTypography.lineHeight,
      });
    }
    const next = workspaceCache.buildModel({
      files: props.files,
      collapsedFilePaths: props.collapsedFilePaths,
      layout: props.displayPreferences.layout,
      wrapLines: props.displayPreferences.wrapLines,
      viewportWidth: viewport.width,
      typography: loadedTypography,
      measureText: measurement,
      palette: props.palette,
      reviewActions,
      labels: {
        binary: t("workspace.git.diff.binaryFile"),
        tooLarge: t("workspace.git.diff.tooLarge"),
      },
      materializationWindow: diffMaterializationWindow(fileWindowTop, viewport.height),
    });
    return next;
  }, [
    fileWindowTop,
    measurement,
    props.collapsedFilePaths,
    props.displayPreferences.layout,
    props.displayPreferences.wrapLines,
    props.files,
    props.palette,
    reviewActions,
    t,
    desiredTypography.lineHeight,
    loadedTypography,
    viewport.width,
    viewport.height,
    workspaceCache,
  ]);
  modelRef.current = model;

  const paintStickyHeaderPool = useCallback(
    (currentModel: ReturnType<typeof buildDiffDocumentModel>, scrollTop: number) => {
      const stickyFile = resolveVisibleFileSections({
        files: currentModel.files,
        scrollTop,
        viewportHeight: Math.max(1, viewport.height),
        overscan: 0,
      }).sticky?.file;
      const pooledFiles = stickyFile
        ? [stickyFile, currentModel.files[stickyFile.fileIndex + 1]].filter(
            (file): file is DiffFileSection => file !== undefined,
          )
        : [];
      const ratio = window.devicePixelRatio || 1;

      for (const [slotIndex, slot] of stickyHeaderSlotsRef.current.entries()) {
        const file = pooledFiles.find((candidate) => candidate.fileIndex % 2 === slotIndex) ?? null;
        const { section, canvas } = slot;
        if (!section || !canvas) continue;
        if (!file) {
          section.style.display = "none";
          slot.file = null;
          continue;
        }

        section.style.display = "block";
        section.style.top = `${file.top}px`;
        section.style.height = `${file.bottom - file.top}px`;
        section.dataset.diffStickyHeaderPath = file.path;
        const active = activeHeaderPathRef.current === file.path;
        const canReusePaint =
          slot.file === file &&
          slot.active === active &&
          slot.width === viewport.width &&
          slot.ratio === ratio &&
          slot.palette === props.palette &&
          slot.typography === props.headerTypography;
        if (canReusePaint) continue;

        // Sized so the browser shows the bitmap 1:1 (device-canvas.web.ts); the slot clips it to
        // the header's height and the content clips its width.
        const pixelWidth = deviceCanvasPixels(viewport.width, ratio);
        const pixelHeight = deviceCanvasPixels(FILE_HEADER_HEIGHT, ratio);
        if (canvas.width !== pixelWidth) canvas.width = pixelWidth;
        if (canvas.height !== pixelHeight) canvas.height = pixelHeight;
        canvas.style.width = `${pixelWidth / ratio}px`;
        canvas.style.height = `${pixelHeight / ratio}px`;
        const context = opaqueContext(canvas);
        if (!context) continue;
        fillCanvas(
          context,
          active ? props.palette.headerActiveSurface : props.palette.headerSurface,
        );
        context.setTransform(ratio, 0, 0, ratio, 0, 0);
        paintWebFileHeader({
          context,
          file,
          palette: props.palette,
          typography: props.headerTypography,
          viewportWidth: viewport.width,
          y: 0,
          activePath: activeHeaderPathRef.current,
          devicePixelRatio: ratio,
        });
        slot.file = file;
        slot.active = active;
        slot.width = viewport.width;
        slot.ratio = ratio;
        slot.palette = props.palette;
        slot.typography = props.headerTypography;
      }
    },
    [props.headerTypography, props.palette, viewport.height, viewport.width],
  );

  const paint = useCallback(() => {
    frameRef.current = null;
    const canvas = canvasRef.current;
    const currentModel = modelRef.current;
    if (!canvas || !currentModel || currentModel.viewportWidth <= 0 || viewport.height <= 0) return;
    const ratio = window.devicePixelRatio || 1;
    const desiredHeight = Math.min(
      Math.max(currentModel.height, viewport.height),
      viewport.height * 3,
    );
    const currentWindow = canvasWindowRef.current;
    const viewportTop = scrollTopRef.current;
    const viewportBottom = viewportTop + viewport.height;
    const safeInset = viewport.height / 2;
    const mustRecenter =
      currentWindow.height !== desiredHeight ||
      viewportTop < currentWindow.top + safeInset ||
      viewportBottom > currentWindow.top + currentWindow.height - safeInset;
    if (!forcePaintRef.current && !mustRecenter) return;
    const forceFullPaint = forcePaintRef.current;
    forcePaintRef.current = false;
    const canvasHeight = desiredHeight;
    const requestedCanvasTop = mustRecenter
      ? Math.min(
          Math.max(0, viewportTop - viewport.height),
          Math.max(0, currentModel.height - canvasHeight),
        )
      : currentWindow.top;
    const canvasTop = Math.round(requestedCanvasTop * ratio) / ratio;
    canvasWindowRef.current = { top: canvasTop, height: canvasHeight };
    // The bitmap is sized so the browser shows it 1:1 (device-canvas.web.ts), which can make it a
    // few px larger than the window; the clip keeps the window's exact box, so the layout around
    // the canvas does not move. The window's top is snapped to device pixels, so the bands
    // repainted after a shift start on pixel rows.
    const pixelWidth = deviceCanvasPixels(currentModel.viewportWidth, ratio);
    const pixelHeight = deviceCanvasPixels(canvasHeight, ratio);
    const resized = canvas.width !== pixelWidth || canvas.height !== pixelHeight;
    if (canvas.width !== pixelWidth) canvas.width = pixelWidth;
    if (canvas.height !== pixelHeight) canvas.height = pixelHeight;
    canvas.style.width = `${pixelWidth / ratio}px`;
    canvas.style.height = `${pixelHeight / ratio}px`;
    placeCanvasWindow(canvasClipRef.current, canvasTop, currentModel.viewportWidth, canvasHeight);
    const context = opaqueContext(canvas);
    if (!context) return;
    if (!measurement || !loadedTypography) {
      // An opaque canvas is black until painted; show the surface until the fonts load.
      fillCanvas(context, props.palette.surface);
      return;
    }
    const { paintTop, paintHeight } = shiftCanvasPixels({
      canvas,
      scratch:
        canvasScratchRef.current ?? (canvasScratchRef.current = document.createElement("canvas")),
      context,
      currentTop: currentWindow.top,
      nextTop: canvasTop,
      canvasHeight,
      pixelWidth,
      pixelHeight,
      ratio,
      canReuse: !forceFullPaint && !resized && currentWindow.height === canvasHeight,
    });
    paintWebViewport({
      context,
      model: currentModel,
      palette: props.palette,
      typography: loadedTypography,
      headerTypography: props.headerTypography,
      measureText: measurement,
      scrollTop: canvasTop,
      viewportWidth: currentModel.viewportWidth,
      viewportHeight: canvasHeight,
      horizontalOffsets: horizontalOffsetsRef.current,
      selection: selectionRef.current,
      activeHeaderPath: activeHeaderPathRef.current,
      devicePixelRatio: ratio,
      canvasWidth: pixelWidth / ratio,
      paintTop,
      paintHeight,
    });
  }, [loadedTypography, measurement, props.headerTypography, props.palette, viewport.height]);
  const schedulePaint = useCallback(
    (force = true) => {
      if (force) forcePaintRef.current = true;
      if (frameRef.current === null) frameRef.current = requestAnimationFrame(paint);
    },
    [paint],
  );
  useLayoutEffect(() => {
    const root = rootRef.current;
    if (!root) return;
    const commitPendingViewport = () =>
      setViewport((current) => retainDiffViewport(current, pendingViewportRef.current));
    const clearResizeSettleTimer = () => {
      if (resizeSettleTimerRef.current === null) return;
      clearTimeout(resizeSettleTimerRef.current);
      resizeSettleTimerRef.current = null;
    };
    const handlePointerDown = () => {
      resizePointerActiveRef.current = true;
      clearResizeSettleTimer();
    };
    const handlePointerEnd = () => {
      if (!resizePointerActiveRef.current) return;
      resizePointerActiveRef.current = false;
      if (resizeReleaseFrameRef.current !== null) {
        cancelAnimationFrame(resizeReleaseFrameRef.current);
      }
      resizeReleaseFrameRef.current = requestAnimationFrame(() => {
        resizeReleaseFrameRef.current = null;
        commitPendingViewport();
      });
    };
    const observer = new ResizeObserver(([entry]) => {
      if (!entry) return;
      const nextViewport = { width: entry.contentRect.width, height: entry.contentRect.height };
      pendingViewportRef.current = nextViewport;
      if (resizePointerActiveRef.current) return;
      setViewport((currentViewport) =>
        currentViewport.width > 0 && currentViewport.height > 0
          ? currentViewport
          : retainDiffViewport(currentViewport, nextViewport),
      );
      clearResizeSettleTimer();
      resizeSettleTimerRef.current = setTimeout(() => {
        resizeSettleTimerRef.current = null;
        commitPendingViewport();
      }, RESIZE_SETTLE_DELAY_MS);
    });
    observer.observe(root);
    window.addEventListener("pointerdown", handlePointerDown, { capture: true });
    window.addEventListener("pointerup", handlePointerEnd, { capture: true });
    window.addEventListener("pointercancel", handlePointerEnd, { capture: true });
    return () => {
      observer.disconnect();
      clearResizeSettleTimer();
      if (resizeReleaseFrameRef.current !== null)
        cancelAnimationFrame(resizeReleaseFrameRef.current);
      window.removeEventListener("pointerdown", handlePointerDown, { capture: true });
      window.removeEventListener("pointerup", handlePointerEnd, { capture: true });
      window.removeEventListener("pointercancel", handlePointerEnd, { capture: true });
    };
  }, []);
  useEffect(() => {
    let cancelled = false;
    if (typographyResource.isReady()) {
      setReadyTypographyResource(typographyResource);
      return;
    }
    setReadyTypographyResource(null);
    void typographyResource.load().then(() => {
      if (!cancelled) setReadyTypographyResource(typographyResource);
      return undefined;
    });
    return () => {
      cancelled = true;
    };
  }, [typographyResource]);
  useLayoutEffect(() => {
    const previous = previousModelRef.current;
    const scroll = scrollRef.current;
    if (previous && scroll && previous !== model) {
      const nextScrollTop = resolveRelayoutScrollTop(previous, model, scroll.scrollTop);
      scrollTopRef.current = nextScrollTop;
      scroll.scrollTop = nextScrollTop;
    }
    previousModelRef.current = model;
  }, [model]);
  useLayoutEffect(() => {
    horizontalOffsetsRef.current = retainHorizontalOffsetMapForPaths(
      horizontalOffsetsRef.current,
      props.files.map((file) => file.path),
    );
  }, [props.files]);
  const updateInteractionFiles = useCallback(
    (scrollTop: number) => {
      if (compact) {
        const file = fileAtDocumentOffset(model.files, Math.max(0, Math.round(scrollTop)));
        setCurrentFile(file?.fileIndex ?? Math.max(0, model.files.length - 1));
      }
      const windowTop = diffInteractionWindowTop(scrollTop, viewport.height);
      setFileWindowTop((current) => (current === windowTop ? current : windowTop));
      const next = resolveVisibleFileSections({
        files: model.files,
        scrollTop: windowTop,
        viewportHeight: viewport.height,
        overscan: viewport.height * 2,
      }).files;
      setInteractionFiles((current) =>
        current.length === next.length && current[0] === next[0] && current.at(-1) === next.at(-1)
          ? current
          : next,
      );
    },
    [compact, model.files, viewport.height],
  );
  useLayoutEffect(() => {
    schedulePaint();
    paintStickyHeaderPool(model, scrollTopRef.current);
    updateInteractionFiles(scrollTopRef.current);
  }, [model, paintStickyHeaderPool, schedulePaint, updateInteractionFiles]);
  useEffect(
    () => () => {
      if (frameRef.current !== null) cancelAnimationFrame(frameRef.current);
      // Fast Refresh preserves refs while rerunning effects. Release ownership of the canceled
      // request so the refreshed renderer can schedule its first paint.
      frameRef.current = null;
    },
    [],
  );
  const mode = props.mode;
  const collapsedFilePaths = props.collapsedFilePaths;
  const onToggleFile = props.onToggleFile;
  useEffect(() => {
    if (mode.kind !== "working") return;
    const focusPath = mode.focusPath;
    if (!focusPath) return;
    const requestKey = `${mode.focusRequestId ?? "initial"}:${focusPath}`;
    if (consumedFocusRef.current === requestKey) return;
    if (collapsedFilePaths.has(focusPath)) onToggleFile(focusPath);
    const file = model.files.find((entry) => entry.path === focusPath);
    if (file && scrollRef.current) {
      scrollRef.current.scrollTop = file.top;
      consumedFocusRef.current = requestKey;
    }
  }, [collapsedFilePaths, mode, model.files, onToggleFile]);

  const handleVerticalScroll = useCallback(
    (scrollElement: HTMLDivElement) => {
      const scrollTop = scrollElement.scrollTop;
      scrollTopRef.current = scrollTop;
      const clearedActiveHeader = activeHeaderPathRef.current !== null;
      if (clearedActiveHeader) {
        activeHeaderPathRef.current = null;
        schedulePaint();
      }
      updateInteractionFiles(scrollTop);
      if (hasHoveredAffordanceRef.current) {
        hasHoveredAffordanceRef.current = false;
        setHoveredAffordance(null);
      }
      const currentModel = modelRef.current;
      if (currentModel) paintStickyHeaderPool(currentModel, scrollTop);
      const currentWindow = canvasWindowRef.current;
      if (!currentModel || currentWindow.height === 0) {
        schedulePaint(false);
        return;
      }
      const viewportBottom = scrollTop + viewport.height;
      const safeInset = viewport.height / 2;
      const crossedSafeInset =
        scrollTop < currentWindow.top + safeInset ||
        viewportBottom > currentWindow.top + currentWindow.height - safeInset;
      if (!crossedSafeInset) return;
      const requestedTop = Math.min(
        Math.max(0, scrollTop - viewport.height),
        Math.max(0, currentModel.height - currentWindow.height),
      );
      const ratio = window.devicePixelRatio || 1;
      const nextTop = Math.round(requestedTop * ratio) / ratio;
      if (nextTop !== currentWindow.top) schedulePaint(false);
    },
    [paintStickyHeaderPool, schedulePaint, updateInteractionFiles, viewport.height],
  );
  useEffect(() => {
    const scroll = scrollRef.current;
    if (!scroll) return;
    const onScroll = () => handleVerticalScroll(scroll);
    scroll.addEventListener("scroll", onScroll, { passive: true });
    return () => scroll.removeEventListener("scroll", onScroll);
  }, [handleVerticalScroll]);
  const handleHorizontalScroll = useCallback(
    (path: string, offset: number) => {
      horizontalOffsetsRef.current.set(path, offset);
      schedulePaint();
    },
    [schedulePaint],
  );
  const pointHitAt = useCallback((clientX: number, clientY: number) => {
    const currentModel = modelRef.current;
    const root = rootRef.current;
    if (!currentModel || !root) return null;
    const bounds = root.getBoundingClientRect();
    const x = clientX - bounds.left;
    const documentY = clientY - bounds.top + scrollTopRef.current;
    const file = currentModel.files.find(
      (entry) => entry.top <= documentY && documentY < entry.bottom,
    );
    return hitTestDiffDocument({
      model: currentModel,
      x,
      documentY,
      horizontalOffset: file ? (horizontalOffsetsRef.current.get(file.path) ?? 0) : 0,
    });
  }, []);
  const pointHit = useCallback(
    (event: React.PointerEvent<HTMLDivElement>) => pointHitAt(event.clientX, event.clientY),
    [pointHitAt],
  );
  // setSelection keeps one identity: the reset effect below re-runs when it changes, and
  // schedulePaint changes whenever the fonts finish loading or the viewport resizes. Through
  // schedulePaint, either cleared a finished selection a moment after the drag.
  const schedulePaintRef = useRef(schedulePaint);
  useLayoutEffect(() => {
    schedulePaintRef.current = schedulePaint;
  }, [schedulePaint]);
  const setSelection = useCallback((selection: DiffSelection | null) => {
    selectionRef.current = selection;
    const currentModel = modelRef.current;
    setHasSelection(
      Boolean(selection && currentModel && selectedSourceText(currentModel, selection).length > 0),
    );
    schedulePaintRef.current();
  }, []);
  useEffect(() => {
    // Never abort a gesture that is still underway.
    //
    // The deps include `props.files`, whose identity changes on ordinary re-renders. A selection
    // made by pointerDown is committed to state immediately, so a re-render landing between
    // pointerDown and pointerUp used to clear dragRef and the selection behind the user's hand: the
    // drag continued, the copy that followed produced nothing, and whether it happened at all
    // depended on how busy the parent was. A committed selection still resets here, which is the
    // point of the effect — content that changed underneath an old selection has to be re-selected.
    if (dragRef.current) return;
    setSelection(null);
  }, [props.collapsedFilePaths, props.displayPreferences.layout, props.files, setSelection]);
  const pointerDown = useCallback(
    (event: React.PointerEvent<HTMLDivElement>) => {
      if (event.button !== 0) return;
      const target = event.target;
      if (
        target instanceof Element &&
        target.closest(
          '[data-diff-header="true"], [data-diff-review="true"], [role="menuitem"], button, input, textarea',
        )
      )
        return;
      const dismissSelectionOnClick = selectionRef.current !== null;
      if (dismissSelectionOnClick) {
        setSelection(null);
      }
      const hit = pointHit(event);
      if (hit?.kind !== "cell") return;
      dragRef.current = {
        anchor: hit.position,
        startX: event.clientX,
        startY: event.clientY,
        moved: false,
        dismissSelectionOnClick,
      };
      setSelection({ anchor: hit.position, focus: hit.position });
      // A touch tap opens an editor on pointerup. Its synthetic mousedown would
      // focus the scroll surface again, immediately dismissing the keyboard.
      if (event.pointerType === "touch") event.preventDefault();
      else event.currentTarget.focus();
      event.currentTarget.setPointerCapture(event.pointerId);
    },
    [pointHit, setSelection],
  );
  const updateActiveHeader = useCallback(
    (target: EventTarget | null) => {
      const header =
        target instanceof Element ? target.closest<HTMLElement>("[data-diff-header]") : null;
      const activeHeaderPath = header?.dataset.diffHeaderPath ?? null;
      if (activeHeaderPathRef.current === activeHeaderPath) return;
      activeHeaderPathRef.current = activeHeaderPath;
      const currentModel = modelRef.current;
      if (currentModel) paintStickyHeaderPool(currentModel, scrollTopRef.current);
      schedulePaint();
    },
    [paintStickyHeaderPool, schedulePaint],
  );
  const pointerMove = useCallback(
    (event: React.PointerEvent<HTMLDivElement>) => {
      updateActiveHeader(event.target);
      const drag = dragRef.current;
      if (drag) {
        drag.moved = hasPointerDragStarted({
          startX: drag.startX,
          startY: drag.startY,
          x: event.clientX,
          y: event.clientY,
          alreadyDragging: drag.moved,
        });
      }
      const hit = pointHit(event);
      if (hit?.kind === "cell") {
        const row = modelRef.current?.rows[hit.position.rowIndex];
        const file = modelRef.current?.files[hit.position.fileIndex];
        const sideIndex =
          row?.kind === "line" && row.cells.length === 2 && hit.position.side === "new" ? 1 : 0;
        if (row && file) {
          const columnWidth = viewport.width / (row.kind === "line" ? row.cells.length : 1);
          const gutterBorder = sideIndex * columnWidth + file.gutterWidth;
          const rootBounds = rootRef.current?.getBoundingClientRect();
          const pointerX = rootBounds ? event.clientX - rootBounds.left : Number.NaN;
          if (hit.target && Number.isFinite(pointerX)) {
            hasHoveredAffordanceRef.current = true;
            setHoveredAffordance({
              hit,
              left: gutterBorder - 12,
              top: row.top - scrollTopRef.current + (modelRef.current!.lineHeight - 22) / 2,
            });
          } else {
            hasHoveredAffordanceRef.current = false;
            setHoveredAffordance(null);
          }
        }
      } else {
        hasHoveredAffordanceRef.current = false;
        setHoveredAffordance(null);
      }
      if (!drag || hit?.kind !== "cell") return;
      setSelection({ anchor: drag.anchor, focus: hit.position });
    },
    [pointHit, setSelection, updateActiveHeader, viewport.width],
  );
  const pointerUp = useCallback(
    (event: React.PointerEvent<HTMLDivElement>) => {
      const drag = dragRef.current;
      const hit = pointHit(event);
      dragRef.current = null;
      if (event.currentTarget.hasPointerCapture(event.pointerId)) {
        event.currentTarget.releasePointerCapture(event.pointerId);
      }
      const moved = drag
        ? hasPointerDragStarted({
            startX: drag.startX,
            startY: drag.startY,
            x: event.clientX,
            y: event.clientY,
            alreadyDragging: drag.moved,
          })
        : false;
      if (event.pointerType === "touch" && drag) setSelection(null);
      if (drag && !moved && drag.dismissSelectionOnClick) {
        setSelection(null);
        return;
      }
      if (
        event.pointerType === "touch" &&
        drag &&
        !moved &&
        hit?.kind === "cell" &&
        hit.target &&
        reviewActions &&
        !reviewActions.editor
      ) {
        reviewActions.onStartComment(hit.target);
      }
    },
    [pointHit, reviewActions, setSelection],
  );
  const cancelPointer = useCallback(
    (event: React.PointerEvent<HTMLDivElement>) => {
      if (event.pointerType === "touch" && dragRef.current) setSelection(null);
      dragRef.current = null;
    },
    [setSelection],
  );
  const pointerLeave = useCallback(() => updateActiveHeader(null), [updateActiveHeader]);
  const copy = useCallback(
    (event: React.ClipboardEvent<HTMLDivElement>) => {
      if (!selectionRef.current) return;
      event.clipboardData.setData("text/plain", selectedSourceText(model, selectionRef.current));
      event.preventDefault();
    },
    [model],
  );
  const prepareContextMenu = useCallback(
    (event: React.MouseEvent<HTMLDivElement>) => {
      const hit = pointHitAt(event.clientX, event.clientY);
      setContextHit(hit?.kind === "cell" ? hit : null);
    },
    [pointHitAt],
  );
  const writeSourceText = useCallback(
    (text: string) => {
      void Clipboard.writeText(text).then((copied) =>
        copied
          ? toast.copied(t("common.states.copied"))
          : toast.error(t("common.errors.unableToCopy")),
      );
    },
    [t, toast],
  );
  const copySelectedSource = useCallback(() => {
    const currentModel = modelRef.current;
    const selection = selectionRef.current;
    if (currentModel && selection) writeSourceText(selectedSourceText(currentModel, selection));
  }, [writeSourceText]);
  const copyContextLine = useCallback(() => {
    const currentModel = modelRef.current;
    if (!currentModel || !contextHit) return;
    const selection = selectCellSource(currentModel, contextHit.position);
    writeSourceText(selectedSourceText(currentModel, selection));
  }, [contextHit, writeSourceText]);
  const selectAll = useCallback(() => {
    const currentModel = modelRef.current;
    if (currentModel) {
      setSelection(
        selectAllSource(currentModel, contextHit?.position ?? selectionRef.current?.focus),
      );
    }
  }, [contextHit?.position, setSelection]);
  const keyDown = useCallback(
    (event: React.KeyboardEvent<HTMLDivElement>) => {
      const target = event.target;
      if (
        target instanceof Element &&
        target.closest('input, textarea, [contenteditable="true"]')
      ) {
        return;
      }
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "a") {
        event.preventDefault();
        selectAll();
        return;
      }
      if (event.key === "Escape" && selectionRef.current) {
        event.preventDefault();
        setSelection(null);
      }
    },
    [selectAll, setSelection],
  );
  const rootStyle = useMemo<React.CSSProperties>(
    () => ({ ...ROOT_STYLE, background: props.palette.surface }),
    [props.palette.surface],
  );
  // Even a short final file needs enough scroll range to reach the sticky header.
  const lastTop = compact ? (model.files.at(-1)?.top ?? 0) : 0;
  const jumpToFile = useCallback(
    (file: DiffFileSection) => {
      if (file.isCollapsed) onToggleFile(file.path);
      if (scrollRef.current) scrollRef.current.scrollTop = file.top;
    },
    [onToggleFile],
  );
  const contentStyle = useMemo<React.CSSProperties>(
    () => ({ ...CONTENT_STYLE, height: Math.max(model.height, lastTop + viewport.height) }),
    [model.height, lastTop, viewport.height],
  );
  const affordanceStyle = useMemo<CSSProperties>(
    () => ({
      ...AFFORDANCE_STYLE,
      left: hoveredAffordance?.left ?? 0,
      top: hoveredAffordance?.top ?? 0,
    }),
    [hoveredAffordance?.left, hoveredAffordance?.top],
  );
  const addHoveredComment = useCallback(() => {
    const target = hoveredAffordance?.hit.target;
    if (target) reviewActions?.onStartComment(target);
  }, [hoveredAffordance?.hit.target, reviewActions]);
  const canvasStyle = useMemo<React.CSSProperties>(
    () => ({
      ...CANVAS_STYLE,
      fontFamily: (loadedTypography ?? desiredTypography).family,
      fontSize: (loadedTypography ?? desiredTypography).size,
    }),
    [desiredTypography, loadedTypography],
  );

  const surface = (
    <div data-testid="git-diff-canvas-root" ref={rootRef} style={rootStyle}>
      <div
        ref={scrollRef}
        data-testid="git-diff-scroll"
        tabIndex={0}
        onPointerDown={pointerDown}
        onPointerMove={pointerMove}
        onPointerUp={pointerUp}
        onPointerCancel={cancelPointer}
        onLostPointerCapture={cancelPointer}
        onPointerLeave={pointerLeave}
        onContextMenu={prepareContextMenu}
        onCopy={copy}
        onKeyDown={keyDown}
        style={SCROLL_STYLE}
      >
        <div style={contentStyle} onMouseDown={preventDocumentMouseSelection}>
          <div ref={canvasClipRef} style={CANVAS_CLIP_STYLE}>
            <canvas ref={canvasRef} data-testid="git-diff-canvas" style={canvasStyle} />
          </div>
          <StickyHeaderCanvasSlotView slotsRef={stickyHeaderSlotsRef} slotIndex={0} />
          <StickyHeaderCanvasSlotView slotsRef={stickyHeaderSlotsRef} slotIndex={1} />
          {interactionFiles.map((file) => (
            <WebFileHeaderSection key={file.path} file={file}>
              <DocumentFileHeader
                file={file}
                selectedPath={props.selectedPath}
                mode={props.mode}
                onToggleFile={props.onToggleFile}
                onSelectPath={props.onSelectPath}
                canvasRendered
              />
            </WebFileHeaderSection>
          ))}
          {interactionFiles
            .filter((file) => !file.isCollapsed && !model.wrapLines)
            .map((file) => (
              <HorizontalScroll
                key={file.path}
                file={file}
                initialOffset={horizontalOffsetsRef.current.get(file.path) ?? 0}
                onScroll={handleHorizontalScroll}
              />
            ))}
          {props.mode.kind === "working" && reviewActions
            ? model.rows.map((row) => {
                if (row.kind !== "line" || row.reviewHeight === 0) return null;
                const columnWidth = model.viewportWidth / row.cells.length;
                return row.cells.map((cell, index) => {
                  if (!cell?.reviewTarget) return null;
                  const comments = reviewActions.commentsByTarget.get(cell.reviewTarget.key) ?? [];
                  const hasEditor =
                    reviewActions.editor?.target.filePath === cell.reviewTarget.filePath &&
                    reviewActions.editor.target.side === cell.reviewTarget.side &&
                    reviewActions.editor.target.lineNumber === cell.reviewTarget.lineNumber;
                  if (comments.length === 0 && !hasEditor) return null;
                  return (
                    <WebReviewThread
                      key={cell.reviewTarget.key}
                      target={cell.reviewTarget}
                      actions={reviewActions}
                      top={row.top + row.height - row.reviewHeight}
                      left={index * columnWidth}
                      width={columnWidth}
                      height={row.reviewHeight}
                      pinToViewport={!model.wrapLines}
                    />
                  );
                });
              })
            : null}
        </div>
      </div>
      {hoveredAffordance?.hit.target && reviewActions ? (
        <InlineReviewAddButton onPress={addHoveredComment} style={affordanceStyle} />
      ) : null}
    </div>
  );

  return (
    <ContextMenu>
      {compact && mode.kind === "working" ? (
        <CompactNavigation
          files={model.files}
          index={currentFile}
          onJump={jumpToFile}
          mode={mode}
        />
      ) : null}
      <ContextMenuTrigger contextOnly className="flex min-h-0 flex-1 flex-col">
        {surface}
      </ContextMenuTrigger>
      <ContextMenuContent
        data-testid="diff-source-context-menu"
        className="w-max min-w-[180px]"
        onCloseAutoFocus={keepFocusElsewhere}
      >
        <ContextMenuItem
          disabled={!hasSelection}
          onSelect={copySelectedSource}
          data-testid="diff-source-copy-selection"
        >
          {t("common.actions.copy")}
        </ContextMenuItem>
        <ContextMenuItem
          disabled={!contextHit}
          onSelect={copyContextLine}
          data-testid="diff-source-copy-line"
        >
          {t("common.actions.copyLine")}
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem onSelect={selectAll} data-testid="diff-source-select-all">
          {t("common.actions.selectAll")}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
}

function StickyHeaderCanvasSlotView({
  slotsRef,
  slotIndex,
}: {
  slotsRef: React.RefObject<[StickyHeaderCanvasSlot, StickyHeaderCanvasSlot]>;
  slotIndex: 0 | 1;
}) {
  const setSection = useCallback(
    (section: HTMLDivElement | null) => {
      slotsRef.current[slotIndex].section = section;
    },
    [slotIndex, slotsRef],
  );
  const setCanvas = useCallback(
    (canvas: HTMLCanvasElement | null) => {
      slotsRef.current[slotIndex].canvas = canvas;
    },
    [slotIndex, slotsRef],
  );
  return (
    <div ref={setSection} style={STICKY_CANVAS_SECTION_STYLE}>
      <div style={STICKY_CANVAS_CLIP_STYLE}>
        <canvas
          ref={setCanvas}
          data-testid={`git-diff-sticky-header-${slotIndex}`}
          style={STICKY_CANVAS_STYLE}
        />
      </div>
    </div>
  );
}

function shiftCanvasPixels(input: {
  canvas: HTMLCanvasElement;
  scratch: HTMLCanvasElement;
  context: CanvasRenderingContext2D;
  currentTop: number;
  nextTop: number;
  canvasHeight: number;
  pixelWidth: number;
  pixelHeight: number;
  ratio: number;
  canReuse: boolean;
}): { paintTop: number; paintHeight: number } {
  const delta = input.nextTop - input.currentTop;
  if (!input.canReuse || delta === 0 || Math.abs(delta) >= input.canvasHeight) {
    return { paintTop: 0, paintHeight: input.canvasHeight };
  }
  const deltaPixels = Math.round(Math.abs(delta) * input.ratio);
  const overlapPixels = input.pixelHeight - deltaPixels;
  if (input.scratch.width !== input.pixelWidth) input.scratch.width = input.pixelWidth;
  if (input.scratch.height !== input.pixelHeight) input.scratch.height = input.pixelHeight;
  const scratchContext = input.scratch.getContext("2d");
  if (!scratchContext) return { paintTop: 0, paintHeight: input.canvasHeight };
  scratchContext.setTransform(1, 0, 0, 1, 0, 0);
  scratchContext.globalCompositeOperation = "copy";
  scratchContext.drawImage(input.canvas, 0, 0);
  input.context.setTransform(1, 0, 0, 1, 0, 0);
  if (delta > 0) {
    input.context.drawImage(
      input.scratch,
      0,
      deltaPixels,
      input.pixelWidth,
      overlapPixels,
      0,
      0,
      input.pixelWidth,
      overlapPixels,
    );
    return { paintTop: input.canvasHeight - Math.abs(delta), paintHeight: Math.abs(delta) };
  }
  input.context.drawImage(
    input.scratch,
    0,
    0,
    input.pixelWidth,
    overlapPixels,
    0,
    deltaPixels,
    input.pixelWidth,
    overlapPixels,
  );
  return { paintTop: 0, paintHeight: Math.abs(delta) };
}

function WebFileHeaderSection({
  file,
  children,
}: {
  file: ReturnType<typeof buildDiffDocumentModel>["files"][number];
  children: React.ReactNode;
}) {
  const style = useMemo<React.CSSProperties>(
    () => ({ ...FILE_SECTION_STYLE, top: file.top, height: file.bottom - file.top }),
    [file.bottom, file.top],
  );
  return (
    <div style={style} onContextMenu={stopContextMenuPropagation}>
      <div
        data-diff-header="true"
        data-diff-header-path={file.path}
        style={STICKY_HEADER_STYLE}
        onMouseDown={preventDocumentMouseSelection}
      >
        {children}
      </div>
      <div data-testid={`diff-file-${file.fileIndex}-body`} style={BODY_MARKER_STYLE} />
    </div>
  );
}

function preventDocumentMouseSelection(event: React.MouseEvent): void {
  if (event.detail < 2) return;
  const target = event.target;
  if (target instanceof Element && target.closest('[data-diff-review="true"]')) return;
  event.preventDefault();
  window.getSelection()?.removeAllRanges();
}

function WebReviewThread({
  target,
  actions,
  top,
  left,
  width,
  height,
  pinToViewport,
}: {
  target: ReviewableDiffTarget;
  actions: NonNullable<Extract<DiffSurfaceProps["mode"], { kind: "working" }>["reviewActions"]>;
  top: number;
  left: number;
  width: number;
  height: number;
  pinToViewport: boolean;
}) {
  const style = useMemo<React.CSSProperties>(
    () => ({ ...REVIEW_STYLE, top, left, width, height }),
    [height, left, top, width],
  );
  return (
    <div style={style} data-diff-review="true" onContextMenu={stopContextMenuPropagation}>
      <InlineReviewThread
        reviewTarget={target}
        reviewActions={actions}
        height={height}
        viewportWidth={width}
        pinToViewport={pinToViewport}
      />
    </div>
  );
}

function stopContextMenuPropagation(event: React.MouseEvent): void {
  event.stopPropagation();
}

const ROOT_STYLE: React.CSSProperties = {
  position: "relative",
  flex: 1,
  minHeight: 0,
  overflow: "hidden",
};
const SCROLL_STYLE: React.CSSProperties = {
  position: "absolute",
  inset: 0,
  zIndex: 2,
  overflowY: "auto",
  overflowX: "hidden",
  scrollbarWidth: "thin",
  cursor: "text",
};

const CONTENT_STYLE: React.CSSProperties = {
  position: "relative",
  width: "100%",
  userSelect: "none",
};
const FILE_SECTION_STYLE: React.CSSProperties = {
  position: "absolute",
  left: 0,
  right: 0,
  zIndex: 3,
  pointerEvents: "none",
  userSelect: "none",
};
const STICKY_CANVAS_SECTION_STYLE: React.CSSProperties = {
  position: "absolute",
  display: "none",
  left: 0,
  right: 0,
  zIndex: 2,
  pointerEvents: "none",
};
// The header canvas can be a few px taller than the header to stay 1:1; this clips it.
const STICKY_CANVAS_CLIP_STYLE: React.CSSProperties = {
  position: "sticky",
  top: 0,
  height: FILE_HEADER_HEIGHT,
  overflow: "hidden",
  pointerEvents: "none",
};
const STICKY_CANVAS_STYLE: React.CSSProperties = {
  display: "block",
  pointerEvents: "none",
};
const STICKY_HEADER_STYLE: React.CSSProperties = {
  position: "sticky",
  top: 0,
  pointerEvents: "auto",
  userSelect: "none",
};
const BODY_MARKER_STYLE: React.CSSProperties = {
  position: "absolute",
  top: FILE_HEADER_HEIGHT,
  bottom: 0,
  left: 0,
  right: 0,
  pointerEvents: "none",
};
const REVIEW_STYLE: React.CSSProperties = { position: "absolute", zIndex: 4, userSelect: "text" };
function placeCanvasWindow(
  clip: HTMLDivElement | null,
  top: number,
  width: number,
  height: number,
): void {
  if (!clip) return;
  clip.style.top = `${top}px`;
  clip.style.width = `${width}px`;
  clip.style.height = `${height}px`;
}

// The canvas's window into the document; the canvas inside can overhang it (see paint).
const CANVAS_CLIP_STYLE: React.CSSProperties = {
  position: "absolute",
  top: 0,
  left: 0,
  zIndex: 1,
  overflow: "hidden",
  pointerEvents: "none",
};
const CANVAS_STYLE: React.CSSProperties = {
  display: "block",
  pointerEvents: "none",
};
const AFFORDANCE_STYLE: CSSProperties = {
  position: "absolute",
  zIndex: 5,
};

function emptyDiffDocumentModel(input: {
  layout: "unified" | "split";
  wrapLines: boolean;
  viewportWidth: number;
  lineHeight: number;
}): ReturnType<typeof buildDiffDocumentModel> {
  return {
    files: [],
    rows: [],
    height: 0,
    lineHeight: input.lineHeight,
    layout: input.layout,
    wrapLines: input.wrapLines,
    viewportWidth: input.viewportWidth,
    reviewGeometryKey: "",
  };
}

function createWebTextMeasurer(typography: DiffTypography): TextMeasurer {
  const canvas = document.createElement("canvas");
  const context = canvas.getContext("2d");
  if (!context) return { measure: () => 0 };
  const measure = (text: string, weight: "regular" | "semibold" = "regular") => {
    context.font = `${weight === "semibold" ? 600 : 400} ${typography.size}px ${typography.family}`;
    return context.measureText(text).width;
  };
  // Canvas exposes no glyph coverage, so `requiresShaping` alone decides which
  // runs a shaper has to see -- there is no `glyphIds` to fall back on.
  return { measure, measureAdvances: createMeasuredAdvances((text) => measure(text)) };
}
