// Port of archive/expo-app:packages/app/src/projects/project-settings-screen.tsx: one project's settings, scripts and their edit modal; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/project-settings-screen.py; edit it directly.
import { useCallback, useEffect, useMemo, useRef, useState, type ChangeEvent } from "react";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/ui/alert";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { router, type Href } from "@/platform/navigation";
import { useFocusEffect } from "@/platform/route-focus";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowLeft,
  X,
  ArrowUpRight,
  CircleAlert,
  MoreVertical,
  Pencil,
  Plus,
  TriangleAlert,
} from "lucide-react";
import { ProjectIconView } from "@/projects/project-icon-view";
import { confirmProjectRemoval, removalProblem } from "@/projects/project-removal-confirmation";
import { canRemoveProjectInSettings, removeProjectFromHosts } from "@/projects/project-remove";
import type {
  AgentSkillsStatus,
  BySpaceConfigRaw,
  BySpaceConfigRevision,
  ProjectConfigRpcError,
} from "@/protocol/messages";
import type { AgentClient, WorkspaceGitClient } from "@/daemon/daemon-connection";
import { Button } from "@/ui/button";
import {
  InfoHoverCard,
  InfoHoverCardContent,
  InfoHoverCardTrigger,
} from "@/widgets/info-hover-card";
import { Spinner } from "@/ui/spinner";
import { Switch } from "@/ui/switch";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { ProjectEditSheet } from "@/projects/project-edit-sheet";
import { SettingsTextArea } from "@/widgets/settings-textarea";
import { SelectField } from "@/widgets/select-field";
import { SettingsGroup } from "@/widgets/settings-group";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { persistAppSettings, useSettings } from "@/hooks/use-settings";
import { useProjects } from "@/hooks/use-projects";
import type { ProjectEditFormSnapshot } from "@/projects/edit-form";
import { useProjectIcons } from "@/projects/icons";
import { createProjectIconTarget } from "@/projects/icon-target";
import {
  getHostRuntimeStore,
  useHostRuntimeConnection,
  useHostRuntimeIsConnected,
  useHostRuntimeSnapshot,
  useHosts,
} from "@/runtime/host-runtime";
import { buildNewWorkspaceDraftKey, generateDraftId } from "@/stores/draft-keys";
import { useDraftStore } from "@/stores/draft-store";
import { useSessionStore } from "@/stores/session-store";
import { useToast } from "@/contexts/toast-context";
import { confirmDialog } from "@/utils/confirm-dialog";
import {
  applyDraftToConfig,
  configToDraft,
  METADATA_PROMPT_KEYS,
  type LifecycleOriginalKind,
  type MetadataPromptKey,
  type ProjectConfigDraft,
  type ProjectScriptDraft,
} from "@/projects/project-config-form";
import {
  getProjectHostEntry,
  getProjectSummaryForHostProject,
  type ProjectHostEntry,
  type ProjectSummary,
} from "@/utils/projects";
import { buildNewWorkspaceRoute } from "@/utils/host-routes";
import { Input } from "@/ui/input";
import { Textarea } from "@/ui/textarea";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { keepFocusElsewhere } from "@/platform/menu-focus";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";

const SCRIPT_SERVICE_TYPE = "service";

const ICON_SIZE = 14;

interface MetadataPromptField {
  titleKey: string;
  placeholderKey: string;
  sectionTestID: string;
  inputTestID: string;
}

const METADATA_PROMPT_FIELDS: Record<MetadataPromptKey, MetadataPromptField> = {
  branchName: {
    titleKey: "settings.project.metadata.branchName",
    placeholderKey: "settings.project.metadata.branchNamePlaceholder",
    sectionTestID: "metadata-prompt-branch-name-section",
    inputTestID: "metadata-prompt-branch-name-input",
  },
  commitMessage: {
    titleKey: "settings.project.metadata.commitMessage",
    placeholderKey: "settings.project.metadata.commitMessagePlaceholder",
    sectionTestID: "metadata-prompt-commit-message-section",
    inputTestID: "metadata-prompt-commit-message-input",
  },
  pullRequest: {
    titleKey: "settings.project.metadata.pullRequest",
    placeholderKey: "settings.project.metadata.pullRequestPlaceholder",
    sectionTestID: "metadata-prompt-pull-request-section",
    inputTestID: "metadata-prompt-pull-request-input",
  },
};

const WORKTREE_DOCS_URL = "https://github.com/ByteTrue/byspace/blob/main/public-docs/worktrees.md";
const PROJECT_SETUP_SKILL_NAME = "byspace-project-setup";

type ReadProjectConfigData = Awaited<ReturnType<WorkspaceGitClient["readProjectConfig"]>>;

interface ProjectSettingsConnection {
  workspaceGit: Pick<
    WorkspaceGitClient,
    "readProjectConfig" | "writeProjectConfig" | "renameProject" | "setProjectIcon"
  >;
  agent: Pick<
    AgentClient,
    "getAgentSkillsStatus" | "saveAgentSkillsSelection" | "reconcileAgentSkills"
  >;
}

export interface ProjectSettingsScreenProps {
  serverId: string;
  projectId: string;
  onBackToProjects: () => void;
  showBackToProjects: boolean;
}

interface ActiveProjectTarget {
  key: string;
  project: ProjectSummary;
  selectedHost: ProjectHostEntry;
  connection: ProjectSettingsConnection;
}

