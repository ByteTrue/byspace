import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import * as QRCode from "qrcode";
import { Spinner } from "@/ui/spinner";
import { useFetchQuery } from "@/data/query";
import { daemonPairingOfferQrQueryKey } from "@/data/daemon-pairing";

export type PairingQrState =
  | { status: "loading" }
  | { status: "error" }
  | { status: "ready"; svg: string };

export interface UsePairingQrInput {
  url: string;
  enabled: boolean;
}

export function usePairingQr(input: UsePairingQrInput): PairingQrState {
  const query = useFetchQuery({
    queryKey: daemonPairingOfferQrQueryKey(input.url),
    queryFn: () =>
      QRCode.toString(input.url, {
        type: "svg",
        errorCorrectionLevel: "M",
        margin: 1,
        width: 480,
      }),
    enabled: input.enabled && Boolean(input.url),
    dataShape: "value",
    staleTimeMs: 5 * 60 * 1000,
  });
  if (query.isError) return { status: "error" };
  if (query.data) return { status: "ready", svg: query.data };
  return { status: "loading" };
}

export function PairingQrTile({ state }: { state: PairingQrState }) {
  const { t } = useTranslation();
  const svg = state.status === "ready" ? state.svg : null;
  const markup = useMemo(() => (svg ? { __html: svg } : null), [svg]);
  let content = <Spinner className="text-muted-foreground" />;
  if (markup) {
    content = (
      // The qrcode package's own SVG markup, scaled to the tile.
      <div
        role="img"
        aria-label={t("pairing.device.qrAccessibility")}
        className="size-full [&>svg]:size-full"
        dangerouslySetInnerHTML={markup}
      />
    );
  } else if (state.status === "error") {
    content = (
      <span className="text-xs leading-[normal] text-muted-foreground">
        {t("pairing.device.qrUnavailable")}
      </span>
    );
  }
  return (
    <div className="flex aspect-square w-[304px] max-w-full items-center justify-center self-center rounded-xl border bg-white p-3">
      {content}
    </div>
  );
}
