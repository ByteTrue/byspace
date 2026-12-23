import { useCallback, useEffect, useRef, useState, type FocusEvent } from "react";
import { Check, Copy } from "lucide-react";
import { useTranslation } from "react-i18next";
import * as Clipboard from "@/platform/clipboard";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { Spinner } from "@/ui/spinner";

function selectOnFocus(event: FocusEvent<HTMLInputElement>): void {
  event.currentTarget.select();
}

type CopyStatus = "idle" | "pending" | "copied" | "failed";

export interface PairingLinkFieldProps {
  url: string;
  inputTestID?: string;
  copyTestID?: string;
}

export function PairingLinkField({ url, inputTestID, copyTestID }: PairingLinkFieldProps) {
  const { t } = useTranslation();
  const [status, setStatus] = useState<CopyStatus>("idle");
  const resetTimeoutRef = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (resetTimeoutRef.current !== null) {
        window.clearTimeout(resetTimeoutRef.current);
      }
    },
    [],
  );

  const handleCopy = useCallback(async () => {
    if (status === "pending") return;
    if (resetTimeoutRef.current !== null) {
      window.clearTimeout(resetTimeoutRef.current);
      resetTimeoutRef.current = null;
    }
    setStatus("pending");
    try {
      const copied = await Clipboard.writeText(url);
      if (!copied) {
        setStatus("failed");
        return;
      }
      setStatus("copied");
      resetTimeoutRef.current = window.setTimeout(() => {
        resetTimeoutRef.current = null;
        setStatus("idle");
      }, 2000);
    } catch {
      setStatus("failed");
    }
  }, [status, url]);
  const handleCopyPress = useCallback(() => {
    void handleCopy();
  }, [handleCopy]);

  let buttonLabel = t("pairing.device.copy");
  if (status === "pending") buttonLabel = t("pairing.device.copying");
  else if (status === "copied") buttonLabel = t("pairing.device.copied");

  let buttonIcon = <Copy data-icon="inline-start" />;
  if (status === "pending") buttonIcon = <Spinner data-icon="inline-start" />;
  else if (status === "copied") buttonIcon = <Check data-icon="inline-start" />;

  return (
    <div className="flex min-w-0 flex-1 flex-col gap-1">
      <div className="flex flex-row items-center gap-2">
        <div className="min-w-0 flex-1">
          <Input
            value={url}
            readOnly
            onFocus={selectOnFocus}
            aria-label={t("pairing.link.label")}
            data-testid={inputTestID}
          />
        </div>
        <Button
          variant="outline"
          size="sm"
          onClick={handleCopyPress}
          disabled={status === "pending"}
          data-testid={copyTestID}
        >
          {buttonIcon}
          {buttonLabel}
        </Button>
      </div>
      {status === "failed" ? (
        <span
          role="alert"
          className="text-xs leading-[normal] text-destructive"
          data-testid={copyTestID ? `${copyTestID}-error` : undefined}
        >
          {t("pairing.device.copyFailed")}
        </span>
      ) : null}
    </div>
  );
}
