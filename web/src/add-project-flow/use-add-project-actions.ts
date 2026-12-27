import { useCallback, useEffect, useRef, type Dispatch, type SetStateAction } from "react";
import { router } from "@/platform/navigation";
import {
  getOpenProjectFailureReason,
  registerProjectDescriptor,
  type ProjectGithubCloneProtocol,
} from "@/add-project-flow/open-project";
import { useCloneGithubProject, useOpenProject } from "@/add-project-flow/use-open-project";
import { getHostRuntimeStore, useHostRuntimeConnection } from "@/runtime/host-runtime";
import type { WorkspaceProjectDescriptorPayload } from "@/protocol/messages";
import { useAddProjectFlowStore } from "@/add-project-flow/add-project-flow-store";
import { useSessionStore } from "@/stores/session-store";
import { buildNewWorkspaceRoute } from "@/utils/host-routes";
import {
  failAddProjectSubmission,
  startAddProjectSubmission,
  type AddProjectFlowState,
  type GithubRepositoryChoice,
} from "./model";
import { parentDirectory } from "./options";

export interface AddProjectActions {
  openPath: (path: string) => void;
  cloneRepository: (input: {
    repository: GithubRepositoryChoice;
    targetDirectory: string;
    cloneProtocol?: ProjectGithubCloneProtocol;
  }) => void;
  createDirectory: (input: { parentDirectory: string; name: string }) => void;
}

