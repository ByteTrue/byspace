import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import type { DaemonHelloRejection } from "@/daemon/daemon-connection";
import { openExternalUrl } from "@/platform/open-external-url";
import { useRouter } from "@/platform/navigation";
import { parseHelloRejectedAction } from "@/protocol/hello-rejected-action";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { buildSettingsAddHostRoute, buildSettingsSectionRoute } from "@/utils/host-routes";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import {
  getHostRefusalActionLabel,
  resolveHostRefusal,
  type HostRefusalAction,
} from "@/hosts/host-refusal";
import {
  HostRefusalBody,
  HostRefusalFollowUps,
  HostRefusalInlineAlert,
} from "@/hosts/host-refusal-body";
import { openHostRefusalSheet } from "@/hosts/host-refusal-sheet-state";

export { HostRefusalBody, HostRefusalInlineAlert };

export function useHostRefusalAction(serverId: string): (action: HostRefusalAction) => void {
  const router = useRouter();
  return useCallback(
    (action: HostRefusalAction) => {
      switch (action.kind) {
        case "enter_password":
          if (serverId) openHostRefusalSheet(serverId, { preferPassword: true });
          return;
        case "pair_link":
          router.push(buildSettingsAddHostRoute("pair-link"));
          return;
        case "scan_qr":
          router.push("/pair-scan");
          return;
        case "update_app":
          router.push(buildSettingsSectionRoute("about"));
          return;
        case "open_url": {
          const safe = parseHelloRejectedAction({ type: "open_url", url: action.url });
          if (safe) {
            void openExternalUrl(safe.url);
          }
          return;
        }
        case "retry":
          if (serverId) {
            void getHostRuntimeStore().runProbeCycleNow(serverId, { clearRefusals: true });
          }
          return;
      }
    },
    [router, serverId],
  );
}

function useHostRefusalBindings(
  serverId: string,
  hostName: string,
  rejection: DaemonHelloRejection,
) {
  const { t } = useTranslation();
  const runAction = useHostRefusalAction(serverId);
  const presentation = useMemo(
    () =>
      resolveHostRefusal({
        rejection,
        hostName,
        t,
        canUpdateApp: true,
        canScanQr: false,
      }),
    [hostName, rejection, t],
  );

  const handlePrimary = useCallback(() => {
    runAction(presentation.primaryAction);
  }, [presentation.primaryAction, runAction]);

  return { t, presentation, handlePrimary, runAction };
}

export function HostRefusalAlert({
  serverId,
  hostName,
  rejection,
  testID,
}: {
  serverId: string;
  hostName: string;
  rejection: DaemonHelloRejection;
  testID?: string;
}) {
  const { t, presentation, handlePrimary, runAction } = useHostRefusalBindings(
    serverId,
    hostName,
    rejection,
  );

  return (
    <Alert variant="destructive" data-testid={testID}>
      <AlertTitle>{presentation.title}</AlertTitle>
      <AlertDescription>
        <HostRefusalBody presentation={presentation} numberOfLines={3} testIDPrefix={testID} />
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="default"
            type="button"
            onClick={handlePrimary}
            data-testid={testID ? `${testID}-primary-action` : undefined}
          >
            {getHostRefusalActionLabel(presentation.primaryAction, t)}
          </Button>
          <HostRefusalFollowUps
            presentation={presentation}
            onAction={runAction}
            size="sm"
            testIDPrefix={testID}
          />
        </div>
      </AlertDescription>
    </Alert>
  );
}
