import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from "react";
import { useTranslation } from "react-i18next";
import type { DaemonConnection, AgentTimelineSearchTextPayload } from "@/daemon/daemon-connection";
import { useStableEvent } from "@/lib/use-stable-event";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { planTimelinePromptJump } from "@/timeline/timeline-sync-plan";
import type { StreamItem } from "@/types/stream";
import type { StreamViewportHandle } from "../strategy";
import { countMatches, matchPattern, renderedMatch, type SearchTextRow } from "./matches";

interface MatchRow {
  seq: number;
  kind: SearchTextRow["kind"];
  count: number;
}

interface SearchResult {
  epoch: string;
  rows: MatchRow[];
  total: number;
}

type ReaderAnchor = { atBottom: true } | { atBottom: false; rowId: string; offset: number };
type FindState = "idle" | "searching" | "revealing" | "ready" | "failed";

function readAnchor(viewport: HTMLElement, detached: boolean): ReaderAnchor | null {
  if (!detached && viewport.scrollHeight - viewport.clientHeight - viewport.scrollTop < 4)
    return { atBottom: true };
  const top = viewport.getBoundingClientRect().top;
  for (const row of viewport.querySelectorAll<HTMLElement>("[data-history-row-id]")) {
    const bounds = row.getBoundingClientRect();
    const rowId = row.dataset.historyRowId;
    if (rowId && bounds.bottom > top) return { atBottom: false, rowId, offset: bounds.top - top };
  }
  return null;
}

function locate(result: SearchResult, position: number) {
  for (const row of result.rows) {
    if (position < row.count) return { row, occurrence: position };
    position -= row.count;
  }
  return null;
}

function nextFrame() {
  return new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
}

async function waitForFrameValue<T>(read: () => T | null | undefined, current: () => boolean) {
  for (let frame = 0; frame < 48 && current(); frame++) {
    const value = read();
    if (value != null) return value;
    await nextFrame();
  }
  return null;
}

function scrollNestedMatchIntoView(range: Range, viewport: HTMLElement) {
  const selector =
    '[data-testid="thinking-detail-scroll"], [data-slot="code-block-content"], [data-chat-find-group-scroll]';
  for (
    let element = range.startContainer.parentElement;
    element && element !== viewport;
    element = element.parentElement
  ) {
    if (!element.matches(selector)) continue;
    const text = range.getBoundingClientRect();
    const clip = element.getBoundingClientRect();
    if (text.bottom > clip.bottom || text.top < clip.top) {
      element.scrollTop += text.top - clip.top - 12;
    }
    if (text.right > clip.right || text.left < clip.left) {
      element.scrollLeft += text.left - clip.left - 12;
    }
  }
}

function revealRange(viewport: HTMLElement, range: Range, name: string) {
  if (CSS.highlights && typeof Highlight !== "undefined") {
    CSS.highlights.set(name, new Highlight(range));
  }
  scrollNestedMatchIntoView(range, viewport);
  const rect = range.getBoundingClientRect();
  const bounds = viewport.getBoundingClientRect();
  if (rect.top < bounds.top + 62 || rect.bottom > bounds.bottom - 16) {
    viewport.scrollTop += rect.top - bounds.top - bounds.height / 3;
  }
}

