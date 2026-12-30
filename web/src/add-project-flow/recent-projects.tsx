import { useId, useLayoutEffect, useReducer, useRef } from "react";
import { useTranslation } from "react-i18next";
import { useFetchQuery } from "@/data/query";
import { useQueryClient } from "@tanstack/react-query";
import type {
  DaemonConnection,
  ProjectDiscoveryPayload,
  ProjectListPayload,
} from "@/daemon/daemon-connection";
import { parseServerInfoStatusPayload } from "@/protocol/server-info";
import {
  getHostRuntimeStore,
  useHostRuntimeConnection,
  useHostRuntimeConnectionEpoch,
  useHostRuntimeIsConnected,
} from "@/runtime/host-runtime";
import { normalizeProjectDescriptor, useSessionStore } from "@/stores/session-store";
import { Button } from "@/ui/button";
import { Checkbox } from "@/ui/checkbox";
import { useRouter } from "@/platform/navigation";
import { buildNewWorkspaceRoute } from "@/utils/host-routes";

type Added = ProjectListPayload["projects"][number];
type Suggestion = ProjectDiscoveryPayload["suggestions"][number];
interface Review {
  choices: Map<string, boolean>;
  failed: Map<string, Suggestion>;
  registered: Map<string, Added>;
  pending: string[];
  submitted: boolean;
  skipped: boolean;
}
type Action =
  | { type: "toggle"; path: string; checked: boolean }
  | { type: "start"; paths: string[] }
  | { type: "settled"; row: Suggestion; project?: Added | null }
  | { type: "skip" };

function review(state: Review, action: Action): Review {
  switch (action.type) {
    case "toggle":
      return { ...state, choices: new Map(state.choices).set(action.path, action.checked) };
    case "start":
      return { ...state, pending: action.paths, submitted: true };
    case "settled": {
      const failed = new Map(state.failed);
      const registered = new Map(state.registered);
      const path = action.row.rootPath;
      if (action.project) {
        failed.delete(path);
        registered.set(action.project.projectId, action.project);
      } else failed.set(path, action.row);
      return {
        ...state,
        failed,
        registered,
        pending: state.pending.slice(1),
        choices: new Map(state.choices).set(path, false),
      };
    }
    case "skip":
      return { ...state, skipped: true };
  }
}

export function RecentProjects({ serverId }: { serverId: string }) {
  const connection = useHostRuntimeConnection(serverId);
  const connected = useHostRuntimeIsConnected(serverId);
  const epoch = useHostRuntimeConnectionEpoch(serverId);
  const permissions = useSessionStore((s) => s.sessions[serverId]?.serverInfo?.permissions);
  const [revision, reset] = useReducer((n: number) => n + 1, 0);
  const live = useRef(false);
  const canAdd = permissions?.includes("workspace.manage") ?? false;
  const canRead = permissions?.includes("workspace.read") ?? false;
  useLayoutEffect(() => {
    if (!connection || !connected || !canRead) return;
    live.current = true;
    const off = connection.host.on("status", (message) => {
      if (message.type !== "status") return;
      const info = parseServerInfoStatusPayload(message.payload);
      if (
        info?.scopeChanged ||
        (info?.permissions &&
          (!info.permissions.includes("workspace.read") ||
            info.permissions.includes("workspace.manage") !== canAdd))
      ) {
        live.current = false;
        reset();
      }
    });
    return () => {
      live.current = false;
      off();
    };
  }, [connection, connected, canRead, canAdd, epoch, revision]);
  if (!connected || !connection || !canRead) return null;
  return (
    <ReviewFolders
      key={`${epoch}:${revision}:${canAdd}`}
      serverId={serverId}
      connection={connection}
      epoch={epoch}
      canAdd={canAdd}
      authorized={live}
    />
  );
}

