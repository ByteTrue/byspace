import {
  useCallback,
  useMemo,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
} from "react";
import { Check, Copy, RotateCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import * as Clipboard from "@/platform/clipboard";
import { Button } from "@/ui/button";
import { cn } from "cn";
import { formatConnectionFailureDetails, type ConnectionFailure } from "@/hosts/connection-failure";

export interface ConnectionFailureDetailsProps {
  failure: ConnectionFailure | null;
  raw?: string | null;
  compact?: boolean;
  inline?: boolean;
  hideSummary?: boolean;
  hideDescription?: boolean;
  className?: string;
  testID?: string;
  onRetry?: () => void;
}

export function connectionFailureCopyText(
  failure: ConnectionFailure | null,
  raw?: string | null,
): string {
  const parts: string[] = [];
  if (failure) {
    const details = formatConnectionFailureDetails(failure);
    if (details) parts.push(details);
  }
  const normalizedRaw = raw?.trim();
  if (normalizedRaw && !parts.some((part) => part.includes(normalizedRaw))) {
    parts.push(`Raw error: ${normalizedRaw}`);
  }
  return parts.join("\n");
}

// eslint-disable-next-line complexity
export function ConnectionFailureDetails({
  failure,
  raw,
  compact = false,
  inline = false,
  hideSummary = false,
  hideDescription = false,
  className,
  testID = "connection-failure-details",
  onRetry,
}: ConnectionFailureDetailsProps) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  const copyText = useMemo(() => connectionFailureCopyText(failure, raw), [failure, raw]);
  const handleCopy = useCallback(() => {
    if (!copyText) return;
    void Clipboard.writeText(copyText).then((ok) => {
      if (ok) setCopied(true);
      return ok;
    });
  }, [copyText]);
  const stop = useCallback((event: MouseEvent) => {
    event.preventDefault();
    event.stopPropagation();
  }, []);
  const handleCompactKeyDown = useCallback(
    (event: KeyboardEvent) => {
      if (event.key !== "Enter" && event.key !== " ") return;
      event.preventDefault();
      event.stopPropagation();
      handleCopy();
    },
    [handleCopy],
  );
  const handleCompactClick = useCallback(
    (event: MouseEvent) => {
      stop(event);
      handleCopy();
    },
    [handleCopy, stop],
  );
  const handleRetryClick = useCallback(
    (event: MouseEvent) => {
      stop(event);
      onRetry?.();
    },
    [onRetry, stop],
  );
  const handleFullCopyClick = useCallback(
    (event: MouseEvent) => {
      stop(event);
      handleCopy();
    },
    [handleCopy, stop],
  );
  const handleCompactRetryKeyDown = useCallback(
    (event: KeyboardEvent) => {
      if (event.key !== "Enter" && event.key !== " ") return;
      event.preventDefault();
      event.stopPropagation();
      onRetry?.();
    },
    [onRetry],
  );

  if (!failure && !raw) return null;
  const summary = failure ? t(`connectionFailure.kinds.${failure.kind}`) : null;
  const description = failure ? t(`connectionFailure.descriptions.${failure.kind}`) : null;
  const copyLabel = copied ? t("connectionFailure.copied") : t("connectionFailure.copyDetails");
  const rawText = copyText;
  let retryControl: ReactNode = null;
  if (onRetry) {
    retryControl = compact ? (
      <span
        role="button"
        tabIndex={0}
        data-testid={`${testID}-retry`}
        className="inline-flex cursor-pointer items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
        onClick={handleRetryClick}
        onKeyDown={handleCompactRetryKeyDown}
      >
        <RotateCw className="size-3" />
        {t("connectionFailure.retry")}
      </span>
    ) : (
      <Button
        type="button"
        variant="outline"
        size="xs"
        data-testid={`${testID}-retry`}
        onClick={handleRetryClick}
      >
        <RotateCw />
        {t("connectionFailure.retry")}
      </Button>
    );
  }

  const Root = inline ? "span" : "div";
  const TextBlock = inline ? "span" : "p";
  return (
    <Root
      data-testid={testID}
      className={cn(
        "flex min-w-0 flex-col gap-1 text-left",
        compact ? "text-xs" : "text-sm",
        className,
      )}
    >
      {!hideSummary && summary ? (
        <TextBlock
          className="block font-medium leading-[normal] text-destructive"
          data-testid={`${testID}-summary`}
        >
          {summary}
        </TextBlock>
      ) : null}
      {!hideDescription && description ? (
        <TextBlock
          className="block text-xs leading-[normal] text-muted-foreground"
          data-testid={`${testID}-description`}
        >
          {description}
        </TextBlock>
      ) : null}
      {rawText ? (
        <span
          className={cn(
            "block max-h-32 overflow-auto whitespace-pre-wrap break-words rounded-md bg-muted/50 px-2 py-1 font-mono text-[11px] leading-[normal] text-muted-foreground",
            compact && "max-h-20",
          )}
          data-testid={`${testID}-raw`}
        >
          {rawText}
        </span>
      ) : null}
      <span className="flex flex-wrap items-center gap-2">
        {compact ? (
          <span
            role="button"
            tabIndex={0}
            data-testid={`${testID}-copy`}
            aria-label={copyLabel}
            className="inline-flex cursor-pointer items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
            onClick={handleCompactClick}
            onKeyDown={handleCompactKeyDown}
          >
            {copied ? <Check className="size-3" /> : <Copy className="size-3" />}
            {copyLabel}
          </span>
        ) : (
          <Button
            type="button"
            variant="secondary"
            size="xs"
            data-testid={`${testID}-copy`}
            onClick={handleFullCopyClick}
          >
            {copied ? <Check /> : <Copy />}
            {copyLabel}
          </Button>
        )}
        {retryControl}
      </span>
    </Root>
  );
}
