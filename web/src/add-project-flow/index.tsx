import { useCallback, useEffect, useMemo, useRef, useState, type ReactElement } from "react";
import { ChevronDown, Folder, FolderPlus, Github, Plus, Server } from "lucide-react";
import { router } from "@/platform/navigation";
import { AdaptiveModalSheet } from "@/widgets/adaptive-modal-sheet";
import { Combobox, ComboboxItem, type ComboboxOption } from "@/widgets/combobox";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";
import { Shortcut } from "@/widgets/shortcut";
import {
  useHardwareKeyboardPresent,
  useKeyboardShortcutsAvailable,
} from "@/lib/keyboard-availability";
import { getShortcutOs } from "@/lib/shortcut-platform";
import type { AddProjectFlowRequest } from "@/add-project-flow/add-project-flow-store";
import { useAddProjectFlowStore } from "@/add-project-flow/add-project-flow-store";
import { useSessionStore } from "@/stores/session-store";
import { useRecommendedProjectPaths } from "@/stores/session-store-hooks";
import { buildSettingsAddHostRoute } from "@/utils/host-routes";
import { CloneTab, useCloneTab } from "./clone-tab";
import { ExistingTab, useExistingTab } from "./existing-tab";
import { focusedControlOwnsEnter } from "./focused-control";
import {
  applyAvailableAddProjectHosts,
  browseProjectFolder,
  currentAddProjectHost,
  moveAddProjectActiveIndex,
  openAddProjectFlow,
  resolveAddProjectKey,
  selectAddProjectHost,
  selectAddProjectRow,
  selectAddProjectTab,
  selectableAddProjectHosts,
  setAddProjectLocation,
  setAddProjectQuery,
  setNewFolderName,
  type AddProjectFlowState,
  type AddProjectHost,
  type AddProjectTab,
  type BrowseFolder,
} from "./model";
import { NewFolderTab, useNewFolderTab } from "./new-folder-tab";
import { buildSuggestedParentDirectories, defaultProjectLocation } from "./options";
import { useAddProjectActions } from "./use-add-project-actions";
import { useAddProjectHosts } from "./use-add-project-hosts";

interface AddProjectFlowProps {
  request: AddProjectFlowRequest;
  onClose: () => void;
}

const EMPTY_PATHS: string[] = [];
const EMPTY_RESULT_ROWS: readonly { id: string }[] = [];
const HOST_LEADING_ICON = <Server className="size-3.5 text-muted-foreground" />;
const ADD_HOST_LEADING_ICON = <Plus className="size-3.5 text-muted-foreground" />;
const NAVIGATION_HINT_KEYS = ["Up", "Down"];
const SELECT_HINT_KEYS = ["Enter"];
const ESCAPE_HINT_KEYS = ["Esc"];
const HANDLE_KEYS = ["1", "2", "3", "ArrowDown", "ArrowUp", "Enter"];

const TAB_TEST_IDS: Record<AddProjectTab, string> = {
  existing: "add-project-flow-tab-existing",
  clone: "add-project-flow-tab-clone",
  "new-folder": "add-project-flow-tab-new-folder",
};

