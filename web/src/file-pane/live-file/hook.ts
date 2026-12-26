import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import { useEffect, useMemo, useState, useSyncExternalStore } from "react";
import { LiveFileModel, type LiveFileSession } from "./model";
import { SOURCE_PRESENTATION_BUDGETS } from "../source/presentation";

export function useLiveFile(input: {
  connection: Pick<WorkspaceGitClient, "readFile" | "subscribeFile"> | null;
  cwd: string | null;
  path: string | null;
  enabled: boolean;
  liveUpdates: boolean;
}) {
  const [model] = useState(() => new LiveFileModel());
  const session = useMemo<LiveFileSession | null>(() => {
    if (!input.connection) return null;
    const connection = input.connection;
    return {
      subscribe(target, onVersion) {
        return connection.subscribeFile(target, onVersion);
      },
      read(target) {
        return connection.readFile(
          target.cwd,
          target.path,
          undefined,
          SOURCE_PRESENTATION_BUDGETS.plain,
        );
      },
    };
  }, [input.connection]);

  useEffect(() => {
    if (!input.enabled || !session || !input.cwd || !input.path) {
      model.close();
      return;
    }
    model.open({
      session,
      target: { cwd: input.cwd, path: input.path },
      liveUpdates: input.liveUpdates,
    });
    return () => model.close();
  }, [input.cwd, input.enabled, input.liveUpdates, input.path, model, session]);

  const snapshot = useSyncExternalStore(model.subscribe, model.getSnapshot, model.getSnapshot);
  return {
    file: snapshot.observation?.status === "ready" ? snapshot.observation.file : null,
    error: snapshot.read.status === "error" ? snapshot.read.error : null,
    // Effects start reads after the first render. An enabled target is therefore
    // already in the producer's initial/retargeting display state.
    isFetching:
      input.enabled &&
      (snapshot.read.status === "pending" ||
        (snapshot.read.status === "idle" && snapshot.observation === null)),
    isRetrying: snapshot.read.status === "pending" && snapshot.read.requested,
    refresh: model.refresh,
    model,
    snapshot,
  };
}
