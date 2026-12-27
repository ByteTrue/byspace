import {
  useEffect,
  useMemo,
  useRef,
  useState,
  useCallback,
  type CSSProperties,
  type ReactElement,
  type Ref,
} from "react";
import { ChevronRight, Eye, EyeOff, Folder, FolderOpen, House } from "lucide-react";
import { useTranslation } from "react-i18next";
import { skipToken } from "@tanstack/react-query";
import { cn } from "cn";
import { useFetchQueries } from "@/data/query";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import type { BrowseFolder, FolderTree } from "./model";
import { FOLDER_LIST_STYLE } from "./result-list";
import { joinDirectoryPath, parentDirectory, pathBaseName } from "./options";

interface FolderRow {
  id: string;
  name: string;
  depth: number;
  expanded: boolean;
  added: boolean;
}

interface TreeInput {
  hostId: string | null;
  enabled: boolean;
  tree: FolderTree;
  projectPaths: string[];
}

// Compare paths in the host's conventions, not those of the device displaying the sheet.
function pathKey(path: string): string {
  const windows = /^(?:[A-Za-z]:|[\\/]{2})/u.test(path);
  const normalized = windows ? path.replaceAll("\\", "/").toLowerCase() : path;
  const root = normalized.match(/^(?:[a-z]:\/|\/\/[^/]+\/[^/]+\/?|\/)/u)?.[0];
  if (!root) return normalized;
  const parts: string[] = [];
  for (const part of normalized.slice(root.length).split("/")) {
    if (!part || part === ".") continue;
    if (part === "..") parts.pop();
    else parts.push(part);
  }
  return root.replace(/\/$/u, "") + "/" + parts.join("/");
}

function ancestors(path: string): string[] {
  const result: string[] = [];
  for (let current: string | null = path; current; current = parentDirectory(current)) {
    result.unshift(current);
  }
  return result;
}

function toHostAbsolute(path: string, home: string | undefined): string {
  if (home && /^~(?:[\\/]|$)/u.test(path)) return joinDirectoryPath(home, path.slice(2));
  return path;
}

export function useFolderTree({ hostId, enabled, tree, projectPaths }: TreeInput) {
  const connection = useHostRuntimeConnection(hostId ?? "")?.workspaceGit ?? null;
  const [showHidden, setShowHidden] = useState(false);
  const toggleHidden = useCallback(() => setShowHidden((shown) => !shown), []);
  const paths = [...new Set(["~", tree.root, ...tree.expanded])];
  const canList = enabled && Boolean(connection);
  const queries = useFetchQueries(
    paths.map((path) => ({
      queryKey: ["project-folders", hostId, path],
      queryFn: connection ? () => connection.listProjectDirectories(path) : skipToken,
      enabled: canList,
      dataShape: "value" as const,
      staleTimeMs: 15_000,
      retry: false,
    })),
  );
  const listings = new Map(paths.map((path, index) => [path, queries[index]]));
  const home = listings.get("~")?.data?.path;
  const added = useMemo(() => new Set(projectPaths.map(pathKey)), [projectPaths]);
  function isAdded(path: string): boolean {
    return added.has(pathKey(toHostAbsolute(path, home)));
  }

  const rows: FolderRow[] = [];
  const expanded = new Set(tree.expanded);
  function visit(path: string, depth: number) {
    const listing = listings.get(path)?.data;
    if (!listing || listing.error) return;
    for (const name of listing.directories) {
      if (!showHidden && name.startsWith(".")) continue;
      const id = joinDirectoryPath(listing.path, name);
      const open = expanded.has(id);
      rows.push({ id, name, depth, expanded: open, added: isAdded(id) });
      if (open) visit(id, depth + 1);
    }
  }
  visit(tree.root, 1);
  const root = listings.get(tree.root)?.data?.path;
  const activeIndex = rows.findIndex((row) => row.id === tree.selected);
  const selectedRow = rows[activeIndex];
  const selectedRoot = tree.selected === tree.root ? root : null;
  const selected = selectedRow?.id ?? selectedRoot ?? null;
  const crumbs = ancestors(selected ?? root ?? tree.root);
  return {
    rows,
    activeIndex,
    selected,
    crumbs,
    isAdded,
    listings,
    root: tree.root,
    showHidden,
    toggleHidden,
  };
}

type TreeView = ReturnType<typeof useFolderTree>;

interface ListingStatusProps {
  view: TreeView;
  path: string;
}

function ListingStatus({ view, path }: ListingStatusProps): ReactElement | null {
  const { t } = useTranslation();
  const query = view.listings.get(path);
  const retry = useCallback(() => {
    if (query) void query.refetch();
  }, [query]);
  if (!query?.isEnabled) return null;
  const error = query.error?.message ?? query.data?.error;
  if (error) {
    return (
      <div className="flex items-center gap-2 px-2 text-xs text-destructive">
        <span className="truncate" title={error}>
          {error}
        </span>
        <Button variant="ghost" size="xs" disabled={query.isFetching} onClick={retry}>
          {t("common.actions.retry")}
        </Button>
      </div>
    );
  }
  if (!query.data) {
    return query.isFetching ? (
      <Spinner className="m-2 size-4" aria-label={t("common.loading")} />
    ) : null;
  }
  const visible = query.data.directories.some((name) => view.showHidden || !name.startsWith("."));
  if (visible) return null;
  return (
    <span className="block px-2 py-1.5 text-xs text-muted-foreground">
      {t("projectPicker.noChildren")}
    </span>
  );
}

