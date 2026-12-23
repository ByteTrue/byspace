import { useCallback, useMemo, useState, type KeyboardEvent, type MouseEvent } from "react";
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

function stopPropagation(event: MouseEvent) {
  event.preventDefault();
  event.stopPropagation();
}

function activateOnKey(event: KeyboardEvent, activation: () => void): void {
  if (event.key !== "Enter" && event.key !== " ") return;
  event.preventDefault();
  event.stopPropagation();
  activation();
}

function ConnectionFailureRetryControl({
  compact,
  onRetry,
  testID,
}: {
  compact: boolean;
  onRetry: () => void;
  testID: string;
}) {
  const { t } = useTranslation();
  const handleClick = useCallback(
    (event: MouseEvent) => {
      stopPropagation(event);
      onRetry();
    },
    [onRetry],
  );
  const handleKeyDown = useCallback(
    (event: KeyboardEvent) => activateOnKey(event, onRetry),
    [onRetry],
  );
  if (compact) {
    return (
      <span
        role="button"
        tabIndex={0}
        data-testid={`${testID}-retry`}
        className="inline-flex cursor-pointer items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
        onClick={handleClick}
        onKeyDown={handleKeyDown}
      >
        <RotateCw className="size-3" />
        {t("connectionFailure.retry")}
      </span>
    );
  }
  return (
    <Button
      type="button"
      variant="outline"
      size="xs"
      data-testid={`${testID}-retry`}
      onClick={handleClick}
    >
      <RotateCw />
      {t("connectionFailure.retry")}
    </Button>
  );
}

function ConnectionFailureCopyControl({
  compact,
  copied,
  copyLabel,
  onCopy,
  testID,
}: {
  compact: boolean;
  copied: boolean;
  copyLabel: string;
  onCopy: () => void;
  testID: string;
}) {
  const handleClick = useCallback(
    (event: MouseEvent) => {
      stopPropagation(event);
      onCopy();
    },
    [onCopy],
  );
  const handleKeyDown = useCallback(
    (event: KeyboardEvent) => activateOnKey(event, onCopy),
    [onCopy],
  );
  if (compact) {
    return (
      <span
        role="button"
        tabIndex={0}
        data-testid={`${testID}-copy`}
        aria-label={copyLabel}
        className="inline-flex cursor-pointer items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
        onClick={handleClick}
        onKeyDown={handleKeyDown}
      >
        {copied ? <Check className="size-3" /> : <Copy className="size-3" />}
        {copyLabel}
      </span>
    );
  }
  return (
    <Button
      type="button"
      variant="secondary"
      size="xs"
      data-testid={`${testID}-copy`}
      onClick={handleClick}
    >
      {copied ? <Check /> : <Copy />}
      {copyLabel}
    </Button>
  );
}

function ConnectionFailureHeader({
  description,
  hideDescription,
  hideSummary,
  inline,
  summary,
  testID,
}: {
  description: string | null;
  hideDescription: boolean;
  hideSummary: boolean;
  inline: boolean;
  summary: string | null;
  testID: string;
}) {
  const TextBlock = inline ? "span" : "p";
  return (
    <>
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
    </>
  );
}

function ConnectionFailureBody({
  className,
  compact,
  copyLabel,
  copied,
  description,
  hideDescription,
  hideSummary,
  inline,
  onCopy,
  onRetry,
  rawText,
  summary,
  testID,
}: {
  className?: string;
  compact: boolean;
  copyLabel: string;
  copied: boolean;
  description: string | null;
  hideDescription: boolean;
  hideSummary: boolean;
  inline: boolean;
  onCopy: () => void;
  onRetry?: () => void;
  rawText: string;
  summary: string | null;
  testID: string;
}) {
  const Root = inline ? "span" : "div";
  return (
    <Root
      data-testid={testID}
      className={cn(
        "flex min-w-0 flex-col gap-1 text-left",
        compact ? "text-xs" : "text-sm",
        className,
      )}
    >
      <ConnectionFailureHeader
        description={description}
        hideDescription={hideDescription}
        hideSummary={hideSummary}
        inline={inline}
        summary={summary}
        testID={testID}
      />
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
        <ConnectionFailureCopyControl
          compact={compact}
          copied={copied}
          copyLabel={copyLabel}
          onCopy={onCopy}
          testID={testID}
        />
        {onRetry ? (
          <ConnectionFailureRetryControl compact={compact} onRetry={onRetry} testID={testID} />
        ) : null}
      </span>
    </Root>
  );
}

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

  if (!failure && !raw) return null;
  const summary = failure ? t(`connectionFailure.kinds.${failure.kind}`) : null;
  const description = failure ? t(`connectionFailure.descriptions.${failure.kind}`) : null;
  const copyLabel = copied ? t("connectionFailure.copied") : t("connectionFailure.copyDetails");
  return (
    <ConnectionFailureBody
      className={className}
      compact={compact}
      copyLabel={copyLabel}
      copied={copied}
      description={description}
      hideDescription={hideDescription}
      hideSummary={hideSummary}
      inline={inline}
      onCopy={handleCopy}
      onRetry={onRetry}
      rawText={copyText}
      summary={summary}
      testID={testID}
    />
  );
}