export default function ProjectSettingsScreen({
  serverId,
  projectId,
  onBackToProjects,
  showBackToProjects,
}: ProjectSettingsScreenProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const toast = useToast();
  const hosts = useHosts();
  const { projects } = useProjects();
  const project = useMemo(
    () => getProjectSummaryForHostProject(projects, serverId, projectId),
    [projectId, projects, serverId],
  );
  const selectedHost = getProjectHostEntry(project, serverId, projectId);
  const selectedSnapshot = useHostRuntimeSnapshot(serverId);
  const permissions = useSessionStore((state) => state.sessions[serverId]?.serverInfo?.permissions);
  const isHostGone =
    Boolean(serverId) &&
    (selectedSnapshot?.connectionStatus === "offline" ||
      selectedSnapshot?.connectionStatus === "error");

  const connection = useHostRuntimeConnection(serverId);
  const canEdit =
    selectedHost?.isOnline === true &&
    selectedHost.serverId.trim().length > 0 &&
    selectedHost.repoRoot.trim().length > 0;
  const targetKey = `${serverId}:${projectId}`;
  const liveTarget = useMemo<ActiveProjectTarget | null>(
    () =>
      project && selectedHost && connection && canEdit
        ? { key: targetKey, project, selectedHost, connection }
        : null,
    [canEdit, connection, project, selectedHost, targetKey],
  );

  // Hold the current target while removal is in flight or unwinding so a live
  // project-removal broadcast does not flash NoEditableTarget before navigation settles.
  const [removalHold, setRemovalHold] = useState<{
    target: ActiveProjectTarget;
    done: boolean;
  } | null>(null);
  const [isRemoving, setIsRemoving] = useState(false);
  const removingRef = useRef(false);

  const heldTarget = removalHold?.target.key === targetKey ? removalHold : null;
  const shownTarget = liveTarget ?? heldTarget?.target ?? null;

  const canRemoveProject =
    shownTarget !== null && canRemoveProjectInSettings(shownTarget.project.viewKey, permissions);

  const handleRemoveProject = useCallback(() => {
    if (removingRef.current || !liveTarget || !canRemoveProject) return;
    const captured = liveTarget;
    removingRef.current = true;
    setIsRemoving(true);
    setRemovalHold({ target: captured, done: false });
    const hostName = (id: string) => hosts.find((host) => host.serverId === id)?.label ?? id;

    void (async () => {
      try {
        const outcome = await removeProjectFromHosts({
          targets: [
            {
              serverId: captured.selectedHost.serverId,
              projectId: captured.selectedHost.projectId,
            },
          ],
          confirm: confirmProjectRemoval(captured.selectedHost.projectName, hostName),
          getDaemonConnection: (id) => getHostRuntimeStore().getDaemonConnection(id),
        });
        const problem = removalProblem(outcome, hostName);
        if (problem) toast.error(problem);
        if (outcome.kind === "removed" || outcome.kind === "incomplete") {
          setRemovalHold((current) =>
            current?.target.key === captured.key ? { target: captured, done: true } : current,
          );
          void queryClient.invalidateQueries({ queryKey: ["projects"] });
          onBackToProjects();
        } else {
          setRemovalHold((current) => (current?.target.key === captured.key ? null : current));
        }
      } catch (error) {
        setRemovalHold((current) => (current?.target.key === captured.key ? null : current));
        toast.error(
          error instanceof Error ? error.message : t("sidebar.project.toasts.removeFailed"),
        );
      } finally {
        removingRef.current = false;
        setIsRemoving(false);
      }
    })();
  }, [canRemoveProject, hosts, liveTarget, onBackToProjects, queryClient, t, toast]);

  if (!shownTarget) {
    return (
      <NoEditableTarget
        onBackToProjects={onBackToProjects}
        showBackToProjects={showBackToProjects}
      />
    );
  }

  return (
    <ProjectSettingsBody
      project={shownTarget.project}
      selectedHost={shownTarget.selectedHost}
      connection={shownTarget.connection}
      isHostGone={isHostGone}
      canRemoveProject={canRemoveProject}
      isRemoving={isRemoving || Boolean(heldTarget?.done)}
      onRemoveProject={handleRemoveProject}
      onBackToProjects={onBackToProjects}
      showBackToProjects={showBackToProjects}
    />
  );
}

const AUTOMATIC_HOST_VALUE = "";

/**
 * Persist one app-settings payload, reporting failure through console + toast. Shared by the
 * three project-preference sections; callers build their payload and own their copy keys.
 */
function useProjectRecordPersist() {
  const toast = useToast();
  return useCallback(
    async (input: {
      payload: Parameters<typeof persistAppSettings>[0];
      saveFailedText: string;
      logLabel: string;
    }) => {
      try {
        await persistAppSettings(input.payload);
      } catch (err) {
        console.error(`[ProjectSettings] Failed to save ${input.logLabel}:`, err);
        toast.error(input.saveFailedText);
      }
    },
    [toast],
  );
}

/**
 * App-side preference (not host config): which host "New workspace" preselects for this
 * project. Shown only when the project exists on more than one host — with one host there is
 * nothing to choose. Lives above the host-config groups so it renders even when reading the
 * host config fails.
 */
function DefaultHostSection({ project }: { project: ProjectSummary }) {
  const { t } = useTranslation();
  const persistRecord = useProjectRecordPersist();
  const defaultHostByProject = useSettings((settings) => settings.defaultHostByProject);
  const pinnedServerId = defaultHostByProject[project.viewKey] ?? AUTOMATIC_HOST_VALUE;

  const options = useMemo(
    () => [
      {
        id: "automatic",
        value: AUTOMATIC_HOST_VALUE,
        label: t("settings.project.defaultHost.automatic"),
      },
      ...project.hosts.map((host) => ({
        id: host.serverId,
        value: host.serverId,
        label: host.serverName,
      })),
    ],
    [project.hosts, t],
  );

  const handleChange = useCallback(
    (value: string) => {
      void (async () => {
        const next = { ...defaultHostByProject };
        if (value === AUTOMATIC_HOST_VALUE) {
          delete next[project.viewKey];
        } else {
          next[project.viewKey] = value;
        }
        await persistRecord({
          payload: { defaultHostByProject: next },
          saveFailedText: t("settings.project.defaultHost.saveFailed"),
          logLabel: "the default host pin",
        });
      })();
    },
    [defaultHostByProject, persistRecord, project.viewKey, t],
  );

  const selectedOption = options.find((option) => option.value === pinnedServerId) ?? null;
  // oxlint wants the object prop memoized, not rebuilt on every render.
  const selectedDisplay = useMemo(
    () => (selectedOption ? { label: selectedOption.label } : null),
    [selectedOption],
  );

  return (
    <SettingsSection
      title={t("settings.project.defaultHost.label")}
      info={t("settings.project.defaultHost.hint")}
      testID="default-host-section"
    >
      <ItemGroup data-testid="default-host-card">
        <SelectField<string>
          label={t("settings.project.defaultHost.label")}
          value={pinnedServerId}
          selectedDisplay={selectedDisplay}
          options={options}
          onChange={handleChange}
          placeholder={t("settings.project.defaultHost.automatic")}
          emptyText={t("settings.project.defaultHost.automatic")}
          field={false}
          testID="default-host-field"
          triggerTestID="default-host-trigger"
        />
      </ItemGroup>
    </SettingsSection>
  );
}

/**
 * App-side preference (issue 068): which isolation mode "New workspace" preselects for this
 * project — local directory or a new worktree. Automatic defers to the remembered global
 * choice; an unsupported host falls back to local at creation time regardless of the pin.
 */
function DefaultIsolationSection({ project }: { project: ProjectSummary }) {
  const { t } = useTranslation();
  const persistRecord = useProjectRecordPersist();
  const isolationByProject = useSettings((settings) => settings.newWorkspaceIsolationByProject);
  const pinnedIsolation = isolationByProject[project.viewKey] ?? AUTOMATIC_HOST_VALUE;

  const options = useMemo(
    () => [
      {
        id: AUTOMATIC_HOST_VALUE,
        value: AUTOMATIC_HOST_VALUE,
        label: t("settings.project.defaultIsolation.automatic"),
      },
      { id: "local", value: "local", label: t("newWorkspace.isolation.local") },
      {
        id: "worktree",
        value: "worktree",
        label: t("newWorkspace.isolation.worktree"),
      },
    ],
    [t],
  );

  const selectedOption = options.find((option) => option.value === pinnedIsolation) ?? null;
  // oxlint wants the object prop memoized, not rebuilt on every render.
  const selectedDisplay = useMemo(
    () => (selectedOption ? { label: selectedOption.label } : null),
    [selectedOption],
  );

  const handleChange = useCallback(
    (value: string) => {
      void (async () => {
        const next = { ...isolationByProject };
        if (value === AUTOMATIC_HOST_VALUE) {
          delete next[project.viewKey];
        } else {
          next[project.viewKey] = value === "worktree" ? "worktree" : "local";
        }
        await persistRecord({
          payload: { newWorkspaceIsolationByProject: next },
          saveFailedText: t("settings.project.defaultIsolation.saveFailed"),
          logLabel: "the default isolation",
        });
      })();
    },
    [isolationByProject, persistRecord, project.viewKey, t],
  );

  return (
    <SettingsSection
      title={t("settings.project.defaultIsolation.label")}
      info={t("settings.project.defaultIsolation.hint")}
      testID="default-isolation-section"
    >
      <ItemGroup data-testid="default-isolation-card">
        <SelectField<string>
          label={t("settings.project.defaultIsolation.label")}
          value={pinnedIsolation}
          selectedDisplay={selectedDisplay}
          options={options}
          onChange={handleChange}
          placeholder={t("settings.project.defaultIsolation.automatic")}
          emptyText={t("settings.project.defaultIsolation.automatic")}
          field={false}
          testID="default-isolation-field"
          triggerTestID="default-isolation-trigger"
        />
      </ItemGroup>
    </SettingsSection>
  );
}

