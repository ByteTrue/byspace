import { describe, expect, it } from "vitest";
import type { ReactNode } from "react";
import type { ToastApi, ToastShowOptions } from "@/widgets/toast-host";
import {
  createWorkspaceArchiveUndo,
  type WorkspaceArchiveUndoPort,
  type WorkspaceArchiveTask,
} from "./archive-undo";
import type { WorkspaceArchiveOutcome, WorkspaceArchiveUndoConnection } from "./workspace-archive";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

function fixture() {
  let now = 0;
  const calls: string[] = [];
  const replies = new Map<string, ReturnType<typeof deferred<WorkspaceArchiveOutcome>>>();
  const undoReplies = new Map<string, ReturnType<typeof deferred<void>>>();
  const listed = new Set<string>();
  const port: WorkspaceArchiveUndoPort = {
    now: () => now,
    begin(entry): WorkspaceArchiveTask {
      const id = entry.workspace.workspaceId;
      calls.push(`archive:${id}`);
      const reply = deferred<WorkspaceArchiveOutcome>();
      const undoReply = deferred<void>();
      replies.set(id, reply);
      undoReplies.set(id, undoReply);
      return {
        done: reply.promise,
        undo: () => {
          calls.push(`undo:${id}`);
          listed.add(id);
          return undoReply.promise;
        },
        commit: () => {
          calls.push(`commit:${id}`);
        },
        release: () => {},
        isListed: () => listed.has(id),
      };
    },
  };
  let current: ToastShowOptions | null = null;
  const shown: Array<{ content: ReactNode; options: ToastShowOptions }> = [];
  const idle: Array<() => void> = [];
  const toast: ToastApi = {
    show(content, options = {}) {
      const previous = current;
      current = options;
      shown.push({ content, options });
      if (previous && previous.updateKey !== options.updateKey) previous.onDismiss?.("replaced");
    },
    dismiss(id) {
      if (current?.id !== id) return;
      const previous = current;
      current = null;
      previous.onDismiss?.("dismissed");
      while (idle.length) {
        if (current) break;
        idle.shift()!();
      }
    },
    whenIdle({ callback }) {
      if (current) idle.push(callback);
      else callback();
    },
    copied() {},
    error(message) {
      toast.show(message, { variant: "error" });
    },
  };
  const connection: WorkspaceArchiveUndoConnection = {
    archiveWorkspace: async () => {
      throw new Error("port should own archive");
    },
    undoWorkspaceArchive: async () => {
      throw new Error("port should own undo");
    },
  };
  const entry = (workspaceId: string) => ({
    connection,
    workspace: { serverId: "host", workspaceId },
    onArchiveCommitted() {},
  });
  return {
    service: createWorkspaceArchiveUndo(port),
    toast,
    shown,
    calls,
    replies,
    undoReplies,
    listed,
    entry,
    advance: (ms: number) => {
      now += ms;
    },
    dismiss: () => toast.dismiss(current!.id!),
  };
}

const archived: WorkspaceArchiveOutcome = { status: "archived", directoryLeftBehind: null };

