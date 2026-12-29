import type { ToastApi, ToastDismissReason } from "@/widgets/toast-host";
import { i18n } from "@/i18n/i18next";
import {
  beginOptimisticWorkspaceArchive,
  formatDirectoryLeftBehindMessage,
  isWorkspaceListed,
  isWorkspaceArchiveCurrent,
  releaseWorkspaceArchive,
  undoWorkspaceArchiveOptimistically,
  type WorkspaceArchiveOutcome,
  type WorkspaceArchiveTarget,
  type WorkspaceArchiveUndoConnection,
} from "./workspace-archive";
import { WorkspaceArchivedToast } from "./workspace-archived-toast";

export interface WorkspaceArchiveUndoEntry {
  connection: WorkspaceArchiveUndoConnection;
  workspace: WorkspaceArchiveTarget;
  force?: boolean;
  review?: string;
  name?: string;
  onArchiveCommitted: () => void;
}

export interface WorkspaceArchiveTask {
  done: Promise<WorkspaceArchiveOutcome>;
  undo: () => Promise<void>;
  commit: () => void;
  release: () => void;
  isListed: () => boolean;
}

export interface WorkspaceArchiveUndoPort {
  begin: (entry: WorkspaceArchiveUndoEntry) => WorkspaceArchiveTask;
  now: () => number;
}

export interface WorkspaceArchiveBatchFailure {
  workspace: WorkspaceArchiveTarget;
  error: unknown;
}

export interface WorkspaceArchiveBatchResult {
  failures: WorkspaceArchiveBatchFailure[];
  archiveMore: (
    entries: readonly WorkspaceArchiveUndoEntry[],
  ) => Promise<WorkspaceArchiveBatchResult>;
}

interface RunningEntry {
  input: WorkspaceArchiveUndoEntry;
  task: WorkspaceArchiveTask;
  status: "pending" | "failed" | WorkspaceArchiveOutcome["status"];
  committed: boolean;
}

interface ArchiveWarning {
  window: ArchiveWindow;
  entry: RunningEntry;
  message: string;
}

interface ArchiveBatchInput {
  entries: readonly WorkspaceArchiveUndoEntry[];
  toast: ToastApi;
}

interface ArchiveWindow {
  phase: "open" | "closed" | "undone";
  entries: RunningEntry[];
  toast: ToastApi;
  id: string;
  updateKey: object;
  startedAt: number;
  notes: Map<string, string>;
  warnings: string[];
  lateWarnings: ArchiveWarning[];
  undo: () => boolean;
  close: (reason?: ToastDismissReason) => void;
}

function workspaceKey(workspace: WorkspaceArchiveTarget): string {
  return JSON.stringify([workspace.serverId, workspace.workspaceId]);
}

function cleanupWarning(outcome: WorkspaceArchiveOutcome): string | null {
  if (outcome.status !== "archived") return null;
  if (outcome.directoryLeftBehind)
    return formatDirectoryLeftBehindMessage(outcome.directoryLeftBehind);
  return outcome.cleanupIncomplete
    ? i18n.t("workspace.git.actions.archiveWarning.incomplete")
    : null;
}