/**
 * App-side preference (issue 068): the branch new worktrees of this project start from.
 * Branch options come from the host the workspace would be created on — the pinned host
 * when one is set, else the first host carrying the project. A pin whose branch is gone
 * falls back to the checkout's own default when the workspace is created.
 */
function DefaultBaseBranchSection({ project }: { project: ProjectSummary }) {
  const { t } = useTranslation();
  const persistRecord = useProjectRecordPersist();
  const defaultHostByProject = useSettings((settings) => settings.defaultHostByProject);
  const branchByProject = useSettings((settings) => settings.defaultBaseBranchByProject);
  const pinnedBranch = branchByProject[project.viewKey] ?? AUTOMATIC_HOST_VALUE;

  const targetHost = useMemo(
    () =>
      project.hosts.find((host) => host.serverId === defaultHostByProject[project.viewKey]) ??
      project.hosts[0] ??
      null,
    [defaultHostByProject, project.hosts, project.viewKey],
  );
  const serverId = targetHost?.serverId ?? "";
  const connection = useHostRuntimeConnection(serverId)?.workspaceGit ?? null;
  const isConnected = useHostRuntimeIsConnected(serverId);

  const branchesQuery = useQuery({
    queryKey: ["project-default-base-branches", serverId, targetHost?.repoRoot],
    queryFn: async () => {
      if (!connection || !targetHost) {
        throw new Error("Host is not available");
      }
      return connection.getBranchSuggestions({ cwd: targetHost.repoRoot, limit: 50 });
    },
    enabled: Boolean(connection) && isConnected && Boolean(targetHost?.repoRoot),
    staleTime: 15_000,
  });

  const branchNames = useMemo(() => {
    const details = branchesQuery.data?.branchDetails;
    if (details && details.length > 0) {
      return [...new Set(details.map((detail) => detail.name))];
    }
    return branchesQuery.data?.branches ?? [];
  }, [branchesQuery.data]);

  const options = useMemo(
    () => [
      {
        id: AUTOMATIC_HOST_VALUE,
        value: AUTOMATIC_HOST_VALUE,
        label: t("settings.project.defaultBaseBranch.automatic"),
      },
      ...branchNames.map((name) => ({ id: name, value: name, label: name })),
    ],
    [branchNames, t],
  );

  const selectedOption = options.find((option) => option.value === pinnedBranch) ?? null;
  // oxlint wants the object prop memoized, not rebuilt on every render.
  const selectedDisplay = useMemo(
    () => (selectedOption ? { label: selectedOption.label } : null),
    [selectedOption],
  );

  const handleChange = useCallback(
    (value: string) => {
      void (async () => {
        const next = { ...branchByProject };
        if (value === AUTOMATIC_HOST_VALUE) {
          delete next[project.viewKey];
        } else {
          next[project.viewKey] = value;
        }
        await persistRecord({
          payload: { defaultBaseBranchByProject: next },
          saveFailedText: t("settings.project.defaultBaseBranch.saveFailed"),
          logLabel: "the default base branch",
        });
      })();
    },
    [branchByProject, persistRecord, project.viewKey, t],
  );

  return (
    <SettingsSection
      title={t("settings.project.defaultBaseBranch.label")}
      info={t("settings.project.defaultBaseBranch.hint")}
      testID="default-base-branch-section"
    >
      <ItemGroup data-testid="default-base-branch-card">
        <SelectField<string>
          label={t("settings.project.defaultBaseBranch.label")}
          value={pinnedBranch}
          selectedDisplay={selectedDisplay}
          options={options}
          onChange={handleChange}
          placeholder={t("settings.project.defaultBaseBranch.automatic")}
          emptyText={t("settings.project.defaultBaseBranch.automatic")}
          field={false}
          testID="default-base-branch-field"
          triggerTestID="default-base-branch-trigger"
        />
      </ItemGroup>
    </SettingsSection>
  );
}

function NoEditableTarget({
  onBackToProjects,
  showBackToProjects,
}: {
  onBackToProjects: () => void;
  showBackToProjects: boolean;
}) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col items-start gap-3 p-4">
      {showBackToProjects ? <BackToProjectsButton onPress={onBackToProjects} /> : null}
      <span className="text-sm leading-[normal] text-muted-foreground">
        {t("settings.project.noEditableTarget")}
      </span>
      {showBackToProjects ? (
        <Button
          data-testid="project-settings-back-button"
          onClick={onBackToProjects}
          variant="secondary"
        >
          {t("settings.project.backToProjects")}
        </Button>
      ) : null}
    </div>
  );
}

function BackToProjectsButton({ onPress }: { onPress: () => void }) {
  const { t } = useTranslation();
  return (
    <Button
      data-testid="project-settings-back-link"
      aria-label={t("settings.project.backToProjects")}
      onClick={onPress}
      variant="ghost"
      size="sm"
      className="self-start px-0"
    >
      <ArrowLeft data-icon="inline-start" />
      {t("settings.project.backToProjects")}
    </Button>
  );
}

interface ProjectSettingsBodyProps {
  project: ProjectSummary;
  selectedHost: ProjectHostEntry;
  connection: ProjectSettingsConnection;
  isHostGone: boolean;
  canRemoveProject: boolean;
  isRemoving: boolean;
  onRemoveProject: () => void;
  onBackToProjects: () => void;
  showBackToProjects: boolean;
}

