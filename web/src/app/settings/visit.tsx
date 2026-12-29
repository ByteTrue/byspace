import { useLayoutEffect, useState } from "react";
import { Outlet, useLocation, useMatch, useNavigationType, useOutletContext } from "react-router";
import { useLastWorkspaceSelection } from "@/stores/navigation-active-workspace-store";

// The shared route stays mounted across sections and unmounts when Settings closes.
export function SettingsVisit() {
  const workspace = useLastWorkspaceSelection();
  const routedHost = useMatch("/settings/hosts/:serverId/*")?.params.serverId;
  const { key } = useLocation();
  const action = useNavigationType();
  const selection = useState(routedHost ?? workspace?.serverId ?? null);
  const [, selectHost] = selection;

  // A restored page still displays its own Host, but Back must not replay an old choice.
  useLayoutEffect(() => {
    const isNewHostNavigation = routedHost && action !== "POP";
    if (isNewHostNavigation) selectHost(routedHost);
  }, [action, key, routedHost, selectHost]);

  return <Outlet context={selection} />;
}

export function useSettingsHostSelection() {
  return useOutletContext<[string | null, (serverId: string) => void]>();
}
