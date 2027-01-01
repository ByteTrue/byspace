import { expect, it, vi } from "vitest";
import type { ArchivedWorkspace } from "./hosts";
import { holdLatestArchivedWorkspaces } from "./preview";

const fixture = vi.hoisted(() => ({
  rows: [] as ArchivedWorkspace[],
  active: new Set<string>(),
  listeners: new Set<() => void>(),
}));

vi.mock("./head", () => ({
  readWorkspaceHead: () => ({
    rows: fixture.rows.map((workspace) => ({ workspace, background: false })),
  }),
}));
vi.mock("./host-search", () => ({
  connectedArchiveHosts: () => ({ listing: [{ serverId: "sample", head: {} }] }),
  isWorkspaceActive: (_serverId: string, id: string) => fixture.active.has(id),
}));
vi.mock("@/stores/session-store", () => ({
  useSessionStore: {
    subscribe(callback: (current: object, previous: object) => void) {
      const notify = () => callback({ sessions: {} }, { sessions: {} });
      fixture.listeners.add(notify);
      return () => fixture.listeners.delete(notify);
    },
  },
}));

function row(id: string, time: number): ArchivedWorkspace {
  return {
    key: "sample:" + id,
    serverId: "sample",
    workspaceId: id,
    name: id + time,
    projectName: null,
    projectKey: null,
    branch: null,
    archivedAt: new Date(time),
    agents: [],
  };
}

it("never reinserts a restored workspace into a held preview, even if archived again", () => {
  const [a, b, c, newer] = [row("A", 2), row("B", 1), row("C", 3), row("A", 4)] as const;
  const notify = () => fixture.listeners.forEach((listener) => listener());
  const onChange = vi.fn();
  fixture.rows = [b, a];
  const held = holdLatestArchivedWorkspaces({ includeBackground: false, onChange });
  try {
    const initial = held.get();
    expect(initial).toEqual([a, b]);
    fixture.rows = [c, a];
    notify();
    expect(held.get()).toBe(initial);
    expect(onChange).not.toHaveBeenCalled();

    fixture.active.add("A");
    fixture.rows = [c, b];
    notify();
    const remaining = held.get();
    expect(remaining).toEqual([b]);
    expect(onChange).toHaveBeenCalledTimes(1);

    fixture.active.delete("A");
    fixture.rows = [c, newer];
    notify();
    expect(held.get()).toBe(remaining);
    expect(onChange).toHaveBeenCalledTimes(1);
  } finally {
    held.release();
  }
  expect(fixture.listeners.size).toBe(0);
  notify();
  expect(onChange).toHaveBeenCalledTimes(1);
  const reopened = holdLatestArchivedWorkspaces({ includeBackground: false, onChange });
  try {
    expect(reopened.get()).toEqual([newer, c]);
  } finally {
    reopened.release();
  }
  expect(fixture.listeners.size).toBe(0);
});
