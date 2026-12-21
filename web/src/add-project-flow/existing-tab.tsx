import { useCallback, type ReactElement, type RefObject } from "react";
import { Folder } from "lucide-react";
import { useTranslation } from "react-i18next";
import { buildProjectPickerOptions, type ProjectPickerOption } from "@/app/project-picker-options";
import { SearchField } from "@/widgets/search-field";
import { shortenPath } from "@/lib/shorten-path";
import type { AddProjectHost, BrowseFolder, FolderTree } from "./model";
import { FolderBrowser, useFolderTree } from "./folder-browser";
import { pathBaseName } from "./options";
import { ResultList, type ResultRow } from "./result-list";
import { useDirectorySearch } from "./searches";
import { resolveActiveIndex, type TabView } from "./tab-view";

interface ExistingOption extends ResultRow {
  path: string;
}

export interface ExistingTabView extends TabView {
  rows: readonly { id: string }[];
  results: readonly ExistingOption[];
  browser: ReturnType<typeof useFolderTree>;
  browsing: boolean;
  loading: boolean;
  error: string | null;
  emptyTitle: string;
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

interface FolderResultsInput {
  query: string;
  selectedId: string | null;
  search: ReturnType<typeof useDirectorySearch>;
  isAdded: (path: string) => boolean;
}

function folderResults({ query, selectedId, search, isAdded }: FolderResultsInput) {
  const candidates = buildProjectPickerOptions({
    query,
    recommendedPaths: [],
    serverPaths: search.items,
  });
  const options = candidates.filter((option) => !isAdded(option.path));
  const results = options.map(toExistingOption);
  const duplicate = isAdded(query.trim());
  // Stale results and children of a pasted, already-added path require an explicit pick.
  const awaitingRows = search.pending && options[0]?.kind !== "path";
  const blockDefault = selectedId === null && (awaitingRows || duplicate);
  const index = blockDefault ? -1 : resolveActiveIndex(results, selectedId);
  return { results, index, duplicate };
}

function emptyTitle(
  host: AddProjectHost | null,
  duplicate: boolean,
  t: (key: string) => string,
): string {
  if (!host) return "Connect a host to open a folder";
  if (!host.online) return `${host.label} is offline`;
  if (!host.canAddProject) return `Update ${host.label} to open a folder`;
  return duplicate ? t("projectPicker.added") : t("projectPicker.noMatches");
}

export function useExistingTab({
  host,
  query,
  selectedId,
  projectPaths,
  tree,
  visible,
  openPath,
}: {
  host: AddProjectHost | null;
  query: string;
  selectedId: string | null;
  projectPaths: string[];
  tree: FolderTree;
  visible: boolean;
  openPath: (path: string) => void;
}): ExistingTabView {
  const { t } = useTranslation();
  const hostId = host?.serverId ?? null;
  const canOpen = Boolean(host && host.online && host.canAddProject);
  const browsing = canOpen && !query.trim();
  const folders = useFolderTree({ hostId, tree, projectPaths, enabled: visible && canOpen });
  const search = useDirectorySearch(hostId, query, visible && canOpen && !browsing);
  const {
    results,
    index: searchIndex,
    duplicate,
  } = folderResults({ query: canOpen ? query : "", selectedId, search, isAdded: folders.isAdded });
  const activeIndex = browsing ? folders.activeIndex : searchIndex;
  const path = browsing ? folders.selected : results[searchIndex]?.path;
  const canSubmit = canOpen && Boolean(path && !folders.isAdded(path));

  const submit = useCallback(() => {
    if (canSubmit && path) openPath(path);
  }, [canSubmit, path, openPath]);

  const title = emptyTitle(host, duplicate, t);

  return {
    rows: browsing ? folders.rows : results,
    browser: folders,
    browsing,
    results,
    activeIndex,
    loading: search.pending,
    error: search.error,
    emptyTitle: title,
    submitLabel: "Open project",
    canSubmit,
    submit,
  };
}

export function ExistingTab({
  view,
  query,
  disabled,
  inputRef,
  onQueryChange,
  onSelectIndex,
  onBrowse,
}: {
  view: ExistingTabView;
  query: string;
  disabled: boolean;
  inputRef: RefObject<HTMLInputElement | null>;
  onQueryChange: (query: string) => void;
  onSelectIndex: (index: number) => void;
  onBrowse: BrowseFolder;
}): ReactElement {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col gap-3" data-testid="add-project-flow-page-directory-search">
      <SearchField
        ref={inputRef}
        value={query}
        onChangeText={onQueryChange}
        fullWidth
        clearAccessibilityLabel={t("common.actions.clearSearch")}
        placeholder={t("projectPicker.searchFolders")}
        disabled={disabled}
        testID="add-project-flow-input"
      />
      <div hidden={!view.browsing}>
        <FolderBrowser view={view.browser} disabled={disabled} onBrowse={onBrowse} />
      </div>
      {!view.browsing && (
        <ResultList
          rows={view.results}
          activeIndex={view.activeIndex}
          disabled={disabled}
          loading={view.loading}
          loadingText={t("projectPicker.searchingFolders")}
          emptyTitle={view.emptyTitle}
          error={view.error}
          onSelectIndex={onSelectIndex}
        />
      )}
    </div>
  );
}
