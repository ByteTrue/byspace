import { useCallback, useMemo, type ReactElement, type RefObject } from "react";
import { Folder, FolderOpen } from "lucide-react";
import { buildProjectPickerOptions, type ProjectPickerOption } from "@/app/project-picker-options";
import { Button } from "@/ui/button";
import { SearchField } from "@/widgets/search-field";
import { shortenPath } from "@/lib/shorten-path";
import type { AddProjectHost } from "./model";
import { pathBaseName } from "./options";
import { ResultList, type ResultRow } from "./result-list";
import { useDirectorySearch } from "./searches";
import { resolveActiveIndex, type TabView } from "./tab-view";

interface ExistingOption extends ResultRow {
  path: string;
}

export interface ExistingTabView extends TabView {
  rows: readonly ExistingOption[];
  loading: boolean;
  error: string | null;
  emptyTitle: string;
  emptyHint: string | undefined;
}

function toExistingOption(option: ProjectPickerOption): ExistingOption {
  const shortPath = shortenPath(option.path);
  return {
    id: option.path,
    path: option.path,
    title: option.kind === "path" ? `Open ${shortPath}` : pathBaseName(option.path),
    subtitle: option.kind === "path" ? "From path" : shortPath,
    icon: Folder,
    testID: `add-project-flow-path-${encodeURIComponent(option.path)}`,
  };
}

export function useExistingTab({
  host,
  query,
  selectedId,
  recommendedPaths,
  openPath,
}: {
  host: AddProjectHost | null;
  query: string;
  selectedId: string | null;
  recommendedPaths: string[];
  openPath: (path: string) => void;
}): ExistingTabView {
  const hostId = host?.serverId ?? null;
  const canOpen = Boolean(host && host.online && host.canAddProject);
  const search = useDirectorySearch(hostId, query, canOpen);

  const options = useMemo(
    () =>
      canOpen
        ? buildProjectPickerOptions({ query, recommendedPaths, serverPaths: search.items })
        : [],
    [canOpen, query, recommendedPaths, search.items],
  );
  const rows = useMemo<ExistingOption[]>(() => options.map(toExistingOption), [options]);

  // Pending rows still answer the previous query. Do not default to one until the new answer
  // arrives, but allow an explicit keyboard or pointer pick; a typed path stays submittable.
  const awaitingRows = search.pending && selectedId === null && options[0]?.kind !== "path";
  const activeIndex = canOpen && !awaitingRows ? resolveActiveIndex(rows, selectedId) : -1;
  const activeOption = activeIndex >= 0 ? (rows[activeIndex] ?? null) : null;

  const submit = useCallback(() => {
    if (!canOpen || !activeOption) return;
    openPath(activeOption.path);
  }, [activeOption, canOpen, openPath]);

  const empty = useMemo(() => {
    if (!host) return { title: "Connect a host to open a folder", hint: undefined };
    if (!host.online) return { title: `${host.label} is offline`, hint: undefined };
    if (!host.canAddProject) {
      return { title: `Update ${host.label} to open a folder`, hint: undefined };
    }
    return {
      title: query.trim() ? "No matching folders" : "Search or paste a path to a folder",
      hint: "~/code/my-app",
    };
  }, [host, query]);

  return {
    rows,
    activeIndex,
    loading: search.pending,
    error: search.error,
    emptyTitle: empty.title,
    emptyHint: empty.hint,
    submitLabel: "Open project",
    canSubmit: canOpen && activeOption !== null,
    submit,
  };
}

export function ExistingTab({
  view,
  query,
  canBrowse,
  disabled,
  inputRef,
  onQueryChange,
  onSelectIndex,
  onBrowse,
}: {
  view: ExistingTabView;
  query: string;
  canBrowse: boolean;
  disabled: boolean;
  inputRef: RefObject<HTMLInputElement | null>;
  onQueryChange: (query: string) => void;
  onSelectIndex: (index: number) => void;
  onBrowse: () => void;
}): ReactElement {
  return (
    <div className="flex flex-col gap-3" data-testid="add-project-flow-page-directory-search">
      <div className="flex items-center gap-2">
        <div className="min-w-0 flex-1">
          <SearchField
            ref={inputRef}
            value={query}
            onChangeText={onQueryChange}
            placeholder="Search folders or enter a path"
            disabled={disabled}
            testID="add-project-flow-input"
          />
        </div>
        {canBrowse ? (
          <Button
            variant="secondary"
            size="sm"
            onClick={onBrowse}
            disabled={disabled}
            data-testid="add-project-flow-method-browse"
          >
            <FolderOpen className="size-3.5" />
            Browse...
          </Button>
        ) : null}
      </div>
      <ResultList
        rows={view.rows}
        activeIndex={view.activeIndex}
        disabled={disabled}
        loading={view.loading}
        loadingText="Searching folders..."
        emptyTitle={view.emptyTitle}
        emptyHint={view.emptyHint}
        error={view.error}
        onSelectIndex={onSelectIndex}
      />
    </div>
  );
}
