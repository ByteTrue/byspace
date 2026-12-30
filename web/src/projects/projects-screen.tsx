// Port of archive/expo-app:packages/app/src/projects/projects-screen.tsx: a host's project list in settings; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/projects-screen.py; edit it directly.
import { Alert, AlertDescription } from "@/ui/alert";
import { useCallback, useMemo, type CSSProperties } from "react";
import { ChevronRight } from "lucide-react";
import { cn } from "cn";
import { useTranslation } from "react-i18next";
import { isHomeProjectViewKey } from "@/chief/home-workspace";
import { ProjectIconView } from "@/projects/project-icon-view";
import { Spinner } from "@/ui/spinner";
import { useProjects, type ProjectHostError } from "@/hooks/use-projects";
import { useProjectIcons } from "@/projects/icons";
import { createProjectIconTarget } from "@/projects/icon-target";
import { openProjectSettings } from "@/navigation/settings-navigation";
import type { ProjectHostEntry, ProjectSummary } from "@/utils/projects";
import { Item, ItemTitle } from "@/ui/item";
import { SettingsCard } from "@/components/settings";
import { Empty, EmptyDescription, EmptyHeader } from "@/ui/empty";

interface ProjectsScreenProps {
  serverId: string;
  selectedProjectId?: string | null;
  onSelectProject?: (projectId: string) => void;
}

interface HostProject {
  project: ProjectSummary;
  host: ProjectHostEntry;
}

export default function ProjectsScreen({
  serverId,
  selectedProjectId = null,
  onSelectProject,
}: ProjectsScreenProps) {
  const { t } = useTranslation();
  const { projects, hostErrors, isLoading } = useProjects();
  const hostProjects = useMemo<HostProject[]>(
    () =>
      projects
        // The Chief project is the daemon's own Home: its settings screen offers default-host and
        // removal, neither of which means anything for a workspace the daemon re-creates on boot.
        // The sidebar row is disabled for the same reason; this is the other way in.
        .filter((project) => !isHomeProjectViewKey(project.viewKey))
        .flatMap((project) =>
          project.hosts
            .filter((host) => host.serverId === serverId)
            .map((host) => ({ project, host })),
        ),
    [projects, serverId],
  );
  const scopedErrors = useMemo(
    () => hostErrors.filter((error) => error.serverId === serverId),
    [hostErrors, serverId],
  );
  const iconTargets = useMemo(
    () =>
      hostProjects.flatMap(({ project, host }) => {
        const target = createProjectIconTarget({
          projectViewKey: project.viewKey,
          placement: { ...host, iconWorkingDir: host.repoRoot },
        });
        return target ? [target] : [];
      }),
    [hostProjects],
  );
  const iconDataByProjectViewKey = useProjectIcons({
    projects: iconTargets,
  });

  if (isLoading && hostProjects.length === 0) {
    return (
      <div
        className="flex flex-1 flex-col items-center justify-center p-6 text-muted-foreground"
        data-testid="projects-list"
      >
        <Spinner className="size-8" />
      </div>
    );
  }

  if (hostProjects.length === 0) {
    return (
      <Empty data-testid="projects-list">
        <EmptyHeader>
          <EmptyDescription>{t("sidebar.project.empty.title")}</EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }

  return (
    <div className="flex flex-col" data-testid="projects-list">
      {scopedErrors.length > 0 ? <HostErrorsBanner errors={scopedErrors} /> : null}
      <SettingsCard>
        {hostProjects.map(({ project, host }) => (
          <ProjectRow
            key={host.projectId}
            project={project}
            host={host}
            iconDataUri={iconDataByProjectViewKey.get(project.viewKey) ?? null}
            selected={host.projectId === selectedProjectId}
            onSelectProject={onSelectProject}
          />
        ))}
      </SettingsCard>
    </div>
  );
}

function HostErrorsBanner({ errors }: { errors: ProjectHostError[] }) {
  const { t } = useTranslation();
  return (
    <Alert variant="destructive" className="mb-3" data-testid="projects-host-errors">
      {errors.map((error) => (
        <AlertDescription key={error.serverId}>
          {t("settings.projectList.hostLoadFailed", {
            hostName: error.serverName,
            message: error.message,
          })}
        </AlertDescription>
      ))}
    </Alert>
  );
}

interface ProjectRowProps {
  project: ProjectSummary;
  host: ProjectHostEntry;
  iconDataUri: string | null;
  selected: boolean;
  onSelectProject?: (projectId: string) => void;
}

function ProjectRow({ project, host, iconDataUri, selected, onSelectProject }: ProjectRowProps) {
  const { t } = useTranslation();
  const { viewKey } = project;
  const { projectName } = host;
  const handleNavigate = useCallback(() => {
    if (selected) return;
    if (onSelectProject) {
      onSelectProject(host.projectId);
      return;
    }
    openProjectSettings(host.serverId, host.projectId);
  }, [host.projectId, host.serverId, onSelectProject, selected]);

  return (
    <Item
      asChild
      variant="default"
      className={cn(
        "relative gap-3 rounded-none border-0 px-4 py-3 text-left hover:bg-muted active:bg-accent",
        selected && "bg-muted",
      )}
    >
      <button
        type="button"
        onClick={handleNavigate}
        aria-current={selected ? "page" : undefined}
        aria-label={t("settings.projectList.editProject", { projectName })}
        data-testid={`project-row-${viewKey}`}
        data-project-id={host.projectId}
      >
        {selected ? (
          <span className="pointer-events-none absolute inset-y-2 start-0 w-0.5 bg-foreground" />
        ) : null}
        <div className="flex min-w-0 flex-1 flex-row items-center gap-3">
          <div className="flex size-4 shrink-0 items-center justify-center">
            <ProjectRowIcon
              iconDataUri={iconDataUri}
              projectName={projectName}
              projectViewKey={viewKey}
            />
          </div>
          <ItemTitle className={cn("truncate font-normal", selected && "font-medium")}>
            {projectName}
          </ItemTitle>
        </div>
        <ChevronRight size={14} className="shrink-0 text-muted-foreground" />
      </button>
    </Item>
  );
}

function ProjectRowIcon({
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
      size={16}
      textStyle={ICON_FALLBACK_TEXT}
    />
  );
}

const ICON_FALLBACK_TEXT: CSSProperties = { fontSize: 12 };
