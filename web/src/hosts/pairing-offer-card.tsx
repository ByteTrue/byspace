import { PairingLinkField } from "@/hosts/pairing-link-field";
import { PairingQrTile, usePairingQr } from "@/hosts/pairing-qr";

export interface PairingOfferSummary {
  label: string;
  url: string;
}

export interface PairingOfferCardProps {
  offer: PairingOfferSummary;
  showLabel?: boolean;
  testID?: string;
  copyTestID?: string;
}

export function PairingOfferCard({
  offer,
  showLabel = false,
  testID,
  copyTestID,
}: PairingOfferCardProps) {
  const qrState = usePairingQr({ url: offer.url, enabled: Boolean(offer.url) });
  return (
    <div className="flex flex-col gap-3" data-testid={testID}>
      {showLabel ? (
        <span className="text-sm leading-[normal] font-medium text-foreground">{offer.label}</span>
      ) : null}
      <PairingQrTile state={qrState} />
      <PairingLinkField key={offer.url} url={offer.url} copyTestID={copyTestID} />
    </div>
  );
}
