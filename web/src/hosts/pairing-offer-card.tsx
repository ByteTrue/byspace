import { useCallback, useMemo, useState, type FocusEvent } from "react";
import { Check, Copy } from "lucide-react";
import * as Clipboard from "@/platform/clipboard";
import * as QRCode from "qrcode";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { Spinner } from "@/ui/spinner";
import { useFetchQuery } from "@/data/query";

function selectOnFocus(event: FocusEvent<HTMLInputElement>): void {
  event.currentTarget.select();
}

export interface PairingOfferCardProps {
  offer: { label: string; url: string };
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
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  const qrQuery = useFetchQuery({
    queryKey: ["daemon-pairing-offer-qr", offer.url],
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
  const qrSvg = useMemo(() => qrQuery.data ?? null, [qrQuery.data]);

  const handleCopyLink = useCallback(async () => {
    await Clipboard.writeText(offer.url);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  }, [offer.url]);
  const handleCopyPress = useCallback(() => {
    void handleCopyLink();
  }, [handleCopyLink]);

  return (
    <div className="flex flex-col gap-3" data-testid={testID}>
      {showLabel ? (
        <span className="text-sm leading-[normal] font-medium text-foreground">{offer.label}</span>
      ) : null}
      <div className="flex aspect-square w-[304px] max-w-full items-center justify-center self-center rounded-xl border bg-white p-3">
        <PairingQr svg={qrSvg} isError={qrQuery.isError} />
      </div>
      <div className="flex flex-row items-center gap-2">
        <div className="min-w-0 flex-1">
          <Input
            value={offer.url}
            readOnly
            onFocus={selectOnFocus}
            aria-label={t("pairing.link.label")}
          />
        </div>
        <Button variant="outline" size="sm" onClick={handleCopyPress} data-testid={copyTestID}>
          {copied ? <Check data-icon="inline-start" /> : <Copy data-icon="inline-start" />}
          {copied ? t("pairing.device.copied") : t("pairing.device.copy")}
        </Button>
      </div>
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
