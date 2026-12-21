import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  type ComponentType,
  type ReactElement,
} from "react";
import { Check } from "lucide-react";
import { cn } from "cn";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { RESULTS_TEST_ID } from "./result-list-id";

export interface ResultRow {
  id: string;
  title: string;
  subtitle: string | null;
  icon: ComponentType<{ size?: number; className?: string }>;
  disabled?: boolean;
  testID: string;
}

export const RESULT_ROW_HEIGHT = 36;
export const RESULT_LIST_ROWS = 6;
export const RESULT_LIST_HEIGHT = RESULT_ROW_HEIGHT * RESULT_LIST_ROWS;
const RESULT_LIST_STYLE = { height: RESULT_LIST_HEIGHT } as const;
// The search field should not move as the folder tree gives way to global results.
export const FOLDER_LIST_STYLE = { height: "min(40dvh, 18rem)" } as const;

function ResultRowButton({
  row,
  index,
  active,
  disabled,
  rowRefs,
  onSelectRow,
}: {
  row: ResultRow;
  index: number;
  active: boolean;
  disabled: boolean;
  rowRefs: React.RefObject<Array<HTMLButtonElement | null>>;
  onSelectRow: (id: string) => void;
}): ReactElement {
  const rowDisabled = disabled || row.disabled === true;
  const Icon = row.icon;
  const setRef = useCallback(
    (el: HTMLButtonElement | null) => {
      rowRefs.current[index] = el;
    },
    [index, rowRefs],
  );
  const handleSelect = useCallback(() => {
    onSelectRow(row.id);
  }, [onSelectRow, row.id]);

  return (
    <Button
      ref={setRef}
      type="button"
      variant="ghost"
      disabled={rowDisabled}
      data-testid={row.testID}
      aria-selected={active && !rowDisabled}
      onFocus={handleSelect}
      onClick={handleSelect}
      className={cn(
        "flex h-9 w-full items-center gap-2 rounded-md px-2.5 text-left font-normal",
        active && !rowDisabled && "bg-accent text-accent-foreground",
        rowDisabled && "opacity-45",
      )}
    >
      <span className="flex size-4 shrink-0 items-center justify-center text-muted-foreground">
        <Icon size={14} />
      </span>
      <span className="flex min-w-0 flex-1 items-baseline gap-2">
        <span className="shrink-0 truncate text-sm text-foreground">{row.title}</span>
        {row.subtitle ? (
          <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground">
            {row.subtitle}
          </span>
        ) : null}
      </span>
      <span className="flex size-3.5 shrink-0 items-center justify-center text-foreground">
        {active && !rowDisabled ? <Check className="size-3.5" /> : null}
      </span>
    </Button>
  );
}

function ResultListEmptyState({
  error,
  loading,
  loadingText,
  emptyTitle,
  emptyHint,
}: {
  error: string | null;
  loading: boolean;
  loadingText: string;
  emptyTitle: string;
  emptyHint?: string;
}): ReactElement {
  if (error) {
    return (
      <span className="text-xs text-destructive" data-testid="add-project-flow-query-error">
        {error}
      </span>
    );
  }
  if (loading) {
    return (
      <div className="flex items-center gap-2" data-testid="add-project-flow-loading">
        <Spinner className="size-3.5 text-muted-foreground" />
        <span className="text-sm text-muted-foreground">{loadingText}</span>
      </div>
    );
  }
  return (
    <div className="flex flex-col items-center gap-1" data-testid="add-project-flow-empty">
      <span className="text-sm text-muted-foreground">{emptyTitle}</span>
      {emptyHint ? (
        <span className="font-mono text-xs text-muted-foreground">{emptyHint}</span>
      ) : null}
    </div>
  );
}

export function ResultList({
  rows,
  style = RESULT_LIST_STYLE,
  activeIndex,
  disabled = false,
  loading,
  loadingText,
  emptyTitle,
  emptyHint,
  error,
  onSelectIndex,
}: {
  rows: readonly ResultRow[];
  style?: React.CSSProperties;
  activeIndex: number;
  disabled?: boolean;
  loading: boolean;
  loadingText: string;
  emptyTitle: string;
  emptyHint?: string;
  error: string | null;
  onSelectIndex: (index: number) => void;
}): ReactElement {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const rowRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const indexById = useMemo(() => new Map(rows.map((row, index) => [row.id, index])), [rows]);

  const handleSelectRow = useCallback(
    (id: string) => {
      if (disabled) return;
      const index = indexById.get(id);
      if (index !== undefined) onSelectIndex(index);
    },
    [disabled, indexById, onSelectIndex],
  );

  useEffect(() => {
    if (activeIndex < 0) return;
    const rowEl = rowRefs.current[activeIndex];
    if (rowEl && typeof rowEl.scrollIntoView === "function") {
      rowEl.scrollIntoView({ block: "nearest" });
    }
  }, [activeIndex, rows.length]);

  return (
    <div
      className="flex flex-col overflow-hidden rounded-lg border border-border bg-muted/20"
      style={style}
      data-testid={RESULTS_TEST_ID}
    >
      {rows.length > 0 ? (
        <div ref={scrollRef} className="flex-1 overflow-y-auto p-1">
          {rows.map((row, index) => (
            <ResultRowButton
              key={row.id}
              row={row}
              index={index}
              active={index === activeIndex}
              disabled={Boolean(disabled)}
              rowRefs={rowRefs}
              onSelectRow={handleSelectRow}
            />
          ))}
        </div>
      ) : (
        <div className="flex flex-1 flex-col items-center justify-center gap-1 px-4 text-center">
          <ResultListEmptyState
            error={error}
            loading={loading}
            loadingText={loadingText}
            emptyTitle={emptyTitle}
            emptyHint={emptyHint}
          />
        </div>
      )}
    </div>
  );
}
