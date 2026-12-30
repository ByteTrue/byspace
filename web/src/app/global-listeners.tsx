import { useCallback, useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { APP_SETTINGS_KEY, APP_SETTINGS_QUERY_KEY } from "@/hooks/use-settings/storage";
import { useSessionStore } from "@/stores/session-store";
import { SessionProvider } from "@/contexts/session-context";
import { useToast } from "@/contexts/toast-context";
import { useFaviconStatus } from "@/app/use-favicon-status";
import { useStableEvent } from "@/lib/use-stable-event";
import { SERVICE_WORKER_NOTIFICATION_CLICK_MESSAGE } from "@/push-notifications/internal/types";
import { useHostRuntimeConnection, useHosts } from "@/runtime/host-runtime";
import type { HostProfile } from "@/types/host-connection";
import { flushDraftPersistStorage } from "@/stores/draft-store";
import { buildNewWorkspaceRoute } from "@/utils/host-routes";
import { navigateToAgent } from "@/utils/navigate-to-agent";
import { buildNotificationRoute, resolveNotificationTarget } from "@/app/notification-routing";
import {
  WEB_NOTIFICATION_CLICK_EVENT,
  type WebNotificationClickDetail,
} from "@/push-notifications/os-notifications";
import { PairLinkModal } from "@/hosts/pair-link-modal";
import { router } from "@/platform/navigation";
import { AppState } from "@/platform/app-state";
import { setAlertHandler } from "@/platform/alert";

// The headless pieces of the Expo app's root layout, one component each, same behaviour.

/** A notification click (page notification or Web Push via the service worker) opens its target. */
export function PushNotificationRouter() {
  const queryClient = useQueryClient();
  // All tabs renew the same endpoint. A stale tab must not republish the old
  // privacy policy on focus after a settings change in another window.
  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (event.key === APP_SETTINGS_KEY) {
        void queryClient.invalidateQueries({ queryKey: APP_SETTINGS_QUERY_KEY });
      }
    };
    window.addEventListener("storage", onStorage);
    return () => window.removeEventListener("storage", onStorage);
  }, [queryClient]);
  const openNotification = useStableEvent((data: Record<string, unknown> | undefined) => {
    const { serverId, agentId } = resolveNotificationTarget(data);
    if (serverId && agentId) {
      navigateToAgent({ serverId, agentId, pin: true });
      return;
    }
    router.navigate(buildNotificationRoute(data));
  });

  useEffect(() => {
    const openFromWebClick = (event: Event) => {
      event.preventDefault();
      openNotification((event as CustomEvent<WebNotificationClickDetail>).detail?.data);
    };
    // Web Push notifications are clicked in the service worker, which hands the payload back here
    // because route building lives in the app bundle.
    const openFromServiceWorker = (event: MessageEvent) => {
      const message: unknown = event.data;
      if (typeof message !== "object" || message === null) return;
      const data: unknown = Reflect.get(message, "data");
      if (Reflect.get(message, "type") === "byspace:notification-check") {
        const target = resolveNotificationTarget(data as Record<string, unknown> | undefined);
        const session = target.serverId
          ? useSessionStore.getState().sessions[target.serverId]
          : undefined;
        const focusedAgent = target.agentId !== null && target.agentId === session?.focusedAgentId;
        const focusedTerminal =
          target.terminalId !== null && target.terminalId === session?.focusedTerminalId;
        const activelyVisible = document.visibilityState === "visible" && document.hasFocus();
        const suppress = activelyVisible && (focusedAgent || focusedTerminal);
        event.ports[0]?.postMessage({ suppress });
        return;
      }
      if (Reflect.get(message, "type") !== SERVICE_WORKER_NOTIFICATION_CLICK_MESSAGE) return;
      openNotification(
        typeof data === "object" && data !== null ? (data as Record<string, unknown>) : undefined,
      );
    };
    window.addEventListener(WEB_NOTIFICATION_CLICK_EVENT, openFromWebClick);
    navigator.serviceWorker?.addEventListener("message", openFromServiceWorker);
    return () => {
      window.removeEventListener(WEB_NOTIFICATION_CLICK_EVENT, openFromWebClick);
      navigator.serviceWorker?.removeEventListener("message", openFromServiceWorker);
    };
  }, [openNotification]);

  return null;
}

/**
 * A `#offer=` pairing link — clicked, or scanned from `byspace pair`'s QR — opens the pair form with
 * the link filled in. It must not import the host on its own: the offer never carries the daemon
 * password, so a password-protected host would land as an offline entry with no way to prove it.
 */
export function OfferLinkHost() {
  const [offerUrl, setOfferUrl] = useState<string | null>(null);
  const handleClose = useCallback(() => setOfferUrl(null), []);
  const handleSaved = useCallback(({ serverId }: { serverId: string }) => {
    setOfferUrl(null);
    router.replace(buildNewWorkspaceRoute({ serverId }));
  }, []);
  return (
    <>
      <OfferLinkListener onOfferLink={setOfferUrl} />
      {offerUrl ? (
        <PairLinkModal
          key={offerUrl}
          visible
          initialOfferUrl={offerUrl}
          onClose={handleClose}
          onSaved={handleSaved}
        />
      ) : null}
    </>
  );
}

function OfferLinkListener({ onOfferLink }: { onOfferLink: (url: string) => void }) {
  const handledRef = useRef<string | null>(null);

  useEffect(() => {
    const handleUrl = (url: string) => {
      if (!url.includes("#offer=") || handledRef.current === url) return;
      handledRef.current = url;
      onOfferLink(url);
    };
    handleUrl(window.location.href);
    const onHashChange = () => handleUrl(window.location.href);
    window.addEventListener("hashchange", onHashChange);
    return () => {
      window.removeEventListener("hashchange", onHashChange);
    };
  }, [onOfferLink]);

  return null;
}

function HostSession({ host }: { host: HostProfile }) {
  const connection = useHostRuntimeConnection(host.serverId);
  if (!connection) return null;
  return <SessionProvider key={host.serverId} serverId={host.serverId} connection={connection} />;
}

/** One session per registered host keeps its agents and workspaces in the session store. */
export function HostSessionManager() {
  const hosts = useHosts();
  return hosts.map((host) => <HostSession key={host.serverId} host={host} />);
}

export function FaviconStatusSync() {
  useFaviconStatus();
  return null;
}

/** Drafts are persisted lazily; write them out when the page goes to the background. */
export function DraftFlushOnBackground() {
  useEffect(() => {
    const subscription = AppState.addEventListener("change", (state) => {
      if (state !== "active") void flushDraftPersistStorage();
    });
    return () => subscription.remove();
  }, []);
  return null;
}

/** Shows showAlert notices (~/lib/alert) as error toasts. */
export function AlertToastBridge() {
  const toast = useToast();
  useEffect(() => {
    setAlertHandler((title, message) => {
      toast.show(
        <span className="flex flex-col gap-0.5">
          <span className="font-medium">{title}</span>
          {message ? <span>{message}</span> : null}
        </span>,
        { variant: "error", durationMs: 4000 },
      );
    });
    return () => setAlertHandler(null);
  }, [toast]);
  return null;
}
