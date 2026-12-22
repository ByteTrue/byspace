import "../index.css";
import { useLayoutEffect } from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import { useToastApi, type ToastApi } from "@/widgets/toast-host";
import { createWorkspaceArchiveUndo, type WorkspaceArchiveUndoEntry } from "./archive-undo";

function Capture({ ready }: { ready: (toast: ToastApi) => void }) {
  const toast = useToastApi();
  useLayoutEffect(() => ready(toast), [toast, ready]);
  return null;
}

it("renders the archive Undo action and preserves its deadline when a leftover arrives", async () => {
  await i18n.changeLanguage("en");
  vi.useFakeTimers();
  let undone = 0;
  let committed = 0;
  let toast!: ToastApi;
  let finish!: (value: {
    status: "archived";
    directoryLeftBehind: { path: string; reason: string };
  }) => void;
  const done = new Promise<{
    status: "archived";
    directoryLeftBehind: { path: string; reason: string };
  }>((resolve) => {
    finish = resolve;
  });
  const service = createWorkspaceArchiveUndo({
    now: Date.now,
    begin: () => ({
      done,
      undo: async () => {
        undone++;
      },
      commit: () => {
        committed++;
      },
      release() {},
      isListed: () => false,
    }),
  });
  const entry: WorkspaceArchiveUndoEntry = {
    workspace: { serverId: "host", workspaceId: "one" },
    onArchiveCommitted() {},
    connection: {
      archiveWorkspace: async () => {
        throw new Error("unused adapter");
      },
      undoWorkspaceArchive: async () => {
        throw new Error("unused adapter");
      },
    },
  };
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  try {
    flushSync(() =>
      root.render(
        <ToastProvider>
          <Capture
            ready={(api) => {
              toast = api;
            }}
          />
        </ToastProvider>,
      ),
    );
    let archiving!: ReturnType<typeof service.archive>;
    const startedAt = Date.now();
    flushSync(() => {
      archiving = service.archive({ entries: [entry], toast });
    });
    await expect.element(page.getByTestId("workspace-archived-toast")).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Undo", exact: true })).toBeVisible();
    flushSync(() => vi.advanceTimersByTime(4000));
    finish({ status: "archived", directoryLeftBehind: { path: "/repo/one", reason: "locked" } });
    await archiving;
    await expect
      .element(page.getByTestId("workspace-archived-toast"))
      .toHaveTextContent("/repo/one");
    const text = page.getByTestId("workspace-archived-toast").element().textContent;
    expect(text?.match(/Workspace archived/g)).toHaveLength(1);
    flushSync(() => vi.advanceTimersByTime(startedAt + 5999 - Date.now()));
    await expect.element(page.getByRole("button", { name: "Undo", exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Undo", exact: true }).click();
    expect(undone).toBe(1);
    expect(committed).toBe(0);
    flushSync(() => vi.advanceTimersByTime(10000));
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  } finally {
    flushSync(() => root.unmount());
    container.remove();
    vi.useRealTimers();
  }
});
