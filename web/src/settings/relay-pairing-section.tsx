import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { CircleAlert, RotateCw } from "lucide-react";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { Alert, AlertAction, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Card } from "@/ui/card";
import { Empty, EmptyHeader, EmptyTitle } from "@/ui/empty";
import { Spinner } from "@/ui/spinner";
import { PairingOfferCard } from "@/hosts/pairing-offer-card";
import type { DaemonPairingOffer } from "@/protocol/messages";

export type RelayPairingLoadState =
  | { status: "loading" }
  | { status: "error"; message: string }
  | { status: "loaded"; offers: readonly DaemonPairingOffer[] };

export interface RelayPairingSectionProps {
  canViewPairing: boolean;
  loadState: RelayPairingLoadState;
  onRetry: () => void;
}

export function RelayPairingSection({
  canViewPairing,
  loadState,
  onRetry,
}: RelayPairingSectionProps) {
  const { t } = useTranslation();
  let content: ReactNode;
  if (!canViewPairing) {
    content = (
      <span
        className="text-sm leading-[normal] text-muted-foreground"
        data-testid="host-relay-pairing-permission"
      >
        {t("settings.host.relay.permission.pairing")}
      </span>
    );
  } else if (loadState.status === "error") {
    content = (
      <Alert variant="destructive" data-testid="host-relay-pairing-error">
        <CircleAlert />
        <AlertDescription>{loadState.message}</AlertDescription>
        <AlertAction>
          <Button variant="outline" size="sm" onClick={onRetry}>
            <RotateCw data-icon="inline-start" />
            {t("common.actions.retry")}
          </Button>
        </AlertAction>
      </Alert>
    );
  } else if (loadState.status === "loading") {
    content = (
      <div className="flex items-center gap-2 text-sm text-muted-foreground">
        <Spinner />
        {t("settings.host.relay.pairing.loading")}
      </div>
    );
  } else if (loadState.offers.length === 0) {
    content = (
      <Empty className="border-0" data-testid="host-relay-pairing-empty">
        <EmptyHeader>
          <EmptyTitle>{t("settings.host.relay.pairing.empty")}</EmptyTitle>
        </EmptyHeader>
      </Empty>
    );
  } else {
    content = (
      <div className="flex flex-col gap-4">
        {loadState.offers.map((offer) => (
          <Card
            key={offer.endpointId}
            className="p-4"
            data-testid={`host-relay-pairing-offer-${offer.endpointId}`}
          >
            <PairingOfferCard
              offer={offer}
              showLabel
              copyTestID={`host-relay-pairing-copy-${offer.endpointId}`}
            />
          </Card>
        ))}
      </div>
    );
  }
  return (
    <SettingsSection
      title={t("settings.host.relay.pairing.sectionTitle")}
      info={t("settings.host.relay.pairing.sectionInfo")}
      testID="host-relay-pairing-section"
    >
      {content}
    </SettingsSection>
  );
}