function ProjectSettingsBody({
  project,
  selectedHost,
  connection,
  isHostGone,
  canRemoveProject,
  isRemoving,
  onRemoveProject,
  onBackToProjects,
  showBackToProjects,
}: ProjectSettingsBodyProps) {
  const { t } = useTranslation();
  const [isEditSheetOpen, setIsEditSheetOpen] = useState(false);
  const [editSessionId, setEditSessionId] = useState(0);
  const openEditSheet = useCallback(() => {
    setEditSessionId((id) => id + 1);
    setIsEditSheetOpen(true);
  }, []);
  const closeEditSheet = useCallback(() => setIsEditSheetOpen(false), []);
  const queryKey = useMemo(
    () => ["project-config", selectedHost.serverId, selectedHost.repoRoot] as const,
    [selectedHost.serverId, selectedHost.repoRoot],
  );

  const readQuery = useQuery({
    queryKey,
    queryFn: () => connection.workspaceGit.readProjectConfig(selectedHost.repoRoot),
    retry: false,
  });
  const refetchProjectConfig = readQuery.refetch;
  useFocusEffect(
    useCallback(() => {
      void refetchProjectConfig();
    }, [refetchProjectConfig]),
  );

  const data = readQuery.data;
  const customIconRevision = selectedHost.customIconRevision ?? null;
  const projectIconTargets = useMemo(() => {
    const target = createProjectIconTarget({
      projectViewKey: project.viewKey,
      placement: { ...selectedHost, iconWorkingDir: selectedHost.repoRoot },
    });
    return target ? [target] : [];
  }, [project.viewKey, selectedHost]);
  const projectIcons = useProjectIcons({ projects: projectIconTargets });
  const projectIconDataUri = projectIcons.get(project.viewKey) ?? null;
  const editSnapshot = useMemo<ProjectEditFormSnapshot>(
    () => ({
      projectName: selectedHost.projectName,
      projectCustomName: selectedHost.projectCustomName,
      hasCustomIcon: customIconRevision !== null,
      currentIconDataUri: projectIconDataUri,
    }),
    [
      customIconRevision,
      projectIconDataUri,
      selectedHost.projectCustomName,
      selectedHost.projectName,
    ],
  );
  const loadedConfig: BySpaceConfigRaw | null = data?.ok ? (data.config ?? {}) : null;
  const loadedRevision: BySpaceConfigRevision | null = data?.ok ? data.revision : null;
  const hasUncommittedWorktreeSetupChanges =
    data?.ok === true && data.hasUncommittedWorktreeSetupChanges === true;
  const readError: ProjectConfigRpcError | null = data && !data.ok ? data.error : null;

  const handleReload = useCallback(() => {
    void readQuery.refetch();
  }, [readQuery]);

  return (
    <div role="main" className="flex flex-col gap-2">
      <div className="mb-4 flex flex-col gap-2">
        <div className="flex flex-row items-center gap-3">
          <ProjectTitleIcon
            iconDataUri={projectIconDataUri}
            projectName={selectedHost.projectName}
            projectViewKey={project.viewKey}
          />
          <span
            data-testid="project-settings-title"
            className="shrink truncate text-[26px] leading-8 font-normal text-foreground"
          >
            {selectedHost.projectName}
          </span>
          <Button
            variant="ghost"
            size="icon-sm"
            type="button"
            data-testid="project-edit-button"
            aria-label={t("settings.project.edit.title")}
            onClick={openEditSheet}
          >
            <Pencil size={ICON_SIZE} />
          </Button>
          {showBackToProjects ? (
            <Button
              data-testid="project-settings-back-link"
              aria-label={t("settings.project.backToProjects")}
              onClick={onBackToProjects}
              variant="ghost"
              size="icon-sm"
              className="ml-auto text-muted-foreground"
            >
              <X />
            </Button>
          ) : null}
        </div>
      </div>

      <ProjectEditSheet
        // A new instance per open seeds the form from the project as it stands now.
        key={`${selectedHost.serverId}:${selectedHost.projectId}:${editSessionId}`}
        visible={isEditSheetOpen}
        onClose={closeEditSheet}
        serverId={selectedHost.serverId}
        projectId={selectedHost.projectId}
        projectViewKey={project.viewKey}
        connection={connection.workspaceGit}
        snapshot={editSnapshot}
      />

      {renderContent({
        readQuery,
        loadedConfig,
        loadedRevision,
        hasUncommittedWorktreeSetupChanges,
        readError,
        selectedHost,
        queryKey,
        connection,
        onReload: handleReload,
        isHostGone,
        onBackToProjects,
        showBackToProjects,
      })}

      {project.hostCount > 1 ? <DefaultHostSection project={project} /> : null}
      <DefaultIsolationSection project={project} />
      <DefaultBaseBranchSection project={project} />

      {canRemoveProject && !readQuery.isLoading && !isHostGone ? (
        <div className="mt-6">
          <ProjectDangerZone
            removing={isRemoving}
            disabled={isHostGone}
            onRemove={onRemoveProject}
          />
        </div>
      ) : null}
    </div>
  );
}

function ProjectDangerZone({
  removing,
  disabled,
  onRemove,
}: {
  removing: boolean;
  disabled: boolean;
  onRemove: () => void;
}) {
  const { t } = useTranslation();
  return (
    <SettingsSection
      title={t("settings.project.dangerZone")}
      testID="project-settings-danger-zone"
      flush
    >
      <ItemGroup>
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("sidebar.project.actions.remove")}</ItemTitle>
            <ItemDescription>{t("settings.project.removeHint")}</ItemDescription>
          </ItemContent>
          <Button
            variant="outline"
            size="sm"
            onClick={onRemove}
            disabled={removing || disabled}
            data-testid="project-settings-remove-button"
          >
            {removing ? <Spinner data-icon="inline-start" /> : null}
            {removing
              ? t("sidebar.project.actions.removing")
              : t("sidebar.project.confirmations.removeConfirm")}
          </Button>
        </Item>
      </ItemGroup>
    </SettingsSection>
  );
}

interface RenderContentInput {
  readQuery: ReturnType<typeof useQuery<ReadProjectConfigData>>;
  loadedConfig: BySpaceConfigRaw | null;
  loadedRevision: BySpaceConfigRevision | null;
  hasUncommittedWorktreeSetupChanges: boolean;
  readError: ProjectConfigRpcError | null;
  selectedHost: ProjectHostEntry;
  queryKey: readonly [string, string, string];
  connection: ProjectSettingsConnection;
  onReload: () => void;
  isHostGone: boolean;
  onBackToProjects: () => void;
  showBackToProjects: boolean;
}

function renderContent({
  readQuery,
  loadedConfig,
  loadedRevision,
  hasUncommittedWorktreeSetupChanges,
  readError,
  selectedHost,
  queryKey,
  connection,
  onReload,
  isHostGone,
  onBackToProjects,
  showBackToProjects,
}: RenderContentInput) {
  if (readQuery.isLoading) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center p-6 text-muted-foreground">
        <Spinner />
      </div>
    );
  }

  if (readQuery.isError) {
    return <ReadFailureCallout kind="transport" error={readQuery.error} onReload={onReload} />;
  }

  if (readError) {
    return <ReadFailureCallout kind={readError.code} error={readError} onReload={onReload} />;
  }

  if (isHostGone) {
    return (
      <NoEditableTarget
        onBackToProjects={onBackToProjects}
        showBackToProjects={showBackToProjects}
      />
    );
  }

  if (!loadedConfig) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center p-6 text-muted-foreground">
        <Spinner />
      </div>
    );
  }

  const formKey = `${selectedHost.serverId}::${selectedHost.repoRoot}::${revisionToKey(loadedRevision)}`;
  return (
    <ProjectConfigForm
      key={formKey}
      baseConfig={loadedConfig}
      revision={loadedRevision}
      hasUncommittedWorktreeSetupChanges={hasUncommittedWorktreeSetupChanges}
      projectName={selectedHost.projectName}
      selectedHost={selectedHost}
      repoRoot={selectedHost.repoRoot}
      queryKey={queryKey}
      connection={connection}
      onReload={onReload}
    />
  );
}

