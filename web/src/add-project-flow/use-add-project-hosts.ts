import { useMemo } from "react";
import { useLocalDaemonServerId } from "@/hooks/use-is-local-daemon";
import { useHosts, useHostRuntimeConnectionStatuses } from "@/runtime/host-runtime";
import { orderHostsLocalFirst } from "@/types/host-connection";
import type { AddProjectHost } from "./model";

export function useAddProjectHosts(): AddProjectHost[] {
  const hosts = useHosts();
  const localServerId = useLocalDaemonServerId();
  const hostIds = useMemo(() => hosts.map((host) => host.serverId), [hosts]);
  const connectionStatuses = useHostRuntimeConnectionStatuses(hostIds);

  return useMemo(() => {
    const orderedHosts = orderHostsLocalFirst(hosts, localServerId);
    return orderedHosts.map((host) => ({
      serverId: host.serverId,
      label: host.label || host.serverId,
      online: connectionStatuses.get(host.serverId) === "online",
      canAddProject: true,
      canBrowse: false,
      canCloneGithubRepositories: true,
      canSearchGithubRepositories: true,
      canCreateDirectory: true,
    }));
  }, [connectionStatuses, hosts, localServerId]);
}