export function useAddProjectActions({
  hostId,
  setState,
  onClose,
}: {
  hostId: string | null;
  setState: Dispatch<SetStateAction<AddProjectFlowState>>;
  onClose: () => void;
}): AddProjectActions {
  const connection = useHostRuntimeConnection(hostId ?? "")?.workspaceGit ?? null;
  const openProject = useOpenProject(hostId);
  const cloneGithubProject = useCloneGithubProject(hostId);
  const rememberLocation = useAddProjectFlowStore((store) => store.rememberLocation);
  const upsertProject = useCallback(
    (
      targetServerId: string,
      project: Parameters<ReturnType<typeof getHostRuntimeStore>["acceptProjectSnapshot"]>[1],
    ) => {
      getHostRuntimeStore().acceptProjectSnapshot(targetServerId, project);
    },
    [],
  );
  const setHasHydratedWorkspaces = useSessionStore((store) => store.setHasHydratedWorkspaces);

  const attemptRef = useRef<{ id: number; hostId: string | null }>({ id: 0, hostId });
  const inFlightRef = useRef<string | null>(null);
  useEffect(() => {
    inFlightRef.current = null;
    attemptRef.current = { id: attemptRef.current.id + 1, hostId };
    return () => {
      inFlightRef.current = null;
      attemptRef.current = { id: attemptRef.current.id + 1, hostId: null };
    };
  }, [hostId]);

  const beginAttempt = useCallback((): number | null => {
    if (!hostId || inFlightRef.current !== null) return null;
    // React can defer a functional state updater. Guard I/O with a ref instead of assuming the
    // updater ran eagerly, or Enter can show a perpetual spinner without sending the request.
    inFlightRef.current = hostId;
    setState((current) => startAddProjectSubmission(current));
    const id = attemptRef.current.id + 1;
    attemptRef.current = { id, hostId };
    return id;
  }, [hostId, setState]);

  const isCurrentAttempt = useCallback(
    (id: number, targetHostId: string) =>
      attemptRef.current.id === id && attemptRef.current.hostId === targetHostId,
    [],
  );

  const failAttempt = useCallback(
    (id: number, targetHostId: string, message: string) => {
      if (!isCurrentAttempt(id, targetHostId)) return;
      inFlightRef.current = null;
      setState((current) => failAddProjectSubmission(current, message));
    },
    [isCurrentAttempt, setState],
  );

  const completeProjectOpen = useCallback(
    (id: number, targetHostId: string, project: WorkspaceProjectDescriptorPayload) => {
      if (!isCurrentAttempt(id, targetHostId)) return;
      inFlightRef.current = null;
      onClose();
      void router.push(
        buildNewWorkspaceRoute({
          serverId: targetHostId,
          projectId: project.projectId,
          sourceDirectory: project.projectRootPath,
          displayName: project.projectDisplayName,
        }),
      );
    },
    [isCurrentAttempt, onClose],
  );

  const openPath = useCallback(
    (rawPath: string) => {
      const trimmedPath = rawPath.trim();
      if (!hostId || !trimmedPath) return;
      const attemptId = beginAttempt();
      if (attemptId === null) return;
      const targetHostId = hostId;
      void openProject(trimmedPath)
        .then((result) => {
          if (!result.ok) {
            const reason = getOpenProjectFailureReason(result);
            failAttempt(
              attemptId,
              targetHostId,
              reason === "directory_not_found"
                ? "Directory not found"
                : (result.error ?? "Unable to open project"),
            );
            return undefined;
          }
          const parent = parentDirectory(result.project.projectRootPath);
          if (parent) rememberLocation(targetHostId, parent);
          completeProjectOpen(attemptId, targetHostId, result.project);
          return undefined;
        })
        .catch((error: unknown) => {
          failAttempt(
            attemptId,
            targetHostId,
            error instanceof Error && error.message ? error.message : "Unable to open project",
          );
        });
    },
    [beginAttempt, completeProjectOpen, failAttempt, hostId, openProject, rememberLocation],
  );

  const cloneRepository = useCallback(
    ({
      repository,
      targetDirectory,
      cloneProtocol,
    }: {
      repository: GithubRepositoryChoice;
      targetDirectory: string;
      cloneProtocol?: ProjectGithubCloneProtocol;
    }) => {
      const trimmedTarget = targetDirectory.trim();
      if (!hostId || !trimmedTarget) return;
      const attemptId = beginAttempt();
      if (attemptId === null) return;
      const targetHostId = hostId;
      void cloneGithubProject(repository.cloneUrl, trimmedTarget, cloneProtocol)
        .then((result) => {
          if (!result.ok) {
            failAttempt(attemptId, targetHostId, result.error ?? "Unable to clone project");
            return undefined;
          }
          rememberLocation(targetHostId, trimmedTarget);
          completeProjectOpen(attemptId, targetHostId, result.project);
          return undefined;
        })
        .catch((error: unknown) => {
          failAttempt(
            attemptId,
            targetHostId,
            error instanceof Error && error.message ? error.message : "Unable to clone project",
          );
        });
    },
    [beginAttempt, cloneGithubProject, completeProjectOpen, failAttempt, hostId, rememberLocation],
  );

  const createDirectory = useCallback(
    ({ parentDirectory: parent, name }: { parentDirectory: string; name: string }) => {
      const trimmedParent = parent.trim();
      const trimmedName = name.trim();
      if (!hostId || !connection || !trimmedParent || !trimmedName) return;
      const attemptId = beginAttempt();
      if (attemptId === null) return;
      const targetHostId = hostId;
      void connection
        .createProjectDirectory({ parentPath: trimmedParent, name: trimmedName })
        .then((payload) => {
          if (payload.error || !payload.project) {
            failAttempt(attemptId, targetHostId, payload.error ?? "Unable to create folder");
            return;
          }
          const registered = registerProjectDescriptor({
            serverId: targetHostId,
            project: payload.project,
            upsertProject,
            setHasHydratedWorkspaces,
          });
          if (!registered) {
            failAttempt(attemptId, targetHostId, "Unable to register project");
            return undefined;
          }
          rememberLocation(targetHostId, trimmedParent);
          completeProjectOpen(attemptId, targetHostId, payload.project);
          return undefined;
        })
        .catch((error: unknown) => {
          failAttempt(
            attemptId,
            targetHostId,
            error instanceof Error && error.message ? error.message : "Unable to create folder",
          );
        });
    },
    [
      beginAttempt,
      connection,
      completeProjectOpen,
      failAttempt,
      hostId,
      rememberLocation,
      setHasHydratedWorkspaces,
      upsertProject,
    ],
  );

  return { openPath, cloneRepository, createDirectory };
}