function revisionToKey(revision: BySpaceConfigRevision | null): string {
  if (!revision) return "none";
  return `${revision.mtimeMs}-${revision.size}`;
}

interface ReadFailureCalloutProps {
  kind: "transport" | ProjectConfigRpcError["code"];
  error: unknown;
  onReload: () => void;
}

function ReadFailureCallout({ kind, error, onReload }: ReadFailureCalloutProps) {
  const { t } = useTranslation();
  const { testID, title, description } = resolveReadFailureCopy({
    kind,
    error,
    t,
  });
  return (
    <div className="mt-2 flex flex-col">
      <Alert variant="destructive" data-testid={testID}>
        <CircleAlert />
        <AlertTitle>{title}</AlertTitle>
        <AlertDescription>{description}</AlertDescription>
        <AlertAction>
          <Button data-testid={`${testID}-action-0`} onClick={onReload} variant="outline" size="sm">
            {t("settings.project.actions.reload")}
          </Button>
        </AlertAction>
      </Alert>
    </div>
  );
}

function resolveReadFailureCopy(input: {
  kind: ReadFailureCalloutProps["kind"];
  error: unknown;
  t: TFunction;
}): { testID: string; title: string; description: string } {
  if (input.kind === "invalid_project_config") {
    return {
      testID: "invalid-callout",
      title: input.t("settings.project.readFailures.invalidTitle"),
      description: input.t("settings.project.readFailures.invalidDescription"),
    };
  }
  if (input.kind === "project_not_found") {
    return {
      testID: "project-not-found-callout",
      title: input.t("settings.project.readFailures.missingTitle"),
      description: input.t("settings.project.readFailures.missingSingleHost"),
    };
  }
  if (input.kind === "transport") {
    const detail = errorToDetail(input.error);
    return {
      testID: "read-transport-callout",
      title: input.t("settings.project.readFailures.transportTitle"),
      description: detail ?? input.t("settings.project.readFailures.transportFallback"),
    };
  }
  return {
    testID: "read-failed-callout",
    title: input.t("settings.project.readFailures.failedTitle"),
    description: input.t("settings.project.readFailures.failedDescription"),
  };
}

function errorToDetail(error: unknown): string | null {
  if (error instanceof Error && error.message.length > 0) return error.message;
  if (typeof error === "string" && error.length > 0) return error;
  return null;
}

interface ProjectConfigFormProps {
  baseConfig: BySpaceConfigRaw;
  revision: BySpaceConfigRevision | null;
  hasUncommittedWorktreeSetupChanges: boolean;
  projectName: string;
  selectedHost: ProjectHostEntry;
  repoRoot: string;
  queryKey: readonly [string, string, string];
  connection: ProjectSettingsConnection;
  onReload: () => void;
}