function useReview({
  serverId,
  connection,
  epoch,
  canAdd,
  authorized,
}: {
  serverId: string;
  connection: DaemonConnection;
  epoch: number;
  canAdd: boolean;
  authorized: React.RefObject<boolean>;
}) {
  const client = useQueryClient();
  const router = useRouter();
  const instance = useId();
  const key = ["project-discovery", serverId, instance];
  const addedKey = ["project-list", serverId, instance];
  const active = useRef(false);
  const submitting = useRef(false);
  const [state, dispatch] = useReducer(review, {
    choices: new Map(),
    failed: new Map<string, Suggestion>(),
    registered: new Map<string, Added>(),
    pending: [],
    submitted: false,
    skipped: false,
  });
  useLayoutEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
    };
  }, []);
  function current() {
    const snapshot = getHostRuntimeStore().getSnapshot(serverId);
    return (
      active.current &&
      authorized.current &&
      snapshot?.daemonConnection === connection &&
      snapshot.connectionEpoch === epoch &&
      snapshot.connectionStatus === "online"
    );
  }
  const options = {
    retry: false,
    gcTime: 0,
    staleTimeMs: 30000,
    dataShape: "value" as const,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  };
  const added = useFetchQuery({
    ...options,
    queryKey: addedKey,
    queryFn: () => connection.workspaceGit.listProjects(),
  });
  const discovery = useFetchQuery({
    ...options,
    queryKey: key,
    queryFn: ({ signal }) =>
      connection.workspaceGit.discoverProjects((snapshot) => {
        if (!signal.aborted && current()) client.setQueryData(key, snapshot);
      }),
  });
  const byId = new Map(state.registered);
  for (const project of added.data?.projects ?? []) byId.set(project.projectId, project);
  const projects = Array.from(byId.values());
  const existing = new Set(projects.map((p) => p.projectRootPath));
  // Failed folders can disappear from history while the user restores them.
  const suggestions = new Map(state.failed);
  for (const row of discovery.data?.suggestions ?? []) suggestions.set(row.rootPath, row);
  const rows = Array.from(suggestions.values()).filter((row) => !existing.has(row.rootPath));
  const busy = state.pending.length > 0;
  const partial = discovery.isError || added.isError || discovery.data?.partial;
  const loading = discovery.isFetching || added.isFetching;
  function checked(row: Suggestion) {
    if (busy) return state.pending.includes(row.rootPath);
    return state.choices.get(row.rootPath) ?? (!state.submitted && row.sessionCount >= 3);
  }
  const selected = rows.filter(checked);
  async function submit(batch: Suggestion[]) {
    const paths = batch.map((row) => row.rootPath);
    if (!canAdd || submitting.current || !paths.length || !current()) return;
    submitting.current = true;
    dispatch({ type: "start", paths });
    try {
      for (const row of batch) {
        if (!current()) return;
        const result = await connection.workspaceGit.addProject(row.rootPath).catch(() => null);
        if (!current()) return;
        const project = result?.project;
        if (project) {
          getHostRuntimeStore().acceptProjectSnapshot(
            serverId,
            normalizeProjectDescriptor(project),
          );
        }
        dispatch({ type: "settled", row, project });
      }
    } finally {
      submitting.current = false;
    }
  }
  function refresh() {
    void discovery.refetch();
    void added.refetch();
  }
  function skip() {
    dispatch({ type: "skip" });
  }
  function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    void submit(selected);
  }
  return {
    projects: projects.map((p) => ({
      projectId: p.projectId,
      projectDisplayName: p.projectDisplayName,
      projectRootPath: p.projectRootPath,
      open: () => router.push(buildNewWorkspaceRoute({ serverId, projectId: p.projectId })),
    })),
    rows: rows.map((row) => ({
      name: row.name,
      rootPath: row.rootPath,
      sessionCount: row.sessionCount,
      lastActivityAt: row.lastActivityAt,
      checked: checked(row),
      failed: state.failed.has(row.rootPath),
      change: (value: boolean | "indeterminate") =>
        dispatch({ type: "toggle", path: row.rootPath, checked: value === true }),
      retry: () => void submit([row]),
    })),
    busy,
    partial,
    loading,
    selected,
    handleSubmit,
    refresh,
    skip,

    state,
  };
}

