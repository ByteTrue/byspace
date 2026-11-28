import { HostRouteBootstrapBoundary } from "@/app/host-route-bootstrap-boundary";
import { SchedulesScreen } from "@/schedules/schedules-screen";

export default function SchedulesRoute() {
  return (
    <HostRouteBootstrapBoundary>
      <SchedulesScreen />
    </HostRouteBootstrapBoundary>
  );
}
