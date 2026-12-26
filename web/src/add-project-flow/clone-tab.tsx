import { useCallback, useMemo, type ReactElement, type RefObject } from "react";
import { Github } from "lucide-react";
import type { ProjectGithubCloneProtocol } from "@/add-project-flow/open-project";
import { SearchField } from "@/widgets/search-field";
import type { AddProjectHost, GithubRepositoryChoice } from "./model";
import {
  buildManualGithubRepositoryChoices,
  checkoutName,
  joinDirectoryPath,
  MANUAL_CHOICE_PREFIX,
} from "./options";
import { LocationField } from "./location-field";
import { ResultList, type ResultRow } from "./result-list";
import { useGithubRepositorySearch } from "./searches";
import { resolveActiveIndex, type TabView } from "./tab-view";

interface CloneOption extends ResultRow {
  repository: GithubRepositoryChoice;
  cloneProtocol?: ProjectGithubCloneProtocol;
}

export interface CloneTabView extends TabView {
  rows: readonly CloneOption[];
  loading: boolean;
  error: string | null;
  emptyTitle: string;
  emptyHint: string | undefined;
  previewPath: string | null;
}

function toCloneOption(repository: GithubRepositoryChoice): CloneOption {
  const isManualUrl = repository.id.startsWith("manual:") && !repository.cloneProtocol;
  let subtitle: string | null = repository.description || null;
  if (isManualUrl) {
    subtitle = repository.cloneUrl;
  } else if (repository.cloneProtocol) {
    subtitle = `Clone via ${repository.cloneProtocol.toUpperCase()}`;
  }
  return {
    id: repository.id,
    repository,
    cloneProtocol: repository.cloneProtocol,
    title: isManualUrl ? `Clone ${repository.nameWithOwner}` : repository.nameWithOwner,
    subtitle,
    icon: Github,
    testID: `add-project-flow-repository-${repository.id}`,
  };
}

export function useCloneTab({
  host,
  query,
  location,
  selectedId,
  cloneRepository,
}: {
  host: AddProjectHost | null;
  query: string;
  location: string;
  selectedId: string | null;
  cloneRepository: (input: {
    repository: GithubRepositoryChoice;
    targetDirectory: string;
    cloneProtocol?: ProjectGithubCloneProtocol;
  }) => void;
}): CloneTabView {
  const hostId = host?.serverId ?? null;
  const canClone = Boolean(host && host.online && host.canCloneGithubRepositories);
  const canSearch = Boolean(canClone && host?.canSearchGithubRepositories);
  const search = useGithubRepositorySearch(hostId, query, canSearch);

  const rows = useMemo<CloneOption[]>(() => {
    if (!canClone) return [];
    const manualChoices = buildManualGithubRepositoryChoices(query);
    const seen = new Set<string>();
    const combined: GithubRepositoryChoice[] = [];
    for (const choice of [...manualChoices, ...search.items]) {
      if (seen.has(choice.id)) continue;
      seen.add(choice.id);
      combined.push(choice);
    }
    return combined.map(toCloneOption);
  }, [canClone, query, search.items]);

  // As in directory search, stale rows need an explicit pick while the new request is pending.
  const awaitingRows =
    search.pending && selectedId === null && rows[0]?.id.startsWith(MANUAL_CHOICE_PREFIX) !== true;
  const activeIndex = canClone && !awaitingRows ? resolveActiveIndex(rows, selectedId) : -1;
  const activeOption = activeIndex >= 0 ? (rows[activeIndex] ?? null) : null;
  const repoFolderName = activeOption ? checkoutName(activeOption.repository.nameWithOwner) : "";
  const previewPath =
    activeOption && location.trim() && repoFolderName
      ? joinDirectoryPath(location, repoFolderName)
      : null;

  const canSubmit = Boolean(canClone && activeOption && location.trim());
  const submit = useCallback(() => {
    if (!canClone || !activeOption || !location.trim()) return;
    cloneRepository({
      repository: activeOption.repository,
      targetDirectory: location,
      ...(activeOption.cloneProtocol ? { cloneProtocol: activeOption.cloneProtocol } : {}),
    });
  }, [activeOption, canClone, cloneRepository, location]);

  const empty = useMemo(() => {
    if (!host) return { title: "Connect a host to clone a repository", hint: undefined };
    if (!host.online) return { title: `${host.label} is offline`, hint: undefined };
    if (!host.canCloneGithubRepositories) {
      return { title: `Update ${host.label} to clone repositories`, hint: undefined };
    }
    if (!canSearch) {
      return {
        title: "Enter a GitHub repository or clone URL",
        hint: "owner/repo or https://github.com/owner/repo.git",
      };
    }
    return {
      title: query.trim() ? "No matching repositories" : "Search GitHub or paste a repository URL",
      hint: "owner/repo or git@github.com:owner/repo.git",
    };
  }, [canSearch, host, query]);

  return {
    rows,
    activeIndex,
    loading: search.pending,
    error: search.error,
    emptyTitle: empty.title,
    emptyHint: empty.hint,
    previewPath,
    submitLabel: "Clone project",
    canSubmit,
    submit,
  };
}

export function CloneTab({
  hostId,
  view,
  query,
  location,
  suggestedDirectories,
  disabled,
  inputRef,
  onQueryChange,
  onLocationChange,
  onSelectIndex,
}: {
  hostId: string | null;
  view: CloneTabView;
  query: string;
  location: string;
  suggestedDirectories: readonly string[];
  disabled: boolean;
  inputRef: RefObject<HTMLInputElement | null>;
  onQueryChange: (query: string) => void;
  onLocationChange: (location: string) => void;
  onSelectIndex: (index: number) => void;
}): ReactElement {
  return (
    <div className="flex flex-col gap-3" data-testid="add-project-flow-page-github-search">
      <SearchField
        ref={inputRef}
        value={query}
        onChangeText={onQueryChange}
        placeholder="Search GitHub, owner/repo, or paste URL..."
        disabled={disabled}
        testID="add-project-flow-input"
      />
      <ResultList
        rows={view.rows}
        activeIndex={view.activeIndex}
        disabled={disabled}
        loading={view.loading}
        loadingText="Searching GitHub..."
        emptyTitle={view.emptyTitle}
        emptyHint={view.emptyHint}
        error={view.error}
        onSelectIndex={onSelectIndex}
      />
      <LocationField
        hostId={hostId}
        value={location}
        suggestedDirectories={suggestedDirectories}
        previewPath={view.previewPath}
        disabled={disabled}
        onChange={onLocationChange}
      />
    </div>
  );
}
