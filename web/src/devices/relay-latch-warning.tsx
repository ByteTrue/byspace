import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Alert, AlertDescription } from "@/ui/alert";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";

/**
 * Shown before a change that turns access control on while old relay links still work: it closes
 * them for good. Renders nothing on a host that already requires relay invites.
 */
export function RelayLatchWarning({
  serverId,
  relayRequiresAuth,
}: {
  serverId: string;
  /** Known policy relay latch, to avoid reading the status again when the caller has it. */
  relayRequiresAuth?: boolean;
}) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const [fetched, setFetched] = useState<boolean | null>(null);

  useEffect(() => {
    if (relayRequiresAuth !== undefined || !connection) return undefined;
    let active = true;
    void Promise.resolve()
      .then(() => connection.getAccessStatus())
      .then((payload) => {
        if (!active) return undefined;
        if (payload?.policy && typeof payload.policy.relayRequiresAuth === "boolean") {
          setFetched(payload.policy.relayRequiresAuth);
        }
        return undefined;
      })
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, [connection, relayRequiresAuth, serverId]);

  const needsAuth = relayRequiresAuth !== undefined ? relayRequiresAuth : fetched;
  if (needsAuth !== false) return null;
  return (
    <Alert data-testid="relay-latch-warning">
      <AlertDescription>{t("devices.access.relayLatchWarning")}</AlertDescription>
    </Alert>
  );
}