export function useChatFind({
  available,
  active,
  canRead,
  agentId,
  serverId,
  epoch,
  accessRevision,
  connection,
  tail,
  head,
  viewportRef,
  visibleItemIds,
  revealLoadedItem,
  displayHost,
  detached,
}: {
  available: boolean;
  active: boolean;
  canRead: boolean | undefined;
  agentId: string;
  serverId: string;
  epoch: string | null;
  accessRevision?: number;
  connection: DaemonConnection | null;
  tail: StreamItem[];
  head?: StreamItem[];
  viewportRef: RefObject<StreamViewportHandle | null>;
  visibleItemIds: ReadonlySet<string>;
  revealLoadedItem: (itemId: string) => boolean;
  displayHost: (itemId: string) => string;
  detached: boolean;
}) {
  const { t } = useTranslation();
  const client = connection?.agent ?? null;
  const enabled = available && active && canRead !== false && !!client;
  const reactId = useId();
  const highlightName = `byspace-chat-find-${reactId.replace(/[^a-z0-9-]/giu, "")}`;
  const scope = useMemo(
    () => ({ enabled, agentId, serverId, epoch, accessRevision, client }),
    [accessRevision, agentId, client, enabled, epoch, serverId],
  );
  const [openScope, setOpenScope] = useState<typeof scope | null>(null);
  const open = openScope === scope;
  const [query, setQuery] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<SearchResult | null>(null);
  const [position, setPosition] = useState(0);
  const [state, setState] = useState<FindState>("idle");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const anchor = useRef<ReaderAnchor | null>(null);
  const restoreFocus = useRef(false);
  const revealSequence = useRef(0);

  const getItem = useStableEvent(
    (seq: number) =>
      head?.find((item) => item.timelineCursor?.seq === seq) ??
      tail.find((item) => item.timelineCursor?.seq === seq),
  );
  const historyItemIsVisible = useStableEvent((id: string) => visibleItemIds.has(id));
  const revealHistory = useStableEvent(
    (hostId: string) => !visibleItemIds.has(hostId) && revealLoadedItem(hostId),
  );
  const loadItem = useStableEvent(
    async (targetEpoch: string, seq: number, current: () => boolean) => {
      const loaded = getItem(seq);
      if (loaded) return loaded;
      await getHostRuntimeStore().fetchAgentTimeline(
        serverId,
        agentId,
        planTimelinePromptJump({ epoch: targetEpoch, seq }),
      );
      return waitForFrameValue(() => getItem(seq), current);
    },
  );

  const reveal = useStableEvent(async (snapshot: SearchResult, next: number, term: string) => {
    const target = locate(snapshot, next);
    if (!target) return;
    const id = ++revealSequence.current;
    const current = () => id === revealSequence.current;
    viewportRef.current?.cancelMessageScroll?.();
    setState("revealing");
    CSS.highlights?.delete(highlightName);
    try {
      const item = await loadItem(snapshot.epoch, target.row.seq, current);
      if (!current()) return;
      if (!item) throw new Error("Unloaded occurrence");
      const hostId = displayHost(item.id);
      setSelectedId(item.id);
      if (revealHistory(hostId)) {
        await waitForFrameValue(() => historyItemIsVisible(hostId) || null, current);
      }
      if (!current()) return;
      await nextFrame();
      const handle = viewportRef.current;
      if (!current()) return;
      const viewport = handle?.getScrollElement?.();
      if (!viewport) throw new Error("Unavailable conversation viewport");
      const pattern = matchPattern(term);
      const rowSelector = `[data-history-row-id="${CSS.escape(hostId)}"]`;
      const contentSelector =
        item.kind === "thought"
          ? `${rowSelector} [data-chat-find-thought-id="${CSS.escape(item.id)}"]`
          : rowSelector;
      const locateRange = () => {
        const row = viewport.querySelector<HTMLElement>(contentSelector);
        return row ? renderedMatch(row, target.row.kind, pattern, target.occurrence) : null;
      };
      handle?.scrollToMessage?.(hostId);
      const range = await waitForFrameValue(
        () => (viewportRef.current?.isMessageScrollSettling?.() ? null : locateRange()),
        current,
      );
      if (!current()) return;
      if (!range) throw new Error("Unrendered occurrence");
      revealRange(viewport, range, highlightName);
      setPosition(next);
      setState("ready");
    } catch (error) {
      if (!current()) return;
      console.warn("Conversation Find couldn’t reveal the match", error);
      setState("failed");
    }
  });

  useLayoutEffect(() => {
    if (open) input.current?.focus();
    else if (restoreFocus.current) {
      restoreFocus.current = false;
      opener.current?.focus({ preventScroll: true });
    }
  }, [open]);

  useLayoutEffect(
    () => () => {
      ++revealSequence.current;
      CSS.highlights?.delete(highlightName);
      viewportRef.current?.cancelMessageScroll?.();
    },
    [highlightName, scope, viewportRef],
  );
  useEffect(() => {
    if (openScope === null || open) return;
    setOpenScope(null);
    setQuery("");
    setResult(null);
    setSelectedId(null);
    anchor.current = null;
  }, [open, openScope]);

  useEffect(() => {
    let cancelled = false;
    const term = query.trim();
    if (!open || !term) return;
    const generation = revealSequence.current;
    const current = () => !cancelled && generation === revealSequence.current;
    const timer = window.setTimeout(() => {
      void (async () => {
        try {
          if (!client) throw new Error("Unavailable conversation connection");
          let cursor: AgentTimelineSearchTextPayload["nextCursor"] = null;
          let resultEpoch = epoch;
          const rows: MatchRow[] = [];
          const pattern = matchPattern(term);
          let total = 0;
          do {
            const page = await client.listAgentTimelineSearchText(agentId, cursor ?? undefined);
            if (!current()) return;
            if (resultEpoch && resultEpoch !== page.epoch) throw new Error("Conversation changed");
            resultEpoch = page.epoch;
            for (const row of page.rows) {
              const count = countMatches(row, pattern);
              if (!count) continue;
              rows.push({ seq: row.seq, kind: row.kind, count });
              total += count;
            }
            cursor = page.nextCursor;
          } while (cursor);
          if (!current() || !resultEpoch) return;
          const snapshot = { epoch: resultEpoch, rows, total };
          setResult(snapshot);
          if (total === 0) setState("ready");
          else void reveal(snapshot, 0, term);
        } catch {
          if (current()) setState("failed");
        }
      })();
    }, 180);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [agentId, attempt, client, epoch, open, query, reveal]);

  const clearResults = () => {
    ++revealSequence.current;
    CSS.highlights?.delete(highlightName);
    viewportRef.current?.cancelMessageScroll?.();
    setResult(null);
    setSelectedId(null);
    setPosition(0);
  };
  const onQuery = useStableEvent((value: string) => {
    clearResults();
    setQuery(value);
    setState(value.trim() ? "searching" : "idle");
  });
  const onOpen = useStableEvent(() => {
    const viewport = viewportRef.current?.getScrollElement?.();
    anchor.current = viewport ? readAnchor(viewport, detached) : null;
    onQuery("");
    setOpenScope(scope);
  });
  const onClose = useStableEvent(() => {
    clearResults();
    setOpenScope(null);
    restoreFocus.current = true;
    const previous = anchor.current;
    anchor.current = null;
    if (previous?.atBottom) viewportRef.current?.scrollToBottom();
    else if (previous) viewportRef.current?.scrollToMessage?.(previous.rowId, previous.offset);
  });

  const invalidate = useStableEvent(() => {
    if (!open) return;
    clearResults();
    setState(query.trim() ? "failed" : "idle");
  });

  useEffect(
    () =>
      connection?.host.on("agent.timeline.replacement", (message) => {
        if (message.payload.agentId === agentId) invalidate();
      }),
    [agentId, connection, invalidate],
  );

  let status = "";
  if (state === "failed") status = t("agentStream.find.failure");
  if (state === "searching") status = t("agentStream.find.searching");
  if (state === "revealing") status = t("agentStream.find.revealing");
  if (state === "ready" && result) {
    status = result.total
      ? t("agentStream.find.count", { current: position + 1, total: result.total })
      : t("agentStream.find.empty");
  }

  return {
    enabled,
    open,
    opener,
    input,
    query,
    status,
    highlightName,
    selectedId: open ? selectedId : null,
    selectedHostId: open && selectedId ? displayHost(selectedId) : null,
    navigable: state === "ready" && !!result?.total,
    failed: state === "failed",
    onOpen,
    onQuery,
    onClose,
    invalidate,
    onRetry: () => {
      onQuery(query);
      setAttempt((value) => value + 1);
      input.current?.focus();
    },
    onMove: (direction: number) => {
      if (state !== "ready" || !result?.total) return;
      void reveal(result, (position + direction + result.total) % result.total, query.trim());
    },
  };
}
