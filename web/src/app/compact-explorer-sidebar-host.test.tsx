// @vitest-environment jsdom
import { useContext, useLayoutEffect } from "react";
import { act, render } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router";
import { CompactExplorerSidebarHost } from "./compact-explorer-sidebar-host";
import { CompactPreviewContext } from "@/screens/workspace/compact-preview";

const selection = vi.hoisted(() => ({ serverId: "host-a", workspaceId: "workspace" }));
vi.mock("@/stores/navigation-active-workspace-store", () => ({
  useActiveWorkspaceSelection: () => selection,
}));
vi.mock("@/stores/session-store-hooks", () => ({
  useWorkspace: () => ({ workspaceDirectory: "/repo" }),
}));
vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => null,
  useHostRuntimeIsConnected: () => true,
}));
vi.mock("@/screens/workspace/use-workspace-checkout-status", () => ({
  useWorkspaceCheckoutStatus: () => ({ checkoutQuery: {} }),
}));
vi.mock("@/app/compact-explorer-sidebar", () => ({ CompactExplorerSidebar: () => null }));
vi.mock("@/git/diff-document/workspace-cache", () => ({
  DiffDocumentWorkspaceCacheProvider: () => null,
}));
vi.mock("@/screens/workspace/compact-preview", async () => ({
  CompactPreviewContext: (await import("react")).createContext(null),
}));
vi.mock("@/utils/host-routes", () => ({ parseHostWorkspaceRouteFromPathname: () => selection }));

it("never mounts the previous host's preview when switching to the same workspace ID on another host", () => {
  const seen: string[] = [];
  function Reader() {
    const context = useContext(CompactPreviewContext);
    useLayoutEffect(() => {
      if (context?.preview) seen.push(context.key);
    });
    return (
      <button
        type="button"
        onClick={() => context?.setPreview({ kind: "agent", agentId: "child" })}
      >
        Preview
      </button>
    );
  }
  const view = () => (
    <MemoryRouter>
      <CompactExplorerSidebarHost enabled>
        <Reader />
      </CompactExplorerSidebarHost>
    </MemoryRouter>
  );
  const rendered = render(view());
  try {
    act(() => rendered.getByRole("button").click());
    expect(seen).toEqual(["host-a:workspace"]);
    selection.serverId = "host-b";
    rendered.rerender(view());
    selection.serverId = "host-a";
    rendered.rerender(view());
    expect(seen).toEqual(["host-a:workspace"]);
    act(() => rendered.getByRole("button").click());
    expect(seen).toEqual(["host-a:workspace", "host-a:workspace"]);
  } finally {
    selection.serverId = "host-a";
    rendered.unmount();
  }
});
