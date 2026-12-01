import { defaultWebSocketFactory } from "@/client/daemon-client-websocket-transport";
import type { WebSocketFactory } from "@/client/daemon-client-transport-types";

export function createAppWebSocketFactory(): WebSocketFactory {
  return defaultWebSocketFactory;
}
