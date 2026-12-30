import type { HostClient } from "@/daemon/daemon-connection";
import type {
  DaemonTransport,
  DaemonTransportFactory,
} from "@/daemon/daemon-connection-transport-types";

type RoutedTransportOrigin = Pick<
  HostClient,
  | "onHostRouteFrame"
  | "onHostRouteClosed"
  | "subscribeHostFrames"
  | "subscribeConnectionStatus"
  | "openHostRoute"
  | "sendHostFrame"
  | "closeHostRoute"
  | "cancelHostRoute"
>;

/**
 * A routed host connection multiplexes a logical daemon session over the origin daemon's host
 * link. Each frame opens a route with hosts.route.open and forwards text/binary frames through
 * hosts.route.frame.request / hosts.route.frame / binary host-route opcodes.
 */
export function createRoutedTransportFactory(
  getOrigin: (serverId: string) => RoutedTransportOrigin,
  serverId: string,
  scopeId: string,
): DaemonTransportFactory {
  return () => {
    let origin: RoutedTransportOrigin;
    try {
      origin = getOrigin(serverId);
    } catch (error) {
      return failedTransport(error);
    }
    let routeId: string | null = null;
    let closed = false;
    const openHandlers = new Set<() => void>();
    let onMessage: (data: unknown, isBinary: boolean) => void = () => undefined;
    let onClose: (event?: unknown) => void = () => undefined;
    let onError: (event?: unknown) => void = () => undefined;
    const cleanup = () => {
      openHandlers.clear();
      unsubscribeFrame();
      unsubscribeClosed();
      unsubscribeBinary();
      unsubscribeStatus();
    };
    const closeWith = (error?: unknown) => {
      if (closed) return;
      closed = true;
      cleanup();
      if (error !== undefined) onError(error);
      onClose(error);
    };
    const unsubscribeFrame = origin.onHostRouteFrame((message) => {
      if (closed || routeId === null || message.payload.subscriptionId !== routeId) return;
      onMessage(message.payload.data, false);
    });
    const unsubscribeClosed = origin.onHostRouteClosed((message) => {
      if (closed || routeId === null || message.payload.subscriptionId !== routeId) return;
      closeWith(
        Object.assign(new Error(message.payload.message), {
          code: message.payload.code,
          serverId,
        }),
      );
    });
    const unsubscribeBinary = origin.subscribeHostFrames((frame) => {
      if (closed || routeId === null || frame.routeId !== routeId) return;
      onMessage(frame.payload, true);
    });
    const unsubscribeStatus = origin.subscribeConnectionStatus((state) => {
      if (state.status === "connected") return;
      queueMicrotask(() => {
        if (!closed) {
          closeWith(
            Object.assign(new Error("Origin host connection lost"), {
              code: "host_offline",
              serverId,
            }),
          );
        }
      });
    });

    void origin
      .openHostRoute(serverId, scopeId)
      .then((id) => {
        if (closed) {
          origin.closeHostRoute(id);
          return undefined;
        }
        routeId = id;
        for (const handler of openHandlers) handler();
        openHandlers.clear();
        return undefined;
      })
      .catch((error: unknown) => {
        closeWith(error);
      });

    const transport: DaemonTransport = {
      send: (data) => {
        if (closed || routeId === null) {
          throw Object.assign(new Error(`Host ${serverId} is offline`), {
            code: "host_offline",
            serverId,
          });
        }
        const bytes = toTransportBytes(data);
        void origin.sendHostFrame(routeId, bytes).catch((error: unknown) => {
          closeWith(error);
        });
      },
      close: () => {
        if (closed) return;
        closed = true;
        cleanup();
        if (routeId !== null) origin.closeHostRoute(routeId);
        else origin.cancelHostRoute(scopeId);
      },
      onMessage: (handler) => {
        onMessage = handler;
        return () => {
          if (onMessage === handler) onMessage = () => undefined;
        };
      },
      onOpen: (handler) => {
        if (closed) return () => {};
        openHandlers.add(handler);
        if (routeId !== null) {
          queueMicrotask(() => {
            if (openHandlers.delete(handler)) handler();
          });
        }
        return () => {
          openHandlers.delete(handler);
        };
      },
      onClose: (handler) => {
        onClose = handler;
        return () => {};
      },
      onError: (handler) => {
        onError = handler;
        return () => {};
      },
    };
    return transport;
  };
}

function toTransportBytes(data: string | Uint8Array | ArrayBuffer): string | Uint8Array {
  if (typeof data === "string" || data instanceof Uint8Array) return data;
  return new Uint8Array(data);
}

function failedTransport(error: unknown): DaemonTransport {
  const failure = error instanceof Error ? error : new Error(String(error));
  return {
    send: () => {
      throw failure;
    },
    close: () => undefined,
    onMessage: () => () => {},
    onOpen: () => () => {},
    onClose: (handler) => {
      queueMicrotask(() => handler(failure));
      return () => {};
    },
    onError: (handler) => {
      queueMicrotask(() => handler(failure));
      return () => {};
    },
  };
}