function ProjectConfigForm({
  baseConfig,
  revision,
  hasUncommittedWorktreeSetupChanges,
  projectName,
  selectedHost,
  repoRoot,
  queryKey,
  connection,
  onReload,
}: ProjectConfigFormProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const toast = useToast();

  const [draft, setDraft] = useState<ProjectConfigDraft>(() => configToDraft(baseConfig));
  const [writeError, setWriteError] = useState<ProjectConfigRpcError | null>(null);
  const [editingScriptId, setEditingScriptId] = useState<string | null>(null);

  const saveMutation = useMutation({
    mutationFn: async (input: {
      config: BySpaceConfigRaw;
      expectedRevision: BySpaceConfigRevision | null;
    }) => {
      return connection.workspaceGit.writeProjectConfig({
        repoRoot,
        config: input.config,
        expectedRevision: input.expectedRevision,
      });
    },
    onSuccess: (result) => {
      if (result.ok) {
        queryClient.setQueryData<ReadProjectConfigData>(queryKey, {
          ok: true,
          config: result.config,
          revision: result.revision,
          requestId: "local-cache",
          repoRoot,
          ...(result.hasUncommittedWorktreeSetupChanges === undefined
            ? {}
            : {
                hasUncommittedWorktreeSetupChanges: result.hasUncommittedWorktreeSetupChanges,
              }),
        });
        setWriteError(null);
        queryClient.invalidateQueries({ queryKey: ["projects"] });
        toast.show(t("settings.project.actions.saved"), { variant: "success" });
      } else {
        setWriteError(result.error);
      }
    },
  });

  const handleSave = useCallback(() => {
    if (writeError?.code === "stale_project_config") return;
    const config = applyDraftToConfig({ draft, base: baseConfig });
    saveMutation.mutate({ config, expectedRevision: revision });
  }, [draft, baseConfig, revision, writeError, saveMutation]);

  const handleReload = useCallback(() => {
    setWriteError(null);
    onReload();
  }, [onReload]);

  const updateDraft = useCallback((updater: (draft: ProjectConfigDraft) => ProjectConfigDraft) => {
    setDraft((prev) => updater(prev));
  }, []);

  const handleSetupChange = useCallback(
    (text: string) => updateDraft((d) => ({ ...d, setupText: text })),
    [updateDraft],
  );
  const handleTeardownChange = useCallback(
    (text: string) => updateDraft((d) => ({ ...d, teardownText: text })),
    [updateDraft],
  );

  const handleMetadataPromptChange = useCallback(
    (key: MetadataPromptKey, text: string) =>
      updateDraft((d) => ({
        ...d,
        metadataPrompts: { ...d.metadataPrompts, [key]: text },
      })),
    [updateDraft],
  );

  const handleRemoveScript = useCallback(
    async (script: ProjectScriptDraft) => {
      const ok = await confirmDialog({
        title: t("settings.project.scripts.removeTitle"),
        message: t("settings.project.scripts.removeMessage", {
          name: script.name || t("settings.project.scripts.removeFallbackName"),
        }),
        confirmLabel: t("settings.project.scripts.actions.remove"),
        cancelLabel: t("settings.project.actions.cancel"),
        destructive: true,
      });
      if (!ok) return;
      updateDraft((d) => ({
        ...d,
        scripts: d.scripts.filter((entry) => entry.id !== script.id),
      }));
    },
    [t, updateDraft],
  );

  const handleEditScript = useCallback((script: ProjectScriptDraft) => {
    setEditingScriptId(script.id);
  }, []);

  const handleAddScript = useCallback(() => {
    const id = `script-draft-new-${Date.now()}`;
    updateDraft((d) => ({
      ...d,
      scripts: [
        ...d.scripts,
        {
          id,
          name: "",
          commandText: "",
          commandOriginalKind: "missing" satisfies LifecycleOriginalKind,
          type: "",
          portText: "",
          rawEntry: {},
        },
      ],
    }));
    setEditingScriptId(id);
  }, [updateDraft]);

  const handleEditingDraftChange = useCallback(
    (next: ProjectScriptDraft) => {
      updateDraft((d) => ({
        ...d,
        scripts: d.scripts.map((entry) => (entry.id === next.id ? next : entry)),
      }));
    },
    [updateDraft],
  );

  const handleCancelEditing = useCallback(() => {
    if (!editingScriptId) {
      return;
    }
    updateDraft((d) => {
      const entry = d.scripts.find((row) => row.id === editingScriptId);
      if (!entry) return d;
      const isEmpty =
        entry.name.trim().length === 0 &&
        entry.commandText.trim().length === 0 &&
        entry.type.trim().length === 0 &&
        entry.portText.trim().length === 0;
      if (!isEmpty) return d;
      return { ...d, scripts: d.scripts.filter((row) => row.id !== editingScriptId) };
    });
    setEditingScriptId(null);
  }, [editingScriptId, updateDraft]);

  const handleSaveEditing = useCallback(() => {
    setEditingScriptId(null);
  }, []);

  const editingScript = draft.scripts.find((entry) => entry.id === editingScriptId);

  const hasInvalidScripts = useMemo(
    () => draft.scripts.some((script) => validateScript(script, t).hasErrors),
    [draft.scripts, t],
  );

  const scriptsTrailing = useMemo(
    () => (
      <Button
        variant="ghost"
        size="icon-sm"
        type="button"
        onClick={handleAddScript}
        aria-label={t("settings.project.scripts.actions.add")}
        data-testid="scripts-add-button"
      >
        <Plus size={ICON_SIZE} />
      </Button>
    ),
    [handleAddScript, t],
  );

  const setupDocsLink = useMemo(
    () => (
      <InfoHoverCard>
        <InfoHoverCardTrigger>
          <Button variant="link" size="sm" asChild>
            <a
              href={WORKTREE_DOCS_URL}
              target="_blank"
              rel="noreferrer"
              data-testid="worktree-setup-docs-link"
            >
              {t("settings.project.worktree.docs")}
              <ArrowUpRight data-icon="inline-end" />
            </a>
          </Button>
        </InfoHoverCardTrigger>
        <InfoHoverCardContent side="top">
          {t("settings.project.worktree.docsTooltip")}
        </InfoHoverCardContent>
      </InfoHoverCard>
    ),
    [t],
  );
  const teardownDocsLink = useMemo(
    () => (
      <InfoHoverCard>
        <InfoHoverCardTrigger>
          <Button variant="link" size="sm" asChild>
            <a
              href={WORKTREE_DOCS_URL}
              target="_blank"
              rel="noreferrer"
              data-testid="worktree-teardown-docs-link"
            >
              {t("settings.project.worktree.docs")}
              <ArrowUpRight data-icon="inline-end" />
            </a>
          </Button>
        </InfoHoverCardTrigger>
        <InfoHoverCardContent side="top">
          {t("settings.project.worktree.docsTooltip")}
        </InfoHoverCardContent>
      </InfoHoverCard>
    ),
    [t],
  );

  const isStale = writeError?.code === "stale_project_config";
  const isWriteFailed = writeError?.code === "write_failed";
  const saveDisabled = saveMutation.isPending || isStale || hasInvalidScripts;

  return (
    <div className="flex flex-col">
      <SettingsGroup
        title={t("settings.project.worktree.title")}
        info={t("settings.project.worktree.info")}
        testID="worktree-group"
      >
        <SettingsSection
          title={t("settings.project.worktree.setup")}
          testID="worktree-setup-section"
          trailing={setupDocsLink}
        >
          {hasUncommittedWorktreeSetupChanges ? (
            <Alert>
              <TriangleAlert />
              <AlertTitle>{t("settings.project.worktree.uncommittedTitle")}</AlertTitle>
              <AlertDescription>
                {t("settings.project.worktree.uncommittedDescription")}
              </AlertDescription>
            </Alert>
          ) : null}
          <SettingsTextArea
            testID="worktree-setup-input"
            accessibilityLabel={t("settings.project.worktree.setupAccessibility")}
            value={draft.setupText}
            onChangeText={handleSetupChange}
            placeholder="npm install"
          />
        </SettingsSection>

        <SettingsSection
          title={t("settings.project.worktree.teardown")}
          testID="worktree-teardown-section"
          trailing={teardownDocsLink}
          flush
        >
          <SettingsTextArea
            testID="worktree-teardown-input"
            accessibilityLabel={t("settings.project.worktree.teardownAccessibility")}
            value={draft.teardownText}
            onChangeText={handleTeardownChange}
            placeholder="docker compose down"
          />
        </SettingsSection>
      </SettingsGroup>

      <SettingsGroup
        title={t("settings.project.scripts.title")}
        info={t("settings.project.scripts.info")}
        trailing={scriptsTrailing}
        testID="scripts-group"
      >
        <ItemGroup data-testid="scripts-list">
          {draft.scripts.length === 0 ? (
            <Item variant="outline">
              <span className="text-sm leading-[normal] text-muted-foreground">
                {t("settings.project.scripts.empty")}
              </span>
            </Item>
          ) : (
            draft.scripts.map((script) => (
              <ScriptRow
                key={script.id}
                script={script}
                onEdit={handleEditScript}
                onRemove={handleRemoveScript}
              />
            ))
          )}
        </ItemGroup>
      </SettingsGroup>

      <SettingsGroup
        title={t("settings.project.metadata.title")}
        info={t("settings.project.metadata.info")}
        testID="metadata-group"
      >
        {METADATA_PROMPT_KEYS.map((key, index) => (
          <MetadataPromptSection
            key={key}
            promptKey={key}
            value={draft.metadataPrompts[key]}
            onChange={handleMetadataPromptChange}
            flush={index === METADATA_PROMPT_KEYS.length - 1}
          />
        ))}
      </SettingsGroup>

      {isStale ? (
        <div className="mt-3 flex flex-col">
          <Alert variant="destructive" data-testid="stale-callout">
            <CircleAlert />
            <AlertTitle>{t("settings.project.writeFailures.staleTitle")}</AlertTitle>
            <AlertDescription>
              {t("settings.project.writeFailures.staleDescription")}
            </AlertDescription>
            <AlertAction>
              <Button
                data-testid="stale-callout-action-0"
                onClick={handleReload}
                variant="outline"
                size="sm"
              >
                {t("settings.project.actions.reload")}
              </Button>
            </AlertAction>
          </Alert>
        </div>
      ) : null}

      {isWriteFailed ? (
        <div className="mt-3 flex flex-col">
          <Alert variant="destructive" data-testid="write-failed-callout">
            <CircleAlert />
            <AlertTitle>{t("settings.project.writeFailures.failedTitle")}</AlertTitle>
            <AlertDescription>
              {t("settings.project.writeFailures.failedDescription")}
            </AlertDescription>
            <AlertAction>
              <Button
                data-testid="write-failed-callout-action-0"
                onClick={handleSave}
                variant="outline"
                size="sm"
              >
                {t("settings.project.actions.tryAgain")}
              </Button>
              <Button
                data-testid="write-failed-callout-action-1"
                onClick={handleReload}
                variant="outline"
                size="sm"
              >
                {t("settings.project.actions.reload")}
              </Button>
            </AlertAction>
          </Alert>
        </div>
      ) : null}

      <div className="mt-4 flex flex-row justify-end">
        <Button
          data-testid="save-button"
          aria-label={t("settings.project.actions.save")}
          variant="default"
          onClick={handleSave}
          disabled={saveMutation.isPending || saveDisabled}
        >
          {saveMutation.isPending ? <Spinner data-icon="inline-start" /> : null}
          {saveMutation.isPending
            ? t("settings.project.actions.saving")
            : t("settings.project.actions.save")}
        </Button>
      </div>

      <div className="mt-6">
        <ProjectSetupAgentCard
          connection={connection.agent}
          hasConfig={revision !== null}
          projectName={projectName}
          selectedHost={selectedHost}
        />
      </div>
      {editingScript ? (
        <ScriptEditModal
          script={editingScript}
          onChange={handleEditingDraftChange}
          onCancel={handleCancelEditing}
          onSave={handleSaveEditing}
        />
      ) : null}
    </div>
  );
}