interface BrowserProps {
  view: TreeView;
  disabled: boolean;
  onBrowse: BrowseFolder;
}

function Breadcrumbs({ view, disabled, onBrowse }: BrowserProps): ReactElement {
  const { t } = useTranslation();
  const trail = useRef<HTMLElement>(null);
  useEffect(() => {
    const el = trail.current;
    if (el) el.scrollLeft = el.scrollWidth;
  }, [view.selected, view.root]);
  const Visibility = view.showHidden ? EyeOff : Eye;
  const visibilityLabel = t(
    view.showHidden ? "projectPicker.hideHidden" : "projectPicker.showHidden",
  );
  const handleHome = useCallback(() => onBrowse("~", "navigate"), [onBrowse]);
  return (
    <div className="flex min-w-0 items-center gap-1 border-b border-border px-1 py-0.5">
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={t("projectPicker.home")}
        disabled={disabled}
        onClick={handleHome}
      >
        <House />
      </Button>
      <nav
        ref={trail}
        className="flex min-w-0 flex-1 items-center overflow-x-auto"
        aria-label={t("projectPicker.folderPath")}
      >
        {view.crumbs.map((path) => (
          <FolderCrumb key={path} path={path} disabled={disabled} onBrowse={onBrowse} />
        ))}
      </nav>
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={visibilityLabel}
        title={visibilityLabel}
        disabled={disabled}
        onClick={view.toggleHidden}
      >
        <Visibility />
      </Button>
    </div>
  );
}

interface FolderCrumbProps extends Omit<BrowserProps, "view"> {
  path: string;
}

function FolderCrumb({ path, disabled, onBrowse }: FolderCrumbProps): ReactElement {
  const handleClick = useCallback(() => onBrowse(path, "navigate"), [onBrowse, path]);
  return (
    <div className="flex shrink-0 items-center">
      <ChevronRight className="size-3 text-muted-foreground" />
      <Button variant="ghost" size="xs" title={path} disabled={disabled} onClick={handleClick}>
        <span className="max-w-44 truncate">{pathBaseName(path) || path}</span>
      </Button>
    </div>
  );
}

interface FolderTreeRowProps extends BrowserProps {
  row: FolderRow;
  activeRef: Ref<HTMLButtonElement>;
  tabIndex: number;
}

function FolderTreeRow({
  row,
  view,
  activeRef,
  disabled,
  tabIndex,
  onBrowse,
}: FolderTreeRowProps): ReactElement {
  const { t } = useTranslation();
  const selected = view.selected === row.id;
  const style = useMemo<CSSProperties>(
    () => ({ paddingInlineStart: (row.depth - 1) * 16 }),
    [row.depth],
  );
  const handleClick = useCallback(() => onBrowse(row.id, "toggle"), [onBrowse, row.id]);
  const Icon = row.expanded ? FolderOpen : Folder;
  return (
    <div style={style}>
      <Button
        ref={selected ? activeRef : null}
        variant="ghost"
        role="treeitem"
        aria-level={row.depth}
        tabIndex={tabIndex}
        aria-label={row.name}
        aria-expanded={row.expanded}
        aria-selected={selected}
        disabled={disabled}
        title={row.id}
        onClick={handleClick}
        className={cn(
          "w-full scroll-mb-8 justify-start font-normal",
          selected && "bg-accent text-accent-foreground",
        )}
      >
        <ChevronRight
          className={cn("size-3.5 text-muted-foreground", row.expanded && "rotate-90")}
        />
        <Icon className="size-4 text-muted-foreground" />
        <span className="truncate">{row.name}</span>
        {row.added && (
          <span className="ml-auto text-xs text-muted-foreground">{t("projectPicker.added")}</span>
        )}
      </Button>
      {row.expanded && (
        <div className="pl-4">
          <ListingStatus view={view} path={row.id} />
        </div>
      )}
    </div>
  );
}

export function FolderBrowser(props: BrowserProps): ReactElement {
  const { view, disabled, onBrowse } = props;
  const { t } = useTranslation();
  const active = useRef<HTMLButtonElement>(null);
  const focusIndex = Math.max(view.activeIndex, 0);
  const tree = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const button = active.current;
    if (!button) return;
    if (tree.current?.contains(document.activeElement)) button.focus({ preventScroll: true });
    button.scrollIntoView({ block: "nearest" });
  }, [view.selected, view.activeIndex]);
  return (
    <div
      style={FOLDER_LIST_STYLE}
      className="flex min-w-0 flex-col overflow-hidden rounded-lg border border-border bg-muted/20"
    >
      <Breadcrumbs {...props} />
      <div
        key={view.root}
        ref={tree}
        className="min-h-0 flex-1 overflow-auto p-1"
        role="tree"
        aria-label={t("projectPicker.folders")}
      >
        <ListingStatus view={view} path={view.root} />
        {view.rows.map((row, index) => (
          <FolderTreeRow
            key={row.id}
            row={row}
            view={view}
            activeRef={active}
            disabled={disabled}
            tabIndex={index === focusIndex ? 0 : -1}
            onBrowse={onBrowse}
          />
        ))}
      </div>
    </div>
  );
}
