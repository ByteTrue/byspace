import { type ChangeEvent, useCallback } from "react";
import { useTranslation } from "react-i18next";
import { SettingsCard, SettingsSwitch } from "@/components/settings";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { Field, FieldError, FieldGroup, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { Item, ItemContent } from "@/ui/item";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import type { McpHubFormModel, McpHubFormState } from "./mcp-hub-form-model";
import { McpHubHeadersField } from "./mcp-hub-headers-field";
import { SecretField } from "./mcp-hub-secret-field";
import {
  MCP_HUB_VISION_APIS,
  type McpHubVisionApi,
  type McpHubVisionFormState,
} from "./mcp-hub-vision-form";

// Protocol names are product names; they stay untranslated.
const VISION_API_LABELS: Record<McpHubVisionApi, string> = {
  "openai-completions": "OpenAI Chat Completions",
  "openai-responses": "OpenAI Responses",
  "anthropic-messages": "Anthropic Messages",
  "google-generative-ai": "Google Generative AI",
};

// The Vision section: the capability switch and the one vision vendor, set by protocol. The
// vendor's fields appear once a protocol is chosen.
export function McpHubVisionSection({
  model,
  state,
}: {
  model: McpHubFormModel;
  state: McpHubFormState;
}) {
  const { t } = useTranslation();
  const setVision = useCallback(
    (enabled: boolean) => model.setCapability("vision", enabled),
    [model],
  );
  return (
    <SettingsSection
      title={t("settings.mcpHub.vision.title")}
      description={t("settings.mcpHub.vision.description")}
    >
      <SettingsCard>
        <SettingsSwitch
          label={t("settings.mcpHub.vision.capability")}
          hint={t("settings.mcpHub.nextSession")}
          value={state.capabilities.vision}
          onValueChange={setVision}
          disabled={state.saving}
          testID="mcp-hub-vision-capability"
        />
      </SettingsCard>
      <div className="mt-4">
        <SettingsCard>
          <Item variant="outline">
            <ItemContent>
              <VisionVendorFields model={model} vision={state.vision} disabled={state.saving} />
            </ItemContent>
          </Item>
        </SettingsCard>
      </div>
    </SettingsSection>
  );
}

function VisionVendorFields({
  model,
  vision,
  disabled,
}: {
  model: McpHubFormModel;
  vision: McpHubVisionFormState;
  disabled: boolean;
}) {
  const { t } = useTranslation();
  return (
    <FieldGroup>
      <ProtocolField model={model} api={vision.api} disabled={disabled} />
      {vision.api ? (
        <>
          <TextField
            id="mcp-hub-vision-model"
            label={t("settings.mcpHub.vision.model")}
            value={vision.model}
            error={vision.modelError ? t("settings.mcpHub.vision.modelRequired") : null}
            disabled={disabled}
            onChange={model.setVisionModel}
          />
          <TextField
            id="mcp-hub-vision-base-url"
            label={t("settings.mcpHub.vision.baseUrl")}
            placeholder={t("settings.mcpHub.vision.baseUrlPlaceholder")}
            value={vision.baseUrl}
            error={vision.baseUrlError ? t("settings.mcpHub.invalidUrl") : null}
            disabled={disabled}
            onChange={model.setVisionBaseUrl}
          />
          <SecretField
            id="mcp-hub-vision-api-key"
            label={t("settings.mcpHub.vision.apiKey")}
            field={vision.apiKey}
            error={null}
            disabled={disabled}
            onChange={model.setVisionKey}
            onClear={model.clearVisionKey}
            onKeep={model.keepVisionKey}
          />
          <McpHubHeadersField
            idPrefix="mcp-hub-vision"
            rows={vision.headers}
            disabled={disabled}
            onAdd={model.addVisionHeader}
            onNameChange={model.setVisionHeaderName}
            onValueChange={model.setVisionHeaderValue}
            onRemove={model.removeVisionHeader}
          />
        </>
      ) : null}
    </FieldGroup>
  );
}

function ProtocolField({
  model,
  api,
  disabled,
}: {
  model: McpHubFormModel;
  api: string;
  disabled: boolean;
}) {
  const { t } = useTranslation();
  return (
    <Field>
      <FieldLabel htmlFor="mcp-hub-vision-api">{t("settings.mcpHub.vision.protocol")}</FieldLabel>
      <Select value={api} onValueChange={model.setVisionApi} disabled={disabled}>
        <SelectTrigger id="mcp-hub-vision-api" data-testid="mcp-hub-vision-api">
          <SelectValue placeholder={t("settings.mcpHub.vision.protocolPlaceholder")} />
        </SelectTrigger>
        <SelectContent>
          {MCP_HUB_VISION_APIS.map((option) => (
            <SelectItem key={option} value={option}>
              {VISION_API_LABELS[option]}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </Field>
  );
}

function TextField({
  id,
  label,
  placeholder,
  value,
  error,
  disabled,
  onChange,
}: {
  id: string;
  label: string;
  placeholder?: string;
  value: string;
  error: string | null;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  const change = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onChange(event.target.value),
    [onChange],
  );
  return (
    <Field data-invalid={error ? true : undefined}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Input
        id={id}
        autoComplete="off"
        value={value}
        placeholder={placeholder}
        aria-invalid={error ? true : undefined}
        disabled={disabled}
        onChange={change}
      />
      {error ? <FieldError>{error}</FieldError> : null}
    </Field>
  );
}