function HostPill({
  host,
  onlineHosts,
  selectableHosts,
  disabled,
  onSelectHost,
  onAddHost,
}: {
  host: AddProjectHost | null;
  onlineHosts: readonly AddProjectHost[];
  selectableHosts: readonly AddProjectHost[];
  disabled: boolean;
  onSelectHost: (hostId: string) => void;
  onAddHost: () => void;
}): ReactElement | null {
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const [open, setOpen] = useState(false);

  const options = useMemo<ComboboxOption[]>(
    () =>
      selectableHosts.map((choice) => ({
        id: choice.serverId,
        label: choice.label,
        description: choice.online ? undefined : "Offline",
      })),
    [selectableHosts],
  );

  const renderOption = useCallback(
    ({ option, selected }: { option: ComboboxOption; selected: boolean }) => (
      <ComboboxItem
        label={option.label}
        description={option.description}
        leadingSlot={HOST_LEADING_ICON}
        selected={selected}
        disabled={option.description === "Offline"}
        testID={`add-project-flow-host-${option.id}`}
      />
    ),
    [],
  );

  const handleOpen = useCallback(() => {
    setOpen(true);
  }, []);

  const handleAddHost = useCallback(() => {
    setOpen(false);
    onAddHost();
  }, [onAddHost]);

  const footer = useMemo(
    () => (
      <ComboboxItem
        label="Add host"
        leadingSlot={ADD_HOST_LEADING_ICON}
        onPress={handleAddHost}
        testID="add-project-flow-add-host"
      />
    ),
    [handleAddHost],
  );

  if (onlineHosts.length === 0) {
    return (
      <Button
        variant="secondary"
        size="xs"
        disabled={disabled}
        onClick={onAddHost}
        data-testid="add-project-flow-add-host"
      >
        <Plus className="size-3" />
        Add host
      </Button>
    );
  }

  if (selectableHosts.length <= 1 || !host) return null;

  return (
    <>
      <Button
        ref={triggerRef}
        variant="ghost"
        size="xs"
        disabled={disabled}
        onClick={handleOpen}
        aria-label={`Host: ${host.label}`}
        data-testid="add-project-flow-host-trigger"
        className="gap-1.5 text-muted-foreground"
      >
        <Server className="size-3.5" />
        <span className="max-w-36 truncate">{host.label}</span>
        <ChevronDown className="size-3.5" />
      </Button>
      <Combobox
        open={open}
        onOpenChange={setOpen}
        anchorRef={triggerRef}
        options={options}
        value={host.serverId}
        onSelect={onSelectHost}
        searchable={false}
        title="Host"
        desktopPlacement="bottom-end"
        desktopMinWidth={220}
        renderOption={renderOption}
        footer={footer}
      />
    </>
  );
}

