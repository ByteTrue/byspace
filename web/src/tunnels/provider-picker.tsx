import { useCallback, useMemo, type ReactNode } from "react";
import { RotateCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { TunnelProviderInfo } from "@/protocol/tunnels";
import { SettingsInfoTip } from "@/components/settings/headings/settings-info-tip";
import { DropdownMenuItem } from "@/ui/dropdown-menu";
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
  closeOnSelect = true,
  testID,
}: TunnelProviderMenuItemsProps) {
  const { t } = useTranslation();
  const loadingIcon = useMemo(() => <Spinner className="size-3.5" />, []);
  const retryIcon = useMemo(() => <RotateCw className="size-3.5" />, []);
  const handleRetry = useCallback(() => onRetry(), [onRetry]);
  if (load.status === "loading") {
    return (
      <DropdownMenuItem disabled data-testid={`${testID}-loading`}>
        {loadingIcon}
        {t("tunnels.loadingProviders")}
      </DropdownMenuItem>
    );
  }
  if (load.status === "error") {
    return (
      <DropdownMenuItem data-testid={`${testID}-retry`} onSelect={handleRetry}>
        {retryIcon}
        <span className="flex flex-col">
          <span>{t("tunnels.retry")}</span>
          {load.message ? (
            <span className="text-xs text-muted-foreground">{load.message}</span>
          ) : null}
        </span>
      </DropdownMenuItem>
    );
  }
  if (load.providers.length === 0) {
    return (
      <DropdownMenuItem disabled data-testid={`${testID}-empty`}>
        {t("tunnels.noProviders")}
      </DropdownMenuItem>
    );
  }
  return (
    <>
      {load.providers.map((provider) => (
        <TunnelProviderOption
          key={provider.id}
          provider={provider}
          disabled={disabled}
          closeOnSelect={closeOnSelect}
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
  closeOnSelect: boolean;
  onSelect(providerId: string): void;
  testID: string;
}) {
  const { t } = useTranslation();
  const available = provider.availability.status === "available";
  const detail = providerDetail(provider);
  const handleSelect = useCallback(() => onSelect(provider.id), [onSelect, provider.id]);
  let trailing: ReactNode = null;
  if (available && detail) {
    trailing = <SettingsInfoTip title={provider.label} info={detail} testID={`${testID}-info`} />;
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
    <DropdownMenuItem
      disabled={!available || disabled}
      data-testid={testID}
      onSelect={handleSelect}
    >
      <span className="flex flex-1 items-center justify-between gap-2">
        <span>{provider.label}</span>
        {trailing}
      </span>
    </DropdownMenuItem>
  );
}
