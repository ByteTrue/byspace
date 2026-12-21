import { useCallback, type ReactElement, type RefObject } from "react";
import { Folder } from "lucide-react";
import { useTranslation } from "react-i18next";
import { buildProjectPickerOptions, type ProjectPickerOption } from "@/app/project-picker-options";
import { i18n } from "@/i18n/i18next";
import { SearchField } from "@/widgets/search-field";
import { shortenPath } from "@/lib/shorten-path";
import type { AddProjectHost, BrowseFolder, FolderTree } from "./model";
import { FolderBrowser, useFolderTree } from "./folder-browser";
import { pathBaseName } from "./options";
import { FOLDER_LIST_STYLE, ResultList, type ResultRow } from "./result-list";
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
  const manual = option.kind === "path";
  const title = manual
    ? i18n.t("projectPicker.openFolder", { path: shortPath })
    : pathBaseName(option.path);
  const subtitle = manual ? i18n.t("projectPicker.fromPath") : shortPath;
  return {
    id: option.path,
    path: option.path,
    title,
    subtitle,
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

function emptyTitle(host: AddProjectHost | null, duplicate: boolean): string {
  if (!host) return i18n.t("projectPicker.connectHost");
  if (!host.online) return i18n.t("projectPicker.offline", { host: host.label });
  if (!host.canAddProject) return i18n.t("projectPicker.updateHost", { host: host.label });
  return i18n.t(duplicate ? "projectPicker.added" : "projectPicker.noMatches");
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

  const title = emptyTitle(host, duplicate);

  return {
    rows: browsing ? folders.rows : results,
    browser: folders,
    browsing,
    results,
    activeIndex,
    loading: search.pending,
    error: search.error,
    emptyTitle: title,
    submitLabel: t("projectPicker.openProject"),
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
          style={FOLDER_LIST_STYLE}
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
