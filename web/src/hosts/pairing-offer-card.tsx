import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import * as QRCode from "qrcode";
import { Spinner } from "@/ui/spinner";
import { useFetchQuery } from "@/data/query";
import { daemonPairingOfferQrQueryKey } from "@/data/daemon-pairing";
import { PairingLinkField } from "@/hosts/pairing-link-field";

export interface PairingOfferSummary {
  label: string;
  url: string;
}

export interface PairingOfferCardProps {
  offer: PairingOfferSummary;
  showLabel?: boolean;
  testID?: string;
  copyTestID?: string;
  linkTestID?: string;
}

export function PairingOfferCard({
  offer,
  showLabel = false,
  testID,
  copyTestID,
  linkTestID,
}: PairingOfferCardProps) {
  const qrQuery = useFetchQuery({
    queryKey: daemonPairingOfferQrQueryKey(offer.url),
    queryFn: () =>
      QRCode.toString(offer.url, {
        type: "svg",
        errorCorrectionLevel: "M",
        margin: 1,
        width: 480,
      }),
    enabled: Boolean(offer.url),
    dataShape: "value",
    staleTimeMs: 5 * 60 * 1000,
  });
  const qrSvg = qrQuery.data ?? null;

  return (
    <div className="flex flex-col gap-3" data-testid={testID}>
      {showLabel ? (
        <span className="text-sm leading-[normal] font-medium text-foreground">{offer.label}</span>
      ) : null}
      <div className="flex aspect-square w-[304px] max-w-full items-center justify-center self-center rounded-xl border bg-white p-3">
        <PairingQr svg={qrSvg} isError={qrQuery.isError} />
      </div>
      <PairingLinkField
        key={offer.url}
        url={offer.url}
        inputTestID={linkTestID}
        copyTestID={copyTestID}
      />
    </div>
  );
}

function PairingQr({ svg, isError }: { svg: string | null; isError: boolean }) {
  const { t } = useTranslation();
  const markup = useMemo(() => (svg ? { __html: svg } : null), [svg]);
  if (markup) {
    return (
      // The qrcode package's own SVG markup, scaled to the tile.
      <div
        role="img"
        aria-label={t("pairing.device.qrAccessibility")}
        className="size-full [&>svg]:size-full"
        dangerouslySetInnerHTML={markup}
      />
    );
  }
  if (isError) {
    return (
      <span className="text-xs leading-[normal] text-muted-foreground">
        {t("pairing.device.qrUnavailable")}
      </span>
    );
  }
  return <Spinner className="text-muted-foreground" />;
}
