import { useMemo } from "react";
import { useShallow } from "zustand/react/shallow";
import { useHosts } from "@/runtime/host-runtime";
import { selectHostBadges, type HostBadgeModel } from "@/hosts/appearance";
import { useSessionStore } from "@/stores/session-store";

/**
 * Every host's badge, resolved from the host registry, daemon-reported machine kind, and each
 * host's own appearance. Automatic visibility is applied later by the project row that owns a
 * workspace. `enabled` is the caller's own "off" — a surface with its own reason to hide badges
 * passes false rather than filtering the result, so explicit per-host choices remain authoritative.
 */
export function useHostBadges({
  enabled,
}: {
  enabled: boolean;
}): ReadonlyMap<string, HostBadgeModel> {
  const hosts = useHosts();
  const detectedMachineKinds = useSessionStore(
    useShallow((state) => {
      const result: Record<string, string | null> = {};
      for (const host of hosts) {
        result[host.serverId] = state.sessions[host.serverId]?.serverInfo?.machineKind ?? null;
      }
      return result;
    }),
  );
  return useMemo(() => {
    const detectedMachineKindByServerId = new Map<string, string | null>(
      Object.entries(detectedMachineKinds),
    );
    return selectHostBadges({ hosts, detectedMachineKindByServerId, enabled });
  }, [detectedMachineKinds, enabled, hosts]);
}
