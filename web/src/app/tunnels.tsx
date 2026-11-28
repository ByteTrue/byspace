import { HostRouteBootstrapBoundary } from "@/app/host-route-bootstrap-boundary";
import { TunnelsScreen } from "@/tunnels/tunnels-screen";

export default function TunnelsRoute() {
  return (
    <HostRouteBootstrapBoundary>
      <TunnelsScreen />
    </HostRouteBootstrapBoundary>
  );
}
