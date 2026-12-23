import { useCallback, useMemo, useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Button } from "@/ui/button";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import type { HostConfirmationRequest } from "@/runtime/host-confirmation";

export function HostConfirmationSheetHost() {
  const { t } = useTranslation();
  const store = getHostRuntimeStore();
  const pending = useSyncExternalStore(
    (onStoreChange) => store.subscribeHostConfirmation(onStoreChange),
    () => store.getPendingHostConfirmation(),
    () => store.getPendingHostConfirmation(),
  );
  const cancel = useCallback(() => {
    if (pending) store.answerHostConfirmation({ requestId: pending.id, approved: false });
  }, [pending, store]);
  const connect = useCallback(() => {
    if (pending) store.answerHostConfirmation({ requestId: pending.id, approved: true });
  }, [pending, store]);
  const keyChanged = pending?.kind === "keyChanged";

  const header = useMemo<SheetHeader>(
    () => ({
      title: keyChanged
        ? t("pairing.hostConfirmation.keyChanged.title")
        : t("pairing.hostConfirmation.title"),
    }),
    [keyChanged, t],
  );

  if (!pending) return null;
  return (
    <AdaptiveModalSheet
      header={header}
      visible
      onClose={cancel}
      desktopMaxWidth={480}
      testID="host-confirmation"
    >
      <div className="flex flex-col gap-4">
        <span className="text-sm text-muted-foreground">{describeRequest(pending, t)}</span>
        <ItemGroup>
          {pending.kind === "newHost" ? (
            <DetailRow label={t("pairing.hostConfirmation.hostLabel")} value={pending.serverId} />
          ) : (
            <DetailRow
              label={t("pairing.hostConfirmation.savedHostLabel")}
              value={formatSavedHost(pending.savedLabel, pending.serverId)}
            />
          )}
          {keyChanged ? (
            <DetailRow
              label={t("pairing.hostConfirmation.keyChanged.savedKeyLabel")}
              value={pending.savedKeyFingerprint}
            />
          ) : null}
          <DetailRow
            label={
              keyChanged
                ? t("pairing.hostConfirmation.keyChanged.newKeyLabel")
                : t("pairing.hostConfirmation.fingerprintLabel")
            }
            value={pending.keyFingerprint}
          />
          <DetailRow
            label={t("pairing.hostConfirmation.relayLabel")}
            value={pending.relayEndpoint}
          />
        </ItemGroup>
        {keyChanged ? (
          <span className="text-sm text-muted-foreground">
            {t("pairing.hostConfirmation.keyChanged.passwordNote")}
          </span>
        ) : null}
        <div className="flex flex-row justify-end gap-2">
          {keyChanged ? (
            <>
              <Button variant="secondary" onClick={cancel}>
                {t("common.actions.cancel")}
              </Button>
              <Button
                variant="destructive"
                onClick={connect}
                data-testid="host-confirmation-connect"
              >
                {t("pairing.hostConfirmation.keyChanged.replace")}
              </Button>
            </>
          ) : (
            <>
              <Button variant="secondary" onClick={cancel} data-testid="host-confirmation-cancel">
                {t("common.actions.cancel")}
              </Button>
              <Button variant="default" onClick={connect} data-testid="host-confirmation-connect">
                {t("pairing.hostConfirmation.connect")}
              </Button>
            </>
          )}
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}

function describeRequest(request: HostConfirmationRequest, t: TFunction): string {
  if (request.kind === "keyChanged") {
    return t("pairing.hostConfirmation.keyChanged.description", { label: request.savedLabel });
  }
  if (request.kind === "changedConnection") {
    return t("pairing.hostConfirmation.descriptionChanged");
  }
  return t("pairing.hostConfirmation.description");
}

function formatSavedHost(label: string, serverId: string): string {
  return label === serverId ? serverId : `${label} (${serverId})`;
}

function DetailRow({ label, value }: { label: string; value: string }) {
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{label}</ItemTitle>
        <ItemDescription className="break-all font-mono">{value}</ItemDescription>
      </ItemContent>
    </Item>
  );
}
