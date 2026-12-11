import { defaultWebSocketFactory } from "@/daemon/daemon-connection-websocket-transport";
import type { WebSocketFactory } from "@/daemon/daemon-connection-transport-types";

export function createAppWebSocketFactory(): WebSocketFactory {
  return defaultWebSocketFactory;
}
