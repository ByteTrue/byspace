import { type ChangeEvent, useCallback, useMemo } from "react";
import { X } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { SettingsCard, SettingsSwitch } from "@/components/settings";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import {
  MCP_HUB_IMAGE_APIS,
  MCP_HUB_IMAGE_RESOLUTIONS,
  MCP_HUB_VIDEO_APIS,
  type McpHubImageApi,
  type McpHubImageResolution,
  type McpHubVideoApi,
} from "@/protocol/mcp-hub/rpc-schemas";
import { Button } from "@/ui/button";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { Item, ItemContent, ItemTitle } from "@/ui/item";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import type { McpHubFormModel, McpHubFormState } from "./form-model";
import type { McpHubHeaderRow } from "./headers";
import { McpHubHeadersField } from "./headers-field";
import type {
  McpHubHeaderOwner,
  McpHubImageFieldError,
  McpHubImageSection as McpHubImageSectionState,
  McpHubImageVendorRow,
  McpHubVideoSection,
} from "./image-form";
import { SecretField } from "./secret-field";

// Protocol names are product names; they stay untranslated.
const IMAGE_API_LABELS: Record<McpHubImageApi, string> = {
  openai: "OpenAI",
  gemini: "Google Gemini",
  dashscope: "Alibaba Cloud DashScope",
  ark: "Volcengine Ark",
  openrouter: "OpenRouter",
};

const VIDEO_API_LABELS: Record<McpHubVideoApi, string> = {
  "openai-videos": "OpenAI Videos",
  ark: "Volcengine Ark",
};

interface SelectOption {
  value: string;
  label: string;
}

const IMAGE_API_OPTIONS: SelectOption[] = MCP_HUB_IMAGE_APIS.map((api) => ({
  value: api,
  label: IMAGE_API_LABELS[api],
}));

// A vendor is titled by its protocol; vendors sharing one are numbered.
function imageVendorTitle(row: McpHubImageVendorRow): string {
  const label = IMAGE_API_LABELS[row.api];
  return row.ordinal === null ? label : `${label} ${row.ordinal}`;
}

// Radix Select can't offer an empty value, so "no video vendor" travels under this one.
const NO_VIDEO = "none";

function isImageApi(value: string): value is McpHubImageApi {
  return MCP_HUB_IMAGE_APIS.some((api) => api === value);
}

function isVideoApi(value: string): value is McpHubVideoApi {
  return MCP_HUB_VIDEO_APIS.some((api) => api === value);
}

function isResolution(value: string): value is McpHubImageResolution {
  return MCP_HUB_IMAGE_RESOLUTIONS.some((resolution) => resolution === value);
}

function errorText(
  error: McpHubImageFieldError | null,
  required: string,
  t: TFunction,
): string | null {
  switch (error) {
    case "invalidUrl":
      return t("settings.mcpHub.invalidUrl");
    case "notAbsolute":
      return t("settings.mcpHub.image.outputDirAbsolute");
    case "required":
      return required;
    case null:
      return null;
  }
}

// The Image section: the capability switch, the image vendors with the default route, and the
// video vendor. The vendor fields show only while Image is on; a save leaves them out otherwise.
export function McpHubImageSection({
  model,
  state,
}: {
  model: McpHubFormModel;
  state: McpHubFormState;
}) {
  const { t } = useTranslation();
  const setImage = useCallback(
    (enabled: boolean) => model.setCapability("image", enabled),
    [model],
  );
  return (
    <SettingsSection
      title={t("settings.mcpHub.image.title")}
      description={t("settings.mcpHub.image.description")}
    >
      <SettingsCard>
        <SettingsSwitch
          label={t("settings.mcpHub.image.capability")}
          hint={t("settings.mcpHub.nextSession")}
          value={state.capabilities.image}
          onValueChange={setImage}
          disabled={state.saving}
          testID="mcp-hub-image-capability"
        />
      </SettingsCard>
      {state.capabilities.image ? (
        <>
          <ImageVendors model={model} image={state.image} disabled={state.saving} />
          <ImageDefaults model={model} image={state.image} disabled={state.saving} />
          <VideoVendor model={model} video={state.image.video} disabled={state.saving} />
        </>
      ) : null}
    </SettingsSection>
  );
}