interface ProjectSetupAgentCardProps {
  connection: Pick<
    AgentClient,
    "getAgentSkillsStatus" | "saveAgentSkillsSelection" | "reconcileAgentSkills"
  >;
  hasConfig: boolean;
  projectName: string;
  selectedHost: ProjectHostEntry;
}

function ProjectSetupAgentCard({
  connection,
  hasConfig,
  projectName,
  selectedHost,
}: ProjectSetupAgentCardProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const actionVersionRef = useRef(0);
  useEffect(
    () => () => {
      actionVersionRef.current += 1;
    },
    [selectedHost.serverId],
  );
  const statusQueryKey = useMemo(
    () => ["host", selectedHost.serverId, "agent-skills"] as const,
    [selectedHost.serverId],
  );
  const statusQuery = useQuery<AgentSkillsStatus, Error>({
    queryKey: statusQueryKey,
    queryFn: () => connection.getAgentSkillsStatus(),
    retry: false,
  });
  const prepareSkillsMutation = useMutation({
    mutationFn: async (status: AgentSkillsStatus) => {
      let result: AgentSkillsStatus;
      if (
        status.selection.mode === "custom" &&
        !status.selection.skills.includes(PROJECT_SETUP_SKILL_NAME)
      ) {
        const saved = await connection.saveAgentSkillsSelection(
          {
            mode: "custom",
            skills: [...status.selection.skills, PROJECT_SETUP_SKILL_NAME],
          },
          status.targets?.selected,
        );
        if (saved.confirmationRequired) {
          throw new Error(t("settings.host.skills.updateFailed"));
        }
        result = saved;
      } else if (status.state !== "up-to-date") {
        result = await connection.reconcileAgentSkills();
      } else {
        result = status;
      }

      if (!result.installed.includes(PROJECT_SETUP_SKILL_NAME)) {
        throw new Error(t("settings.host.skills.updateFailed"));
      }
      return result;
    },
    onSuccess: (result) => queryClient.setQueryData(statusQueryKey, result),
  });

  const openAgentDraft = useCallback(() => {
    const draftId = generateDraftId();
    useDraftStore.getState().saveDraftInput({
      draftKey: buildNewWorkspaceDraftKey(draftId),
      draft: {
        text: t("settings.project.projectSetup.prompt"),
        attachments: [],
      },
    });
    router.navigate(
      buildNewWorkspaceRoute({
        serverId: selectedHost.serverId,
        sourceDirectory: selectedHost.repoRoot,
        displayName: projectName,
        projectId: selectedHost.projectId,
        draftId,
      }) as Href,
    );
  }, [projectName, selectedHost, t]);

  const handleAction = useCallback(async () => {
    const actionVersion = ++actionVersionRef.current;
    if (statusQuery.isError) {
      await statusQuery.refetch();
      return;
    }

    const status = statusQuery.data;
    if (!status) return;
    try {
      await prepareSkillsMutation.mutateAsync(status);
    } catch {
      return;
    }
    if (actionVersion !== actionVersionRef.current) return;
    openAgentDraft();
  }, [openAgentDraft, prepareSkillsMutation, statusQuery]);

  const isWorking = statusQuery.isLoading || prepareSkillsMutation.isPending;
  const actionLabel = hasConfig
    ? t("settings.project.projectSetup.review")
    : t("settings.project.projectSetup.configure");
  const error = statusQuery.error ?? prepareSkillsMutation.error;

  return (
    <SettingsGroup
      title={t("settings.project.projectSetup.title")}
      testID="project-setup-agent-group"
    >
      <ItemGroup data-testid="project-setup-agent-card">
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.project.projectSetup.actionTitle")}</ItemTitle>
            <ItemDescription>{t("settings.project.projectSetup.description")}</ItemDescription>
          </ItemContent>
          <Button
            variant="outline"
            size="sm"
            onClick={handleAction}
            data-testid="project-setup-agent-action"
            disabled={isWorking}
          >
            {isWorking ? <Spinner data-icon="inline-start" /> : null}
            {statusQuery.isError ? t("common.actions.retry") : actionLabel}
          </Button>
        </Item>
        {error ? (
          <div className="mt-3 flex flex-col">
            <Alert variant="destructive" data-testid="project-setup-agent-error">
              <CircleAlert />
              <AlertTitle>{t("settings.host.skills.updateFailed")}</AlertTitle>
              <AlertDescription>
                {error instanceof Error ? error.message : t("settings.host.skills.statusFailed")}
              </AlertDescription>
            </Alert>
          </div>
        ) : null}
      </ItemGroup>
    </SettingsGroup>
  );
}

function ProjectTitleIcon({
  iconDataUri,
  projectName,
  projectViewKey,
}: {
  iconDataUri: string | null;
  projectName: string;
  projectViewKey: string;
}) {
  const initial = projectName.trim().charAt(0).toUpperCase() || "?";
  return (
    <ProjectIconView
      iconDataUri={iconDataUri}
      initial={initial}
      projectViewKey={projectViewKey}
      size={28}
      textStyle={TITLE_ICON_TEXT}
    />
  );
}

interface MetadataPromptSectionProps {
  promptKey: MetadataPromptKey;
  value: string;
  onChange: (key: MetadataPromptKey, text: string) => void;
  flush?: boolean;
}

function MetadataPromptSection({ promptKey, value, onChange, flush }: MetadataPromptSectionProps) {
  const { t } = useTranslation();
  const meta = METADATA_PROMPT_FIELDS[promptKey];
  const title = t(meta.titleKey);
  const handleChange = useCallback(
    (text: string) => onChange(promptKey, text),
    [onChange, promptKey],
  );
  return (
    <SettingsSection title={title} testID={meta.sectionTestID} flush={flush}>
      <SettingsTextArea
        testID={meta.inputTestID}
        accessibilityLabel={title}
        value={value}
        onChangeText={handleChange}
        placeholder={t(meta.placeholderKey)}
      />
    </SettingsSection>
  );
}

interface ScriptRowProps {
  script: ProjectScriptDraft;
  onEdit: (script: ProjectScriptDraft) => void;
  onRemove: (script: ProjectScriptDraft) => void;
}

