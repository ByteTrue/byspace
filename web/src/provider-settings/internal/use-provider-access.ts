import { canManageDaemon } from "@/devices/access-model";
import { useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";

export function useProviderAccess(serverId: string) {
  const connected = useHostRuntimeIsConnected(serverId);
  const info = useSessionStore((state) => state.sessions[serverId]?.serverInfo);
  const readable =
    connected &&
    !!info &&
    (info.permissions === undefined || info.permissions.includes("daemon.read"));
  return {
    connected,
    readable,
    denied: connected && !!info && !readable,
    manageable: readable && canManageDaemon(info?.permissions),
  };
}
