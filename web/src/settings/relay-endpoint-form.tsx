import { useCallback, useMemo, useState, useSyncExternalStore, type ChangeEvent } from "react";
import { useTranslation } from "react-i18next";
import type { RelayEndpoint } from "@/protocol/messages";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Field, FieldError, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { Switch } from "@/ui/switch";
import { CircleAlert } from "lucide-react";
import {
  normalizeRelayEndpointAddress,
  relayEndpointNeedsHttpsWarning,
} from "@/protocol/relay-endpoints";
import {
  openRelayEndpointForm,
  type RelayEndpointFieldError,
  type RelayEndpointFormModel,
} from "./relay-endpoint-form-model";

function fieldErrorText(error: RelayEndpointFieldError, t: (key: string) => string): string | null {
  switch (error) {
    case "required":
      return t("settings.host.relay.form.errors.required");
    case "invalid":
      return t("settings.host.relay.form.errors.invalidAddress");
    case "duplicate":
      return t("settings.host.relay.form.errors.duplicateAddress");
    default:
      return null;
  }
}

export function RelayEndpointFormSheet({
  endpoint,
  existingEndpoints,
  isSaving,
  saveError,
  onClose,
  onSave,
}: {
  endpoint: RelayEndpoint | null;
  existingEndpoints: readonly RelayEndpoint[];
  isSaving: boolean;
  saveError: string | null;
  onClose: () => void;
  onSave: (endpoint: RelayEndpoint) => void;
}) {
  const { t } = useTranslation();
  const [model] = useState<RelayEndpointFormModel>(() =>
    openRelayEndpointForm({ endpoint, existingEndpoints }),
  );
  const state = useSyncExternalStore(model.subscribe, model.getState);
  const isEditing = endpoint !== null;
  const header = useMemo<SheetHeader>(
    () => ({
      title: isEditing
        ? t("settings.host.relay.form.editTitle")
        : t("settings.host.relay.form.addTitle"),
    }),
    [isEditing, t],
  );

  const handleLabelChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => model.setLabel(event.target.value),
    [model],
  );
  const handleAddressChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => model.setAddress(event.target.value),
    [model],
  );
  const handleUseTlsChange = useCallback((checked: boolean) => model.setUseTls(checked), [model]);
  const handleInternalAddressChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => model.setInternalAddress(event.target.value),
    [model],
  );
  const handleInternalUseTlsChange = useCallback(
    (checked: boolean) => model.setInternalUseTls(checked),
    [model],
  );
  const handleEnabledChange = useCallback((checked: boolean) => model.setEnabled(checked), [model]);
  const handleSubmit = useCallback(() => {
    const next = model.submit();
    if (next) onSave(next);
  }, [model, onSave]);
  const handleSubmitPress = useCallback(() => {
    handleSubmit();
  }, [handleSubmit]);

  const labelError = state.showErrors ? fieldErrorText(state.errors.label, t) : null;
  const addressError = state.showErrors ? fieldErrorText(state.errors.address, t) : null;
  const internalError =
    state.showErrors && state.errors.internalAddress
      ? t("settings.host.relay.form.errors.invalidInternalAddress")
      : null;
  let insecureWarning = false;
  try {
    const normalized = normalizeRelayEndpointAddress(state.address, state.useTls);
    insecureWarning = relayEndpointNeedsHttpsWarning(normalized);
  } catch {
    insecureWarning = false;
  }

  return (
    <AdaptiveModalSheet
      visible
      onClose={onClose}
      header={header}
      testID="relay-endpoint-form-sheet"
    >
      <div className="flex flex-col gap-4">
        {saveError ? (
          <Alert variant="destructive" data-testid="relay-endpoint-form-error">
            <CircleAlert />
            <AlertTitle>{t("settings.host.relay.form.saveErrorTitle")}</AlertTitle>
            <AlertDescription>{saveError}</AlertDescription>
          </Alert>
        ) : null}

        <Field data-invalid={labelError ? true : undefined}>
          <FieldLabel htmlFor="relay-endpoint-label">
            {t("settings.host.relay.form.label")}
          </FieldLabel>
          <Input
            id="relay-endpoint-label"
            value={state.label}
            onChange={handleLabelChange}
            placeholder={t("settings.host.relay.form.labelPlaceholder")}
            aria-label={t("settings.host.relay.form.label")}
            data-testid="relay-endpoint-form-label"
            autoCapitalize="none"
            autoCorrect="off"
          />
          {labelError ? <FieldError>{labelError}</FieldError> : null}
        </Field>

        <Field data-invalid={addressError ? true : undefined}>
          <FieldLabel htmlFor="relay-endpoint-address">
            {t("settings.host.relay.form.address")}
          </FieldLabel>
          <Input
            id="relay-endpoint-address"
            value={state.address}
            onChange={handleAddressChange}
            placeholder={t("settings.host.relay.form.addressPlaceholder")}
            aria-label={t("settings.host.relay.form.address")}
            data-testid="relay-endpoint-form-address"
            autoCapitalize="none"
            autoCorrect="off"
            inputMode="url"
          />
          {addressError ? <FieldError>{addressError}</FieldError> : null}
          {insecureWarning ? (
            <span
              role="note"
              className="text-xs leading-[normal] text-status-warning"
              data-testid="relay-endpoint-form-insecure-warning"
            >
              {t("settings.host.relay.endpoints.insecureWarning")}
            </span>
          ) : null}
        </Field>

        <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
          <span className="text-sm font-normal text-foreground">
            {t("settings.host.relay.form.useTls")}
          </span>
          <Switch
            checked={state.useTls}
            onCheckedChange={handleUseTlsChange}
            aria-label={t("settings.host.relay.form.useTls")}
            data-testid="relay-endpoint-form-use-tls"
          />
        </div>

        <Field data-invalid={internalError ? true : undefined}>
          <FieldLabel htmlFor="relay-endpoint-internal-address">
            {t("settings.host.relay.form.internalAddress")}
          </FieldLabel>
          <Input
            id="relay-endpoint-internal-address"
            value={state.internalAddress}
            onChange={handleInternalAddressChange}
            placeholder={t("settings.host.relay.form.internalAddressPlaceholder")}
            aria-label={t("settings.host.relay.form.internalAddress")}
            data-testid="relay-endpoint-form-internal-address"
            autoCapitalize="none"
            autoCorrect="off"
            inputMode="url"
          />
          {internalError ? <FieldError>{internalError}</FieldError> : null}
        </Field>

        {state.internalAddress.trim().length > 0 ? (
          <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
            <span className="text-sm font-normal text-foreground">
              {t("settings.host.relay.form.internalUseTls")}
            </span>
            <Switch
              checked={state.internalUseTls}
              onCheckedChange={handleInternalUseTlsChange}
              aria-label={t("settings.host.relay.form.internalUseTls")}
              data-testid="relay-endpoint-form-internal-use-tls"
            />
          </div>
        ) : null}

        <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
          <span className="text-sm font-normal text-foreground">
            {t("settings.host.relay.form.enabled")}
          </span>
          <Switch
            checked={state.enabled}
            onCheckedChange={handleEnabledChange}
            aria-label={t("settings.host.relay.form.enabled")}
            data-testid="relay-endpoint-form-enabled"
          />
        </div>

        <div className="mt-2 flex flex-row justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose} disabled={isSaving}>
            {t("common.actions.cancel")}
          </Button>
          <Button
            variant="default"
            size="sm"
            onClick={handleSubmitPress}
            disabled={isSaving}
            data-testid="relay-endpoint-form-save"
          >
            {isSaving ? t("settings.host.relay.form.saving") : t("settings.host.relay.form.save")}
          </Button>
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}