function ScriptRow({ script, onEdit, onRemove }: ScriptRowProps) {
  const { t } = useTranslation();
  const handleEdit = useCallback(() => onEdit(script), [onEdit, script]);
  const handleRemove = useCallback(() => onRemove(script), [onRemove, script]);
  return (
    <Item variant="outline" data-testid={`script-row-${script.id}`}>
      <ItemContent className="min-w-0">
        <ItemTitle className="truncate">
          {script.name || t("settings.project.scripts.untitled")}
        </ItemTitle>
        <ItemDescription className="truncate">{scriptHint(script, t)}</ItemDescription>
      </ItemContent>
      <ItemActions>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={t("settings.project.scripts.menuAccessibility")}
              data-testid={`script-row-menu-${script.id}`}
            >
              <MoreVertical size={ICON_SIZE} />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent
            align="end"
            className="w-max min-w-[160px]"
            onCloseAutoFocus={keepFocusElsewhere}
          >
            <DropdownMenuItem data-testid={`script-action-${script.id}-edit`} onSelect={handleEdit}>
              {t("settings.project.scripts.actions.edit")}
            </DropdownMenuItem>
            <DropdownMenuItem
              data-testid={`script-action-${script.id}-remove`}
              variant="destructive"
              onSelect={handleRemove}
            >
              {t("settings.project.scripts.actions.remove")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </ItemActions>
    </Item>
  );
}

function scriptHint(script: ProjectScriptDraft, t: TFunction): string {
  const pieces: string[] = [];
  if (script.type) pieces.push(script.type);
  if (script.portText) pieces.push(t("settings.project.scripts.port", { port: script.portText }));
  if (script.commandText) pieces.push(script.commandText.split("\n")[0] ?? "");
  return pieces.join(" · ");
}

interface ScriptValidation {
  hasErrors: boolean;
  nameError: string | null;
  commandError: string | null;
}

function validateScript(script: ProjectScriptDraft, t: TFunction): ScriptValidation {
  const nameError =
    script.name.trim().length === 0 ? t("settings.project.scripts.nameRequired") : null;
  const commandError =
    script.commandText.trim().length === 0 ? t("settings.project.scripts.commandRequired") : null;
  return {
    hasErrors: Boolean(nameError || commandError),
    nameError,
    commandError,
  };
}

interface ScriptEditModalProps {
  script: ProjectScriptDraft;
  onChange: (next: ProjectScriptDraft) => void;
  onCancel: () => void;
  onSave: () => void;
}

interface ScriptFieldsTouched {
  name: boolean;
  command: boolean;
}

const ALL_TOUCHED: ScriptFieldsTouched = { name: true, command: true };
const NONE_TOUCHED: ScriptFieldsTouched = { name: false, command: false };

function ScriptEditModal({ script, onChange, onCancel, onSave }: ScriptEditModalProps) {
  const { t } = useTranslation();
  const [touched, setTouched] = useState<ScriptFieldsTouched>(NONE_TOUCHED);

  useEffect(() => {
    setTouched(NONE_TOUCHED);
  }, [script.id]);

  const markTouched = useCallback((field: keyof ScriptFieldsTouched) => {
    setTouched((prev) => (prev[field] ? prev : { ...prev, [field]: true }));
  }, []);

  const handleNameChange = useCallback(
    (text: string) => onChange({ ...script, name: text }),
    [onChange, script],
  );
  const handleNameInput = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => handleNameChange(event.target.value),
    [handleNameChange],
  );
  const handleCommandChange = useCallback(
    (text: string) => onChange({ ...script, commandText: text }),
    [onChange, script],
  );
  const handleCommandInput = useCallback(
    (event: ChangeEvent<HTMLTextAreaElement>) => handleCommandChange(event.target.value),
    [handleCommandChange],
  );
  const handleServiceToggle = useCallback(
    (next: boolean) => onChange({ ...script, type: next ? SCRIPT_SERVICE_TYPE : "" }),
    [onChange, script],
  );

  const handleNameBlur = useCallback(() => markTouched("name"), [markTouched]);
  const handleCommandBlur = useCallback(() => markTouched("command"), [markTouched]);

  const validation = validateScript(script, t);

  const handleSavePress = useCallback(() => {
    if (validation.hasErrors) {
      setTouched(ALL_TOUCHED);
      return;
    }
    onSave();
  }, [validation.hasErrors, onSave]);

  const showNameError = touched.name && validation.nameError;
  const showCommandError = touched.command && validation.commandError;
  const isService = script.type === SCRIPT_SERVICE_TYPE;
  const sheetHeader = useMemo<SheetHeader>(
    () => ({
      title: script.name
        ? t("settings.project.scripts.editScript", { name: script.name })
        : t("settings.project.scripts.newScript"),
    }),
    [script.name, t],
  );

  return (
    <AdaptiveModalSheet
      visible
      header={sheetHeader}
      onClose={onCancel}
      testID="script-edit-modal"
      desktopMaxWidth={560}
    >
      <div className="flex flex-col gap-2">
        <span className="text-xs leading-[normal] text-muted-foreground">
          {t("settings.project.scripts.name")}
        </span>
        <Input
          data-testid="script-edit-name"
          aria-label={t("settings.project.scripts.nameAccessibility")}
          defaultValue={script.name}
          onChange={handleNameInput}
          onBlur={handleNameBlur}
          placeholder="dev"
        />
        {showNameError ? (
          <span
            data-testid="script-edit-name-error"
            className="text-xs leading-[normal] text-red-300"
          >
            {validation.nameError}
          </span>
        ) : null}
      </div>
      <div className="flex flex-col gap-2">
        <span className="text-xs leading-[normal] text-muted-foreground">
          {t("settings.project.scripts.command")}
        </span>
        <Textarea
          data-testid="script-edit-command"
          aria-label={t("settings.project.scripts.commandAccessibility")}
          defaultValue={script.commandText}
          onChange={handleCommandInput}
          onBlur={handleCommandBlur}
          placeholder="npm run dev"
          className="min-h-[100px] font-mono"
        />
        {showCommandError ? (
          <span
            data-testid="script-edit-command-error"
            className="text-xs leading-[normal] text-red-300"
          >
            {validation.commandError}
          </span>
        ) : null}
      </div>
      <div className="flex flex-col gap-2">
        <div className="flex flex-row items-center gap-3">
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <span className="text-sm leading-[normal] font-medium text-foreground">
              {t("settings.project.scripts.runAsService")}
            </span>
            <span className="text-xs leading-[normal] text-muted-foreground">
              {t("settings.project.scripts.serviceHint")}
            </span>
          </div>
          <Switch
            checked={isService}
            onCheckedChange={handleServiceToggle}
            aria-label={t("settings.project.scripts.runAsService")}
            data-testid="script-edit-service-toggle"
          />
        </div>
      </div>
      <div className="mt-2 flex flex-row justify-end gap-2">
        <Button onClick={onCancel} variant="ghost" data-testid="script-edit-cancel">
          {t("settings.project.actions.cancel")}
        </Button>
        <Button onClick={handleSavePress} variant="default" data-testid="script-edit-save">
          {t("settings.project.actions.save")}
        </Button>
      </div>
    </AdaptiveModalSheet>
  );
}

const TITLE_ICON_TEXT = { fontSize: 14, fontWeight: 500 } as const;