export function AddProjectFlow({ request, onClose }: AddProjectFlowProps): ReactElement {
  const showKeyboardHints = useKeyboardShortcutsAvailable();
  const hardwareKeyboardPresent = useHardwareKeyboardPresent();
  const appleModifiers = getShortcutOs() === "mac";
  const availableHosts = useAddProjectHosts();
  const lastLocationByHost = useAddProjectFlowStore((store) => store.lastLocationByHost);

  const [state, setState] = useState<AddProjectFlowState>(() =>
    openAddProjectFlow({
      hosts: availableHosts,
      preferredHostId: request.preferredHostId,
    }),
  );

  useEffect(() => {
    setState((current) => applyAvailableAddProjectHosts(current, availableHosts));
  }, [availableHosts]);

  const host = currentAddProjectHost(state);
  const hostId = host?.serverId ?? null;
  const onlineHosts = useMemo(
    () => state.hosts.filter((candidate) => candidate.online),
    [state.hosts],
  );
  const selectableHosts = useMemo(() => selectableAddProjectHosts(state), [state]);

  const recommendedPaths = useRecommendedProjectPaths(hostId);
  const projectsMap = useSessionStore((store) =>
    hostId ? store.sessions[hostId]?.projects : undefined,
  );
  const projectPaths = useMemo(() => {
    if (!projectsMap) return EMPTY_PATHS;
    return Array.from(projectsMap.values(), (project) => project.projectRootPath);
  }, [projectsMap]);
  const suggestedDirectories = useMemo(
    () => buildSuggestedParentDirectories([...projectPaths, ...recommendedPaths]),
    [projectPaths, recommendedPaths],
  );
  const defaultLocation = useMemo(
    () =>
      defaultProjectLocation({
        remembered: hostId ? lastLocationByHost[hostId] : undefined,
        projectPaths,
      }),
    [hostId, lastLocationByHost, projectPaths],
  );
  const cloneLocation = state.clone.location ?? defaultLocation;
  const newFolderLocation = state.newFolder.location ?? defaultLocation;

  const actions = useAddProjectActions({ hostId, setState, onClose });

  const existingView = useExistingTab({
    host,
    query: state.existing.query,
    selectedId: state.existing.selectedId,
    projectPaths,
    tree: state.tree,
    visible: state.tab === "existing",
    openPath: actions.openPath,
  });
  const cloneView = useCloneTab({
    host,
    query: state.clone.query,
    location: cloneLocation,
    selectedId: state.clone.selectedId,
    cloneRepository: actions.cloneRepository,
  });
  const newFolderView = useNewFolderTab({
    host,
    name: state.newFolder.name,
    location: newFolderLocation,
    createDirectory: actions.createDirectory,
  });

  let activeView: typeof existingView | typeof cloneView | typeof newFolderView = newFolderView;
  let activeRows: readonly { id: string }[] = EMPTY_RESULT_ROWS;
  if (state.tab === "existing") {
    activeView = existingView;
    activeRows = existingView.rows;
  } else if (state.tab === "clone") {
    activeView = cloneView;
    activeRows = cloneView.rows;
  }
  const isSubmitting = state.submission.status === "submitting";
  const submissionError =
    state.submission.status === "failed" && state.submission.tab === state.tab
      ? state.submission.message
      : null;

  const inputRef = useRef<HTMLInputElement | null>(null);
  useEffect(() => {
    if (!hardwareKeyboardPresent) return;
    const timer = window.setTimeout(() => {
      inputRef.current?.focus();
    }, 0);
    return () => window.clearTimeout(timer);
  }, [hardwareKeyboardPresent, state.tab]);

  const handleSelectTab = useCallback((tab: string) => {
    if (tab === "existing" || tab === "clone" || tab === "new-folder") {
      setState((current) => selectAddProjectTab(current, tab));
    }
  }, []);
  const handleSelectHost = useCallback((nextHostId: string) => {
    setState((current) => selectAddProjectHost(current, nextHostId));
  }, []);
  const handleQueryChange = useCallback((query: string) => {
    setState((current) => setAddProjectQuery(current, query));
  }, []);
  const handleNameChange = useCallback((name: string) => {
    setState((current) => setNewFolderName(current, name));
  }, []);
  const handleLocationChange = useCallback((location: string) => {
    setState((current) => setAddProjectLocation(current, location));
  }, []);
  const handleSelectIndex = useCallback(
    (index: number) => {
      const row = activeRows[index];
      if (!row) return;
      setState((current) => selectAddProjectRow(current, row.id));
    },
    [activeRows],
  );
  const handleAddHost = useCallback(() => {
    onClose();
    void router.push(buildSettingsAddHostRoute(Date.now()));
  }, [onClose]);
  const handleBrowse = useCallback<BrowseFolder>((path, action) => {
    setState((current) => browseProjectFolder(current, path, action));
  }, []);

  const handleKeyDown = useCallback(
    (event: KeyboardEvent): boolean => {
      const command = resolveAddProjectKey(event, appleModifiers);
      if (!command) return false;
      if (command.kind === "tab") {
        setState((current) => selectAddProjectTab(current, command.tab));
        return true;
      }
      if (command.kind === "move") {
        if (isSubmitting || activeRows.length === 0) return false;
        const nextIndex = moveAddProjectActiveIndex(
          activeView.activeIndex,
          activeRows.length,
          command.direction,
        );
        const nextRow = activeRows[nextIndex];
        if (!nextRow) return false;
        setState((current) => selectAddProjectRow(current, nextRow.id));
        return true;
      }
      if (focusedControlOwnsEnter()) return false;
      if (!isSubmitting && activeView.canSubmit) {
        activeView.submit();
      }
      return true;
    },
    [activeRows, activeView, appleModifiers, isSubmitting],
  );

  const keyboard = useMemo(
    () => ({ keys: HANDLE_KEYS, onKeyDown: handleKeyDown }),
    [handleKeyDown],
  );

  const header = useMemo(
    () => ({
      title: "Add project",
      titleTestID: "add-project-flow-title",
      actions: (
        <HostPill
          host={host}
          onlineHosts={onlineHosts}
          selectableHosts={selectableHosts}
          disabled={isSubmitting}
          onSelectHost={handleSelectHost}
          onAddHost={handleAddHost}
        />
      ),
    }),
    [handleAddHost, handleSelectHost, host, isSubmitting, onlineHosts, selectableHosts],
  );

  let tabBody: ReactElement;
  if (state.tab === "existing") {
    tabBody = (
      <ExistingTab
        view={existingView}
        query={state.existing.query}
        disabled={isSubmitting}
        inputRef={inputRef}
        onQueryChange={handleQueryChange}
        onSelectIndex={handleSelectIndex}
        onBrowse={handleBrowse}
      />
    );
  } else if (state.tab === "clone") {
    tabBody = (
      <CloneTab
        hostId={hostId}
        view={cloneView}
        query={state.clone.query}
        location={cloneLocation}
        suggestedDirectories={suggestedDirectories}
        disabled={isSubmitting}
        inputRef={inputRef}
        onQueryChange={handleQueryChange}
        onLocationChange={handleLocationChange}
        onSelectIndex={handleSelectIndex}
      />
    );
  } else {
    tabBody = (
      <NewFolderTab
        hostId={hostId}
        view={newFolderView}
        name={state.newFolder.name}
        location={newFolderLocation}
        suggestedDirectories={suggestedDirectories}
        disabled={isSubmitting}
        inputRef={inputRef}
        onNameChange={handleNameChange}
        onLocationChange={handleLocationChange}
        onSubmit={newFolderView.submit}
      />
    );
  }

  const footer = useMemo(
    () => (
      <div className="flex w-full flex-col gap-2.5" data-testid="add-project-flow-footer">
        {submissionError ? (
          <span className="text-xs text-destructive" data-testid="add-project-flow-error">
            {submissionError}
          </span>
        ) : null}
        <div className="flex items-center justify-between gap-3">
          {showKeyboardHints ? (
            <div className="flex flex-wrap items-center gap-3">
              {state.tab !== "new-folder" ? (
                <div className="flex items-center gap-1.5">
                  <Shortcut keys={NAVIGATION_HINT_KEYS} />
                  <span className="text-xs text-muted-foreground">Navigate</span>
                </div>
              ) : null}
              <div className="flex items-center gap-1.5">
                <Shortcut keys={SELECT_HINT_KEYS} />
                <span className="text-xs text-muted-foreground">{activeView.submitLabel}</span>
              </div>
              <div className="flex items-center gap-1.5">
                <Shortcut keys={ESCAPE_HINT_KEYS} />
                <span className="text-xs text-muted-foreground">Close</span>
              </div>
            </div>
          ) : (
            <div />
          )}
          <div className="flex items-center gap-2">
            <Button variant="ghost" size="sm" onClick={onClose}>
              Cancel
            </Button>
            <Button
              variant="default"
              size="sm"
              onClick={activeView.submit}
              disabled={isSubmitting || !activeView.canSubmit}
              data-testid="add-project-flow-submit"
            >
              {isSubmitting ? (
                <Spinner className="size-3.5" data-testid="add-project-flow-progress" />
              ) : null}
              {activeView.submitLabel}
            </Button>
          </div>
        </div>
      </div>
    ),
    [
      activeView.canSubmit,
      activeView.submit,
      activeView.submitLabel,
      isSubmitting,
      onClose,
      showKeyboardHints,
      state.tab,
      submissionError,
    ],
  );

  return (
    <AdaptiveModalSheet
      visible
      onClose={onClose}
      header={header}
      footer={footer}
      keyboard={keyboard}
      desktopMaxWidth={560}
      scrollable={false}
      testID="add-project-flow"
    >
      <div className="flex flex-col gap-3">
        <Tabs value={state.tab} onValueChange={handleSelectTab}>
          <TabsList className="grid w-full grid-cols-3" aria-label="Add project method">
            <TabsTrigger
              value="existing"
              disabled={isSubmitting}
              data-testid={TAB_TEST_IDS.existing}
              className="gap-1.5"
            >
              <Folder className="size-3.5" />
              Existing
            </TabsTrigger>
            <TabsTrigger
              value="clone"
              disabled={isSubmitting}
              data-testid={TAB_TEST_IDS.clone}
              className="gap-1.5"
            >
              <Github className="size-3.5" />
              Clone
            </TabsTrigger>
            <TabsTrigger
              value="new-folder"
              disabled={isSubmitting}
              data-testid={TAB_TEST_IDS["new-folder"]}
              className="gap-1.5"
            >
              <FolderPlus className="size-3.5" />
              New folder
            </TabsTrigger>
          </TabsList>
        </Tabs>

        {tabBody}
      </div>
    </AdaptiveModalSheet>
  );
}