function ImageVendors({
  model,
  image,
  disabled,
}: {
  model: McpHubFormModel;
  image: McpHubImageSectionState;
  disabled: boolean;
}) {
  const { t } = useTranslation();
  const addVendor = useCallback(
    (api: string) => {
      if (isImageApi(api)) {
        model.editImage({ type: "addVendor", api });
      }
    },
    [model],
  );
  return (
    <div className="mt-4 flex flex-col gap-2">
      <FieldLabel>{t("settings.mcpHub.image.vendors")}</FieldLabel>
      <SettingsCard>
        {image.vendors.length === 0 ? (
          <Item variant="outline">
            <ItemContent>
              <span className="text-sm text-muted-foreground">
                {t("settings.mcpHub.image.noVendors")}
              </span>
            </ItemContent>
          </Item>
        ) : (
          image.vendors.map((row) => (
            <ImageVendorRow key={row.vendor} model={model} row={row} disabled={disabled} />
          ))
        )}
        <Item variant="outline">
          <ItemContent>
            <Select value="" onValueChange={addVendor} disabled={disabled}>
              <SelectTrigger
                aria-label={t("settings.mcpHub.image.addVendor")}
                data-testid="mcp-hub-image-add-vendor"
              >
                <SelectValue placeholder={t("settings.mcpHub.image.addVendor")} />
              </SelectTrigger>
              <SelectContent>
                {MCP_HUB_IMAGE_APIS.map((api) => (
                  <SelectItem key={api} value={api}>
                    {IMAGE_API_LABELS[api]}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </ItemContent>
        </Item>
      </SettingsCard>
    </div>
  );
}

function ImageVendorRow({
  model,
  row,
  disabled,
}: {
  model: McpHubFormModel;
  row: McpHubImageVendorRow;
  disabled: boolean;
}) {
  const { t } = useTranslation();
  const { vendor } = row;
  const id = `mcp-hub-image-vendor-${vendor}`;
  const owner = useMemo<McpHubHeaderOwner>(() => ({ kind: "imageVendor", vendor }), [vendor]);
  const setApi = useCallback(
    (api: string) => {
      if (isImageApi(api)) {
        model.editImage({ type: "setVendorApi", vendor, api });
      }
    },
    [model, vendor],
  );
  const setBaseUrl = useCallback(
    (value: string) => model.editImage({ type: "setVendorBaseUrl", vendor, value }),
    [model, vendor],
  );
  const setKey = useCallback(
    (value: string) => model.editImage({ type: "setVendorKey", vendor, value }),
    [model, vendor],
  );
  const clearKey = useCallback(
    () => model.editImage({ type: "clearVendorKey", vendor }),
    [model, vendor],
  );
  const keepKey = useCallback(
    () => model.editImage({ type: "keepVendorKey", vendor }),
    [model, vendor],
  );
  const remove = useCallback(
    () => model.editImage({ type: "removeVendor", vendor }),
    [model, vendor],
  );
  return (
    <Item variant="outline" className="items-start" data-testid={id}>
      <ItemContent className="gap-3">
        <ItemTitle>{imageVendorTitle(row)}</ItemTitle>
        <FieldGroup className="gap-3">
          <SelectField
            id={`${id}-api`}
            label={t("settings.mcpHub.image.protocol")}
            value={row.api}
            options={IMAGE_API_OPTIONS}
            error={null}
            disabled={disabled}
            onChange={setApi}
          />
          <TextField
            id={`${id}-base-url`}
            label={t("settings.mcpHub.image.baseUrl")}
            placeholder={t("settings.mcpHub.image.baseUrlPlaceholder")}
            value={row.baseUrl}
            error={errorText(row.baseUrlError, "", t)}
            disabled={disabled}
            onChange={setBaseUrl}
          />
          <SecretField
            id={`${id}-key`}
            label={t("settings.mcpHub.image.apiKey")}
            field={row.apiKey}
            error={null}
            disabled={disabled}
            onChange={setKey}
            onClear={clearKey}
            onKeep={keepKey}
          />
          <HeadersOf
            model={model}
            owner={owner}
            idPrefix={id}
            rows={row.headers}
            disabled={disabled}
          />
        </FieldGroup>
      </ItemContent>
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={disabled}
        aria-label={t("settings.mcpHub.image.removeVendor", { vendor })}
        onClick={remove}
      >
        <X aria-hidden="true" />
      </Button>
    </Item>
  );
}

// The default route: which vendor and model generate_image uses, how large it draws, and where
// it saves.
function ImageDefaults({
  model,
  image,
  disabled,
}: {
  model: McpHubFormModel;
  image: McpHubImageSectionState;
  disabled: boolean;
}) {
  const { t } = useTranslation();
  const setDefaultVendor = useCallback(
    (vendor: string) => model.editImage({ type: "setDefaultVendor", vendor }),
    [model],
  );
  const setModel = useCallback(
    (value: string) => model.editImage({ type: "setModel", value }),
    [model],
  );
  const setResolution = useCallback(
    (value: string) => {
      if (isResolution(value)) {
        model.editImage({ type: "setResolution", value });
      }
    },
    [model],
  );
  const touchModel = useCallback(() => model.editImage({ type: "touchModel" }), [model]);
  const setOutputDir = useCallback(
    (value: string) => model.editImage({ type: "setOutputDir", value }),
    [model],
  );
  const vendorOptions = useMemo(
    () => image.vendors.map((row) => ({ value: row.vendor, label: imageVendorTitle(row) })),
    [image.vendors],
  );
  const resolutionOptions = useMemo(
    () =>
      MCP_HUB_IMAGE_RESOLUTIONS.map((resolution) => ({
        value: resolution,
        label: resolution === "auto" ? t("settings.mcpHub.image.resolutionAuto") : resolution,
      })),
    [t],
  );
  if (image.vendors.length === 0) {
    return null;
  }
  const defaultVendorError = errorText(
    image.defaultVendorError,
    t("settings.mcpHub.image.defaultVendorRequired"),
    t,
  );
  return (
    <div className="mt-4">
      <SettingsCard>
        <Item variant="outline">
          <ItemContent>
            <FieldGroup className="gap-3">
              <SelectField
                id="mcp-hub-image-default-vendor"
                label={t("settings.mcpHub.image.defaultVendor")}
                placeholder={t("settings.mcpHub.image.defaultVendorPlaceholder")}
                value={image.defaultVendor}
                options={vendorOptions}
                error={defaultVendorError}
                disabled={disabled}
                onChange={setDefaultVendor}
              />
              <TextField
                id="mcp-hub-image-model"
                label={t("settings.mcpHub.image.model")}
                value={image.model}
                error={errorText(image.modelError, t("settings.mcpHub.image.modelRequired"), t)}
                disabled={disabled}
                onChange={setModel}
                onBlur={touchModel}
              />
              <SelectField
                id="mcp-hub-image-resolution"
                label={t("settings.mcpHub.image.resolution")}
                value={image.resolution}
                options={resolutionOptions}
                error={null}
                disabled={disabled}
                onChange={setResolution}
              />
              <TextField
                id="mcp-hub-image-output-dir"
                label={t("settings.mcpHub.image.outputDir")}
                description={t("settings.mcpHub.image.outputDirHint")}
                value={image.outputDir}
                error={errorText(image.outputDirError, "", t)}
                disabled={disabled}
                onChange={setOutputDir}
              />
            </FieldGroup>
          </ItemContent>
        </Item>
      </SettingsCard>
    </div>
  );
}

const VIDEO_OWNER: McpHubHeaderOwner = { kind: "video" };

// The one video vendor generate_video uses; "None" leaves video unconfigured.
function VideoVendor({
  model,
  video,
  disabled,
}: {
  model: McpHubFormModel;
  video: McpHubVideoSection;
  disabled: boolean;
}) {
  const { t } = useTranslation();
  const setApi = useCallback(
    (value: string) => {
      if (value === NO_VIDEO || isVideoApi(value)) {
        model.editImage({ type: "setVideoApi", api: value === NO_VIDEO ? "" : value });
      }
    },
    [model],
  );
  const setBaseUrl = useCallback(
    (value: string) => model.editImage({ type: "setVideoBaseUrl", value }),
    [model],
  );
  const setModel = useCallback(
    (value: string) => model.editImage({ type: "setVideoModel", value }),
    [model],
  );
  const touchModel = useCallback(() => model.editImage({ type: "touchVideoModel" }), [model]);
  const setOutputDir = useCallback(
    (value: string) => model.editImage({ type: "setVideoOutputDir", value }),
    [model],
  );
  const setKey = useCallback(
    (value: string) => model.editImage({ type: "setVideoKey", value }),
    [model],
  );
  const clearKey = useCallback(() => model.editImage({ type: "clearVideoKey" }), [model]);
  const keepKey = useCallback(() => model.editImage({ type: "keepVideoKey" }), [model]);
  const options = useMemo(
    () => [
      { value: NO_VIDEO, label: t("settings.mcpHub.video.none") },
      ...MCP_HUB_VIDEO_APIS.map((api) => ({ value: api, label: VIDEO_API_LABELS[api] })),
    ],
    [t],
  );
  return (
    <div className="mt-4 flex flex-col gap-2">
      <FieldLabel>{t("settings.mcpHub.video.title")}</FieldLabel>
      <SettingsCard>
        <Item variant="outline">
          <ItemContent>
            <FieldGroup className="gap-3">
              <SelectField
                id="mcp-hub-video-api"
                label={t("settings.mcpHub.image.protocol")}
                value={video.api || NO_VIDEO}
                options={options}
                error={null}
                disabled={disabled}
                onChange={setApi}
              />
              {video.api ? (
                <>
                  <TextField
                    id="mcp-hub-video-model"
                    label={t("settings.mcpHub.video.model")}
                    value={video.model}
                    error={errorText(video.modelError, t("settings.mcpHub.video.modelRequired"), t)}
                    disabled={disabled}
                    onChange={setModel}
                    onBlur={touchModel}
                  />
                  <TextField
                    id="mcp-hub-video-base-url"
                    label={t("settings.mcpHub.video.baseUrl")}
                    placeholder={t("settings.mcpHub.video.baseUrlPlaceholder")}
                    value={video.baseUrl}
                    error={errorText(video.baseUrlError, "", t)}
                    disabled={disabled}
                    onChange={setBaseUrl}
                  />
                  <SecretField
                    id="mcp-hub-video-key"
                    label={t("settings.mcpHub.video.apiKey")}
                    field={video.apiKey}
                    error={null}
                    disabled={disabled}
                    onChange={setKey}
                    onClear={clearKey}
                    onKeep={keepKey}
                  />
                  <TextField
                    id="mcp-hub-video-output-dir"
                    label={t("settings.mcpHub.video.outputDir")}
                    description={t("settings.mcpHub.video.outputDirHint")}
                    value={video.outputDir}
                    error={errorText(video.outputDirError, "", t)}
                    disabled={disabled}
                    onChange={setOutputDir}
                  />
                  <HeadersOf
                    model={model}
                    owner={VIDEO_OWNER}
                    idPrefix="mcp-hub-video"
                    rows={video.headers}
                    disabled={disabled}
                  />
                </>
              ) : null}
            </FieldGroup>
          </ItemContent>
        </Item>
      </SettingsCard>
    </div>
  );
}

function HeadersOf({
  model,
  owner,
  idPrefix,
  rows,
  disabled,
}: {
  model: McpHubFormModel;
  owner: McpHubHeaderOwner;
  idPrefix: string;
  rows: McpHubHeaderRow[];
  disabled: boolean;
}) {
  const add = useCallback(() => model.editImage({ type: "addHeader", owner }), [model, owner]);
  const setName = useCallback(
    (id: string, name: string) => model.editImage({ type: "setHeaderName", owner, id, name }),
    [model, owner],
  );
  const setValue = useCallback(
    (id: string, value: string) => model.editImage({ type: "setHeaderValue", owner, id, value }),
    [model, owner],
  );
  const remove = useCallback(
    (id: string) => model.editImage({ type: "removeHeader", owner, id }),
    [model, owner],
  );
  return (
    <McpHubHeadersField
      idPrefix={idPrefix}
      rows={rows}
      disabled={disabled}
      onAdd={add}
      onNameChange={setName}
      onValueChange={setValue}
      onRemove={remove}
    />
  );
}

function SelectField({
  id,
  label,
  placeholder,
  value,
  options,
  error,
  disabled,
  onChange,
}: {
  id: string;
  label: string;
  placeholder?: string;
  value: string;
  options: SelectOption[];
  error: string | null;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <Field data-invalid={error ? true : undefined}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Select value={value} onValueChange={onChange} disabled={disabled}>
        <SelectTrigger id={id} data-testid={id} aria-invalid={error ? true : undefined}>
          <SelectValue placeholder={placeholder} />
        </SelectTrigger>
        <SelectContent>
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {error ? <FieldError>{error}</FieldError> : null}
    </Field>
  );
}

function TextField({
  id,
  label,
  description,
  placeholder,
  value,
  error,
  disabled,
  onChange,
  onBlur,
}: {
  id: string;
  label: string;
  description?: string;
  placeholder?: string;
  value: string;
  error: string | null;
  disabled: boolean;
  onChange: (value: string) => void;
  onBlur?: () => void;
}) {
  const change = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onChange(event.target.value),
    [onChange],
  );
  return (
    <Field data-invalid={error ? true : undefined}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      <Input
        id={id}
        autoComplete="off"
        value={value}
        placeholder={placeholder}
        aria-invalid={error ? true : undefined}
        disabled={disabled}
        onChange={change}
        onBlur={onBlur}
      />
      {error ? <FieldError>{error}</FieldError> : null}
    </Field>
  );
}
