// @vitest-environment jsdom
import { act, renderHook } from "@testing-library/react";
import { expect, it } from "vitest";
import { defaultHostAppearance } from "@/hosts/appearance";
import type { HostProfile } from "@/types/host-connection";
import { getHostRuntimeStore, useHostRuntimeConnectionStatuses } from "./host-runtime";

function offlineHost(serverId: string): HostProfile {
  const now = new Date(0).toISOString();
  return {
    serverId,
    label: serverId,
    connections: [],
    preferredConnectionId: null,
    appearance: defaultHostAppearance(),
    lifecycle: {},
    createdAt: now,
    updatedAt: now,
  };
}

it("keeps status consumers idle until a watched Host's status changes", async () => {
  const runtime = getHostRuntimeStore();
  const watched = ["desk"];
  let renders = 0;
  const view = renderHook(() => {
    renders++;
    return useHostRuntimeConnectionStatuses(watched);
  });
  try {
    const initial = view.result.current;
    const before = renders;
    expect(initial.get("desk")).toBe("connecting");
    await act(() => runtime.syncHosts([offlineHost("lab")]));
    expect(renders).toBe(before);
    expect(view.result.current).toBe(initial);
    await act(() => runtime.syncHosts([offlineHost("desk")]));
    expect(view.result.current.get("desk")).toBe("offline");
  } finally {
    view.unmount();
    runtime.syncHosts([]);
  }
});