function ReviewFolders(props: Parameters<typeof useReview>[0]) {
  const { canAdd } = props;
  const { t, i18n } = useTranslation();

  const {
    projects,
    rows,
    busy,
    partial,
    loading,
    selected,
    handleSubmit,
    refresh,
    skip,

    state,
  } = useReview(props);
  return (
    <section className="flex w-full max-w-[452px] flex-col gap-3 text-sm">
      {projects.length > 0 && (
        <div className="space-y-1">
          <h2 className="font-medium">{t("projectPicker.added")}</h2>
          <div className="max-h-40 overflow-y-auto">
            {projects.map((p) => {
              return (
                <Button
                  variant="ghost"
                  type="button"
                  key={p.projectId}
                  className="flex h-auto w-full items-center justify-between gap-2 rounded-lg px-2 py-2 text-left hover:bg-muted"
                  onClick={p.open}
                >
                  <span className="min-w-0">
                    <span className="block truncate font-medium">{p.projectDisplayName}</span>
                    <span
                      className="block truncate text-xs text-muted-foreground"
                      title={p.projectRootPath}
                    >
                      {p.projectRootPath}
                    </span>
                  </span>
                  <span className="shrink-0 text-xs text-primary">{t("newWorkspace.title")}</span>
                </Button>
              );
            })}
          </div>
        </div>
      )}
      {!state.skipped && (
        <form className="space-y-2" onSubmit={handleSubmit}>
          <h2 className="font-medium">{t("openProject.recent.title")}</h2>
          <div role="status" className="text-xs text-muted-foreground">
            {loading && <p>{t("openProject.recent.loading")}</p>}
            {partial && <p>{t("openProject.recent.partial")}</p>}
            {!loading && !partial && !rows.length && <p>{t("openProject.recent.empty")}</p>}
          </div>
          {rows.length > 0 && (
            <div className="max-h-[32dvh] divide-y overflow-y-auto rounded-xl border">
              {rows.map((row) => {
                return (
                  <div key={row.rootPath} className="flex items-center gap-2 px-3 py-2">
                    <label className="flex min-w-0 flex-1 items-center gap-3">
                      <Checkbox
                        checked={row.checked}
                        disabled={busy || !canAdd}
                        onCheckedChange={row.change}
                      />
                      <span className="min-w-0">
                        <span className="block truncate font-medium">{row.name}</span>
                        <span className="block break-all text-xs text-muted-foreground">
                          {row.rootPath}
                        </span>
                        <span className="text-xs text-muted-foreground">
                          {t("openProject.recent.activity", {
                            count: row.sessionCount,
                            date: new Date(row.lastActivityAt).toLocaleDateString(i18n.language),
                          })}
                        </span>
                      </span>
                    </label>
                    {row.failed && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={busy}
                        aria-label={t("openProject.recent.retryFolder", { name: row.name })}
                        onClick={row.retry}
                      >
                        {t("openProject.recent.retry")}
                      </Button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
          <div className="flex flex-wrap items-center gap-2">
            {canAdd && rows.length > 0 && (
              <Button type="submit" disabled={busy || !selected.length}>
                {busy
                  ? t("openProject.recent.pending")
                  : t("openProject.recent.add", { count: selected.length })}
              </Button>
            )}
            {rows.length > 0 && (
              <Button type="button" variant="ghost" disabled={busy} onClick={skip}>
                {t("openProject.recent.skip")}
              </Button>
            )}
            {partial && !loading && (
              <Button type="button" variant="outline" disabled={busy} onClick={refresh}>
                {t("openProject.recent.refresh")}
              </Button>
            )}
          </div>
        </form>
      )}
    </section>
  );
}
