import { useCallback, useMemo, type KeyboardEvent, type ReactNode } from "react";
import { RotateCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { TunnelProviderInfo } from "@/protocol/tunnels";
import { SettingsInfoTip } from "@/components/settings/headings/settings-info-tip";
import { Spinner } from "@/ui/spinner";

export type TunnelProvidersLoad =
  | { status: "loading" }
  | { status: "error"; message: string | null }
  | { status: "ready"; providers: readonly TunnelProviderInfo[] };

export interface TunnelProviderMenuItemsProps {
  load: TunnelProvidersLoad;
  onRetry(): void;
  onSelect(providerId: string): void;
  disabled?: boolean;
  closeOnSelect?: boolean;
  testID: string;
}

function providerDetail(provider: TunnelProviderInfo): string | null {
  const { availability } = provider;
  if (availability.status === "available") {
    return provider.description ?? availability.detail ?? null;
  }
  return availability.fixHint
    ? `${availability.reason}\n${availability.fixHint}`
    : availability.reason;
}

export function TunnelProviderMenuItems({
  load,
  onRetry,
  onSelect,
  disabled = false,
  testID,
}: TunnelProviderMenuItemsProps) {
  const { t } = useTranslation();
  const loadingIcon = useMemo(() => <Spinner className="size-3.5" />, []);
  const retryIcon = useMemo(() => <RotateCw className="size-3.5" />, []);
  const handleRetry = useCallback(() => onRetry(), [onRetry]);
  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        onRetry();
      }
    },
    [onRetry],
  );
  if (load.status === "loading") {
    return (
      <div
        className="flex items-center gap-2 px-2 py-1.5 text-sm text-muted-foreground"
        data-testid={`${testID}-loading`}
      >
        {loadingIcon}
        {t("tunnels.loadingProviders")}
      </div>
    );
  }
  if (load.status === "error") {
    return (
      <div
        role="button"
        tabIndex={0}
        className="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-sm hover:bg-accent"
        data-testid={`${testID}-retry`}
        onClick={handleRetry}
        onKeyDown={handleKeyDown}
      >
        {retryIcon}
        <span className="flex flex-col">
          <span>{t("tunnels.retry")}</span>
          {load.message ? (
            <span className="text-xs text-muted-foreground">{load.message}</span>
          ) : null}
        </span>
      </div>
    );
  }
  if (load.providers.length === 0) {
    return (
      <div className="px-2 py-1.5 text-sm text-muted-foreground" data-testid={`${testID}-empty`}>
        {t("tunnels.noProviders")}
      </div>
    );
  }
  return (
    <>
      {load.providers.map((provider) => (
        <TunnelProviderOption
          key={provider.id}
          provider={provider}
          disabled={disabled}
          onSelect={onSelect}
          testID={`${testID}-provider-${provider.id}`}
        />
      ))}
    </>
  );
}

function TunnelProviderOption({
  provider,
  disabled,
  onSelect,
  testID,
}: {
  provider: TunnelProviderInfo;
  disabled: boolean;
  onSelect(providerId: string): void;
  testID: string;
}) {
  const { t } = useTranslation();
  const available = provider.availability.status === "available";
  const detail = providerDetail(provider);
  const handleSelect = useCallback(() => {
    if (!available || disabled) return;
    onSelect(provider.id);
  }, [available, disabled, onSelect, provider.id]);
  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        handleSelect();
      }
    },
    [handleSelect],
  );
  let trailing: ReactNode = null;
  if (available && detail) {
    trailing = (
      <span className="ml-auto">
        <SettingsInfoTip title={provider.label} info={detail} testID={`${testID}-info`} />
      </span>
    );
  } else if (!available) {
    trailing = (
      <span className="ml-auto flex items-center gap-1.5">
        <span className="text-xs text-muted-foreground">{t("tunnels.unavailable")}</span>
        {detail ? (
          <SettingsInfoTip title={provider.label} info={detail} testID={`${testID}-info`} />
        ) : null}
      </span>
    );
  }
  return (
    <div
      role="menuitem"
      tabIndex={!available || disabled ? -1 : 0}
      aria-disabled={!available || disabled ? true : undefined}
      className={
        !available || disabled
          ? "flex items-center gap-2 rounded-md px-2 py-1.5 text-sm opacity-50"
          : "flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-sm hover:bg-accent"
      }
      data-testid={testID}
      onClick={handleSelect}
      onKeyDown={handleKeyDown}
    >
      <span className="flex flex-1 items-center justify-between gap-2">
        <span>{provider.label}</span>
        {trailing}
      </span>
    </div>
  );
}
