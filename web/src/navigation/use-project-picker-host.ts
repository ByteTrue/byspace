import { useLocation } from "react-router";
import { useHosts } from "@/runtime/host-runtime";

// Only the picker carries an explicit creation destination. A workspace URL
// must not override the new-workspace screen's own Host selection policy.
export function useProjectPickerHost() {
  const { pathname, search } = useLocation();
  const hosts = useHosts();
  if (pathname !== "/open-project") return undefined;
  const id = new URLSearchParams(search).get("serverId");
  return hosts.find((host) => host.serverId === id);
}