describe("workspace archive Undo offer", () => {
  it("keeps Undo available without committing layout after a lost response", async () => {
    const f = fixture();
    const result = f.service.archive({ entries: [f.entry("one")], toast: f.toast });
    f.replies.get("one")!.resolve({ status: "unknown" });
    await result;
    expect(f.service.undoLatest()).toBe(true);
    expect(f.calls).toEqual(["archive:one", "undo:one"]);
  });
  it("reports failed Undo without replacing a newer action", async () => {
    const f = fixture();
    const archive = f.service.archive({ entries: [f.entry("one")], toast: f.toast });
    f.service.undoLatest();
    f.toast.show("new action", { id: "new" });
    const reply = f.undoReplies.get("one")!;
    reply.reject(new Error("disconnected"));
    await reply.promise.catch(() => undefined);
    await Promise.resolve();
    expect(f.shown.at(-1)!.content).toBe("new action");
    f.toast.dismiss("new");
    expect(f.shown.at(-1)!.content).toEqual(
      expect.stringContaining("Couldn't undo the archive: one"),
    );
    f.replies.get("one")!.resolve({ status: "canceled" });
    await archive;
    expect(f.calls).toEqual(["archive:one", "undo:one"]);
  });

  it("updates a late leftover in place, then queues five seconds without replacing a newer action", async () => {
    const f = fixture();
    const result = f.service.archive({ entries: [f.entry("one")], toast: f.toast });
    f.advance(4000);
    f.replies.get("one")!.resolve({
      status: "archived",
      directoryLeftBehind: { path: "/repo/one", reason: "locked" },
    });
    await result;
    expect(f.shown.at(-1)!.options).toMatchObject({
      variant: "warning",
      updateKey: f.shown[0].options.updateKey,
      durationMs: 6000,
    });
    f.toast.show("another action", { id: "another", durationMs: 6000 });
    expect(f.shown.at(-1)!.content).toBe("another action");
    f.toast.dismiss("another");
    expect(f.shown.at(-1)).toMatchObject({
      content: expect.stringContaining("/repo/one"),
      options: { durationMs: 5000, variant: "warning" },
    });
  });

  it("never surfaces an undone archive's late diagnostic", async () => {
    const f = fixture();
    const result = f.service.archive({ entries: [f.entry("one")], toast: f.toast });
    f.service.undoLatest();
    f.replies.get("one")!.resolve({
      status: "archived",
      directoryLeftBehind: { path: "/repo/one", reason: "locked" },
    });
    await result;
    f.undoReplies.get("one")!.resolve();
    expect(f.shown).toHaveLength(1);
    expect(f.calls).toEqual(["archive:one", "undo:one"]);
  });

  it("keeps successful entries undoable after a partial batch failure and ignores duplicate triggers", async () => {
    const f = fixture();
    const result = f.service.archive({
      entries: [f.entry("one"), f.entry("two"), f.entry("one")],
      toast: f.toast,
    });
    expect(f.calls).toEqual(["archive:one", "archive:two"]);
    f.replies.get("one")!.resolve(archived);
    f.replies.get("two")!.reject(new Error("refused"));
    const settled = await result;
    expect(settled.failures).toEqual([
      { workspace: { serverId: "host", workspaceId: "two" }, error: new Error("refused") },
    ]);
    expect(f.shown.at(-1)!.options.updateKey).toBe(f.shown[0].options.updateKey);
    expect(f.service.undoLatest()).toBe(true);
    expect(f.calls).toEqual(["archive:one", "archive:two", "undo:one"]);
    f.undoReplies.get("one")!.resolve();
    expect(f.service.undoLatest()).toBe(false);
  });

  it("joins a confirmed retry without losing Undo for earlier successes", async () => {
    const f = fixture();
    const first = f.service.archive({ entries: [f.entry("one"), f.entry("two")], toast: f.toast });
    f.replies.get("one")!.resolve(archived);
    f.replies.get("two")!.reject(new Error("confirm new risk"));
    const batch = await first;
    f.advance(4000);
    const retry = batch.archiveMore([f.entry("two")]);
    expect(f.shown.at(-1)!.options.updateKey).toBe(f.shown[0].options.updateKey);
    expect(f.service.undoLatest()).toBe(true);
    expect(f.calls).toEqual(["archive:one", "archive:two", "archive:two", "undo:one", "undo:two"]);
    f.replies.get("two")!.resolve({ status: "canceled" });
    f.undoReplies.get("one")!.resolve();
    f.undoReplies.get("two")!.resolve();
    await retry;
  });

  it("does not undo a workspace already restored by another client", async () => {
    const f = fixture();
    const result = f.service.archive({ entries: [f.entry("one"), f.entry("two")], toast: f.toast });
    f.replies.get("one")!.resolve(archived);
    f.replies.get("two")!.resolve(archived);
    await result;
    f.listed.add("one");
    f.service.undoLatest();
    expect(f.calls).toEqual(["archive:one", "archive:two", "undo:two"]);
    f.undoReplies.get("two")!.resolve();
    const next = f.service.archive({ entries: [f.entry("one")], toast: f.toast });
    f.replies.get("one")!.resolve(archived);
    await next;
    expect(f.calls.at(-1)).toBe("archive:one");
  });

  it("does not purge a workspace restored by another client before expiry", async () => {
    const f = fixture();
    const result = f.service.archive({ entries: [f.entry("one")], toast: f.toast });
    f.replies.get("one")!.resolve(archived);
    await result;
    f.listed.add("one");
    f.dismiss();
    expect(f.calls).toEqual(["archive:one"]);
  });

  it("starts immediately, offers six seconds, and commits only after dismissal and acknowledgement", async () => {
    const f = fixture();
    const result = f.service.archive({ entries: [f.entry("one")], toast: f.toast });
    expect(f.calls).toEqual(["archive:one"]);
    expect(f.shown[0].options).toMatchObject({
      durationMs: 6000,
      testID: "workspace-archived-toast",
    });
    f.dismiss();
    expect(f.calls).toEqual(["archive:one"]);
    f.replies.get("one")!.resolve(archived);
    await result;
    expect(f.calls).toEqual(["archive:one", "commit:one"]);
  });
});
