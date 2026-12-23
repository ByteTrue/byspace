import type { RelayEndpointStatus } from "@/protocol/messages";

export interface RelayStatusPresentation {
  labelKey: string;
  className?: string;
}

export const RELAY_ENDPOINT_STATUS_PRESENTATION: Record<
  RelayEndpointStatus,
  RelayStatusPresentation
> = {
  connected: {
    labelKey: "settings.host.relay.status.connected",
    className: "text-status-success",
  },
  reconnecting: {
    labelKey: "settings.host.relay.status.reconnecting",
    className: "text-status-warning",
  },
  error: {
    labelKey: "settings.host.relay.status.error",
    className: "text-status-danger",
  },
  disabled: {
    labelKey: "settings.host.relay.status.disabled",
  },
};

export function relayEndpointStatusPresentation(
  status: RelayEndpointStatus,
): RelayStatusPresentation {
  return RELAY_ENDPOINT_STATUS_PRESENTATION[status];
}

export function relayEndpointFallbackStatus(enabled: boolean): RelayEndpointStatus {
  return enabled ? "reconnecting" : "disabled";
}

export function relayEndpointIsConnected(status: RelayEndpointStatus): boolean {
  return status === "connected";
}