export function createWorkspaceArchiveUndo(port: WorkspaceArchiveUndoPort) {
  const open: ArchiveWindow[] = [];
  const running = new Map<string, RunningEntry>();
  let nextId = 0;

  function forget(window: ArchiveWindow): void {
    const index = open.indexOf(window);
    if (index >= 0) open.splice(index, 1);
  }

  function finish(entry: RunningEntry): void {
    if (entry.status === "pending" || entry.committed) return;
    entry.committed = true;
    if (entry.status === "archived" && !entry.task.isListed()) entry.task.commit();
    entry.task.release();
    const key = workspaceKey(entry.input.workspace);
    if (running.get(key) === entry) running.delete(key);
  }

  function queueWarning({ window, entry, message }: ArchiveWarning): void {
    window.toast.whenIdle({
      callback: () => {
        if (window.phase === "undone" || entry.task.isListed()) return;
        window.toast.show(`${i18n.t("sidebar.workspace.toasts.archived")}\n${message}`, {
          variant: "warning",
          durationMs: 5000,
        });
      },
    });
  }

  function recordWarning({ window, entry, message }: ArchiveWarning): void {
    if (window.phase === "undone" || entry.task.isListed()) return;
    if (window.phase === "closed") {
      queueWarning({ window, entry, message });
      return;
    }
    window.warnings.push(message);
    if (port.now() - window.startedAt > 1000) window.lateWarnings.push({ window, entry, message });
  }

  function render(window: ArchiveWindow): void {
    const count = window.entries.filter(
      (entry) => entry.status !== "failed" && entry.status !== "canceled",
    ).length;
    const uncertain = window.entries.some((entry) => entry.status === "unknown");
    const message = [...window.notes.values(), ...window.warnings].join("\n") || undefined;
    let variant: "error" | "warning" | "success" = "success";
    if (uncertain || window.warnings.length) variant = "warning";
    if (window.notes.size) variant = "error";
    window.toast.show(
      <WorkspaceArchivedToast
        uncertain={uncertain}
        count={count}
        message={message}
        onUndo={window.undo}
      />,
      {
        id: window.id,
        updateKey: window.updateKey,
        durationMs: 6000,
        testID: "workspace-archived-toast",
        variant,
        onDismiss: window.close,
      },
    );
  }

  function openWindow(toast: ToastApi, entries: RunningEntry[]): ArchiveWindow {
    const window: ArchiveWindow = {
      phase: "open",
      entries,
      toast,
      id: `workspace-archive-${++nextId}`,
      updateKey: {},
      startedAt: port.now(),
      notes: new Map(),
      warnings: [],
      lateWarnings: [],
      close() {
        if (window.phase !== "open") return;
        window.phase = "closed";
        forget(window);
        for (const entry of window.entries) finish(entry);
        for (const warning of window.lateWarnings) queueWarning(warning);
      },
      undo() {
        if (window.phase !== "open") return false;
        window.phase = "undone";
        forget(window);
        toast.dismiss(window.id);
        const undoable = window.entries.filter((entry) => {
          if (entry.status === "failed" || entry.status === "canceled") return false;
          if (!entry.task.isListed()) return true;
          // A remote restore wins. Replaying the local agent snapshot here would
          // resurrect sessions that client deliberately left in History.
          if (entry.status === "pending") entry.status = "canceled";
          finish(entry);
          return false;
        });
        for (const entry of undoable) running.delete(workspaceKey(entry.input.workspace));
        void Promise.allSettled(undoable.map((entry) => entry.task.undo())).then((results) => {
          const failed = results.flatMap((result, index) =>
            result.status === "rejected"
              ? [undoable[index].input.name ?? undoable[index].input.workspace.workspaceId]
              : [],
          );
          if (failed.length) {
            toast.whenIdle({
              callback: () =>
                toast.error(
                  `${i18n.t("sidebar.workspace.toasts.undoArchiveFailed")}: ${failed.join(", ")}`,
                ),
            });
          }
          return undefined;
        });
        return true;
      },
    };
    open.push(window);
    render(window);
    return window;
  }

  async function archive(
    input: ArchiveBatchInput,
    joining?: ArchiveWindow,
  ): Promise<WorkspaceArchiveBatchResult> {
    const entries: RunningEntry[] = [];
    for (const entry of input.entries) {
      const key = workspaceKey(entry.workspace);
      if (running.has(key)) continue;
      const started: RunningEntry = {
        input: entry,
        task: port.begin(entry),
        status: "pending",
        committed: false,
      };
      running.set(key, started);
      entries.push(started);
    }
    const failures: WorkspaceArchiveBatchFailure[] = [];
    if (!entries.length)
      return { failures, archiveMore: (more) => archive({ ...input, entries: more }, joining) };
    let window: ArchiveWindow;
    if (joining?.phase === "open") {
      window = joining;
      window.entries.push(...entries);
      // Confirming a late risk joins the original offer, not a fresh six seconds.
      for (const entry of entries) window.notes.delete(workspaceKey(entry.input.workspace));
      render(window);
    } else {
      window = openWindow(input.toast, entries);
    }
    await Promise.all(
      entries.map(async (entry) => {
        try {
          const outcome = await entry.task.done;
          entry.status = outcome.status;
          const message = cleanupWarning(outcome);
          if (message) recordWarning({ window, entry, message });
        } catch (error) {
          entry.status = "failed";
          if (window.phase !== "undone") {
            failures.push({ workspace: entry.input.workspace, error });
            const detail =
              error instanceof Error
                ? error.message
                : i18n.t("sidebar.workspace.toasts.archiveFailed");
            const name = entry.input.name ?? entry.input.workspace.workspaceId;
            const message = `${name}: ${detail}`;
            window.notes.set(workspaceKey(entry.input.workspace), message);
            if (window.phase === "closed") {
              window.toast.whenIdle({ callback: () => window.toast.error(message) });
            }
          }
        }
        if (entry.status === "failed" || entry.status === "canceled") {
          entry.task.release();
          const key = workspaceKey(entry.input.workspace);
          if (running.get(key) === entry) running.delete(key);
        }
        if (window.phase === "closed") finish(entry);
        if (window.phase === "undone") return;
        const hasUndoable = window.entries.some(
          (item) => item.status !== "failed" && item.status !== "canceled",
        );
        if (window.phase === "open" && hasUndoable) render(window);
        if (window.phase === "open" && !hasUndoable) {
          window.close();
          window.toast.dismiss(window.id);
          if (window.notes.size) {
            window.toast.whenIdle({
              callback: () => window.toast.error([...window.notes.values()].join("\n")),
            });
          }
        }
      }),
    );
    return { failures, archiveMore: (more) => archive({ ...input, entries: more }, window) };
  }

  return {
    archive,
    undoLatest: (): boolean => open.at(-1)?.undo() ?? false,
  };
}

export const workspaceArchiveUndo = createWorkspaceArchiveUndo({
  now: Date.now,
  begin(entry) {
    const started = beginOptimisticWorkspaceArchive(entry);
    return {
      done: started.done,
      undo: () => undoWorkspaceArchiveOptimistically({ ...entry, snapshot: started.snapshot }),
      commit: () => {
        if (isWorkspaceArchiveCurrent(entry.workspace, started.snapshot))
          entry.onArchiveCommitted();
      },
      release: () => releaseWorkspaceArchive(entry.workspace, started.snapshot),
      isListed: () => isWorkspaceListed(entry.workspace),
    };
  },
});
