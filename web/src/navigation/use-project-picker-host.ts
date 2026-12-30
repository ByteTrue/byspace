import { useLocation } from "react-router";
import { useHosts } from "@/runtime/host-runtime";

// The picker and scoped composer carry an explicit creation destination. A workspace URL
// must not override the new-workspace screen's own Host selection policy.
export function useProjectPickerHost() {
  const { pathname, search } = useLocation();
  const hosts = useHosts();
  if (pathname !== "/open-project" && pathname !== "/new") return undefined;
  const id = new URLSearchParams(search).get("serverId");
  return hosts.find((host) => host.serverId === id);
}
