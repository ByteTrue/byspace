import { type ChangeEvent, useCallback } from "react";
import { Copy, GripVertical, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { SettingsCard, SettingsSwitch } from "@/components/settings";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useToast } from "@/contexts/toast-context";
import { parseAppLanguage } from "@/i18n/locales";
import * as Clipboard from "@/platform/clipboard";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import {
  CodeBlock,
  CodeBlockActions,
  CodeBlockContent,
  CodeBlockHeader,
  CodeBlockTitle,
} from "@/ui/code-block";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { Item, ItemContent, ItemGroup, ItemTitle } from "@/ui/item";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import { Spinner } from "@/ui/spinner";
import { SortableList, type SortableItemProps } from "@/widgets/sortable-list";
import type {
  McpHubFieldError,
  McpHubFormModel,
  McpHubFormState,
  McpHubSecretField,
  McpHubVendorRow,
} from "./mcp-hub-form-model";
import { useMcpHubForm } from "./use-mcp-hub-form";

// Vendor names are brands; they stay untranslated.
const VENDOR_LABELS: Record<string, string> = {
  "exa-free": "Exa Free",
  bing: "Bing",
  searxng: "SearXNG",
  bocha: "Bocha",
  tavily: "Tavily",
  exa: "Exa",
  brave: "Brave",
  jina: "Jina",
  firecrawl: "Firecrawl",
  you: "You.com",
  deepseek: "DeepSeek",
  volcengine: "Volcengine",
  wsa: "Tencent WSA",
  tinyfish: "TinyFish",
};

function vendorLabel(vendor: string): string {
  return VENDOR_LABELS[vendor] ?? vendor;
}

function fieldErrorText(error: McpHubFieldError | null, t: TFunction): string | null {
  switch (error) {
    case "invalidUrl":
      return t("settings.mcpHub.invalidUrl");
    case "required":
      return t("settings.mcpHub.webSearch.baseUrlRequired");
    case null:
      return null;
  }
}

export function McpHubSettings({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const { model, state, save } = useMcpHubForm(serverId);

  switch (state.load.status) {
    case "connecting":
      return (
        <ItemGroup className="items-center p-4">
          <span className="text-sm leading-[normal] text-muted-foreground">
            {t("settings.mcpHub.unavailable")}
          </span>
        </ItemGroup>
      );
    case "loading":
      return (
        <div className="flex justify-center p-6">
          <Spinner aria-label={t("settings.mcpHub.loading")} />
        </div>
      );
    case "failed":
      return (
        <Alert variant="destructive">
          <AlertTitle>{t("settings.mcpHub.loadFailed")}</AlertTitle>
          {state.load.message ? <AlertDescription>{state.load.message}</AlertDescription> : null}
        </Alert>
      );
    case "loaded":
      return (
        <div className="flex flex-col">
          <WebSearchSection model={model} state={state} />
          <SaveBar model={model} state={state} onSave={save} />
          <ConnectSection model={model} state={state} />
        </div>
      );
  }
}

function WebSearchSection({ model, state }: { model: McpHubFormModel; state: McpHubFormState }) {
  const { t } = useTranslation();
  const reorder = useCallback(
    (rows: McpHubVendorRow[]) => model.reorderVendors(rows.map((row) => row.vendor)),
    [model],
  );
  const setWebSearch = useCallback(
    (enabled: boolean) => model.setCapability("webSearch", enabled),
    [model],
  );
  const renderRow = useCallback(
    (row: McpHubVendorRow, sortable: SortableItemProps) => (
      <VendorRow
        key={row.vendor}
        row={row}
        sortable={sortable}
        model={model}
        disabled={state.saving}
      />
    ),
    [model, state.saving],
  );
  return (
    <SettingsSection
      title={t("settings.mcpHub.webSearch.title")}
      description={t("settings.mcpHub.webSearch.description")}
    >
      <SettingsCard>
        <SettingsSwitch
          label={t("settings.mcpHub.webSearch.capability")}
          hint={t("settings.mcpHub.nextSession")}
          value={state.capabilities.webSearch}
          onValueChange={setWebSearch}
          disabled={state.saving}
          testID="mcp-hub-web-search-capability"
        />
      </SettingsCard>
      <div className="mt-4 flex flex-col gap-2">
        <FieldLabel>{t("settings.mcpHub.webSearch.vendors")}</FieldLabel>
        <FieldDescription>{t("settings.mcpHub.webSearch.vendorsHint")}</FieldDescription>
        <SettingsCard>
          {state.chain.length === 0 ? (
            <Item variant="outline">
              <ItemContent>
                <span className="text-sm text-muted-foreground">
                  {t("settings.mcpHub.webSearch.emptyChain")}
                </span>
              </ItemContent>
            </Item>
          ) : (
            <SortableList
              items={state.chain}
              getId={vendorOf}
              onReorder={reorder}
              render={renderRow}
            />
          )}
          {state.availableVendors.length > 0 ? (
            <AddVendorRow model={model} vendors={state.availableVendors} disabled={state.saving} />
          ) : null}
        </SettingsCard>
      </div>
      <div className="mt-4">
        <SettingsCard>
          <Item variant="outline">
            <ItemContent>
              <SecretField
                id="mcp-hub-web-proxy"
                label={t("settings.mcpHub.webSearch.proxy")}
                description={t("settings.mcpHub.webSearch.proxyHint")}
                field={state.proxy}
                error={fieldErrorText(state.proxyError, t)}
                disabled={state.saving}
                onChange={model.setProxy}
                onClear={model.clearProxy}
                onKeep={model.keepProxy}
              />
            </ItemContent>
          </Item>
        </SettingsCard>
      </div>
    </SettingsSection>
  );
}

function vendorOf(row: McpHubVendorRow): string {
  return row.vendor;
}

function AddVendorRow({
  model,
  vendors,
  disabled,
}: {
  model: McpHubFormModel;
  vendors: string[];
  disabled: boolean;
}) {
  const { t } = useTranslation();
  return (
    <Item variant="outline">
      <ItemContent>
        <Select value="" onValueChange={model.addVendor} disabled={disabled}>
          <SelectTrigger
            aria-label={t("settings.mcpHub.webSearch.addVendor")}
            data-testid="mcp-hub-add-vendor"
          >
            <SelectValue placeholder={t("settings.mcpHub.webSearch.addVendor")} />
          </SelectTrigger>
          <SelectContent>
            {vendors.map((vendor) => (
              <SelectItem key={vendor} value={vendor}>
                {vendorLabel(vendor)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </ItemContent>
    </Item>
  );
}

function VendorRow({
  row,
  sortable,
  model,
  disabled,
}: {
  row: McpHubVendorRow;
  sortable: SortableItemProps;
  model: McpHubFormModel;
  disabled: boolean;
}) {
  const { t } = useTranslation();
  const name = vendorLabel(row.vendor);
  const baseUrlError = fieldErrorText(row.baseUrlError, t);
  const baseUrlId = `mcp-hub-vendor-${row.vendor}-base-url`;
  const { vendor } = row;
  const setKey = useCallback((value: string) => model.setVendorKey(vendor, value), [model, vendor]);
  const clearKey = useCallback(() => model.clearVendorKey(vendor), [model, vendor]);
  const keepKey = useCallback(() => model.keepVendorKey(vendor), [model, vendor]);
  const setBaseUrl = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => model.setVendorBaseUrl(vendor, event.target.value),
    [model, vendor],
  );
  const remove = useCallback(() => model.removeVendor(vendor), [model, vendor]);
  return (
    <Item
      ref={sortable.nodeRef}
      variant="outline"
      className={sortable.isDragging ? "items-start bg-background" : "items-start"}
      style={sortable.style}
      data-testid={`mcp-hub-vendor-${row.vendor}`}
    >
      <Button
        ref={sortable.handle.ref}
        variant="ghost"
        size="icon-sm"
        className="cursor-grab touch-none active:cursor-grabbing"
        disabled={disabled}
        aria-label={t("settings.mcpHub.webSearch.dragHandle", { vendor: name })}
        {...sortable.handle.attributes}
        {...sortable.handle.listeners}
      >
        <GripVertical aria-hidden="true" />
      </Button>
      <ItemContent className="gap-3">
        <ItemTitle>{name}</ItemTitle>
        <FieldGroup className="gap-3">
          {row.needsKey ? (
            <SecretField
              id={`mcp-hub-vendor-${row.vendor}-key`}
              label={t("settings.mcpHub.webSearch.apiKey")}
              field={row.apiKey}
              error={null}
              disabled={disabled}
              onChange={setKey}
              onClear={clearKey}
              onKeep={keepKey}
            />
          ) : (
            <FieldDescription>{t("settings.mcpHub.webSearch.keyless")}</FieldDescription>
          )}
          <Field data-invalid={baseUrlError ? true : undefined}>
            <FieldLabel htmlFor={baseUrlId}>{t("settings.mcpHub.webSearch.baseUrl")}</FieldLabel>
            <Input
              id={baseUrlId}
              value={row.baseUrl}
              placeholder={t("settings.mcpHub.webSearch.baseUrlPlaceholder")}
              aria-invalid={baseUrlError ? true : undefined}
              disabled={disabled}
              onChange={setBaseUrl}
            />
            {baseUrlError ? <FieldError>{baseUrlError}</FieldError> : null}
          </Field>
        </FieldGroup>
      </ItemContent>
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={disabled}
        aria-label={t("settings.mcpHub.webSearch.removeVendor", { vendor: name })}
        onClick={remove}
      >
        <X aria-hidden="true" />
      </Button>
    </Item>
  );
}

// A write-only secret: the host only says whether one is saved, so the input starts empty and
// typing replaces it.
function SecretField({
  id,
  label,
  description,
  field,
  error,
  disabled,
  onChange,
  onClear,
  onKeep,
}: {
  id: string;
  label: string;
  description?: string;
  field: McpHubSecretField;
  error: string | null;
  disabled: boolean;
  onChange: (value: string) => void;
  onClear: () => void;
  onKeep: () => void;
}) {
  const { t } = useTranslation();
  const change = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onChange(event.target.value),
    [onChange],
  );
  let placeholder = t("settings.mcpHub.secret.notSet");
  if (field.action === "clear") {
    placeholder = t("settings.mcpHub.secret.willClear");
  } else if (field.stored) {
    placeholder = t("settings.mcpHub.secret.stored");
  }
  return (
    <Field data-invalid={error ? true : undefined}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      <div className="flex items-center gap-2">
        <Input
          id={id}
          type="password"
          autoComplete="off"
          value={field.action === "replace" ? field.value : ""}
          placeholder={placeholder}
          aria-invalid={error ? true : undefined}
          disabled={disabled || field.action === "clear"}
          onChange={change}
        />
        {field.action !== "keep" ? (
          <Button variant="outline" disabled={disabled} onClick={onKeep}>
            {t("settings.mcpHub.secret.undo")}
          </Button>
        ) : null}
        {field.action === "keep" && field.stored ? (
          <Button variant="outline" disabled={disabled} onClick={onClear}>
            {t("settings.mcpHub.secret.clear")}
          </Button>
        ) : null}
      </div>
      {error ? <FieldError>{error}</FieldError> : null}
    </Field>
  );
}

function SaveBar({
  model,
  state,
  onSave,
}: {
  model: McpHubFormModel;
  state: McpHubFormState;
  onSave: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div className="mt-4 flex flex-col gap-3">
      {state.saveError ? (
        <Alert variant="destructive">
          <AlertTitle>{t("settings.mcpHub.saveFailed")}</AlertTitle>
          <AlertDescription>{state.saveError}</AlertDescription>
        </Alert>
      ) : null}
      <div className="flex justify-end gap-2">
        <Button
          variant="outline"
          disabled={!state.dirty || state.saving}
          onClick={model.discard}
          data-testid="mcp-hub-discard"
        >
          {t("settings.mcpHub.discard")}
        </Button>
        <Button disabled={!state.canSave} onClick={onSave} data-testid="mcp-hub-save">
          {state.saving ? <Spinner data-icon="inline-start" /> : null}
          {t("settings.mcpHub.save")}
        </Button>
      </div>
    </div>
  );
}

// The setup prompt in the app's language.
function setupPromptFor(prompts: McpHubFormState["setupPrompts"], language: string): string | null {
  if (!prompts) return null;
  return parseAppLanguage(language) === "zh-CN" ? prompts["zh-CN"] : prompts.en;
}

function ConnectSection({ model, state }: { model: McpHubFormModel; state: McpHubFormState }) {
  const { t, i18n } = useTranslation();
  const toast = useToast();
  const copy = useCallback(
    async (text: string, label: string) => {
      if (!(await Clipboard.writeText(text))) {
        toast.error(t("settings.mcpHub.connect.copyFailed"));
        return;
      }
      model.markEntryCopied();
      toast.copied(label);
    },
    [model, t, toast],
  );
  const entry = state.connectEntry;
  const prompt = setupPromptFor(state.setupPrompts, i18n.language);
  const copyEntry = useCallback(() => {
    if (entry) void copy(entry, t("settings.mcpHub.connect.entry"));
  }, [copy, entry, t]);
  const copyPrompt = useCallback(() => {
    if (prompt) void copy(prompt, t("settings.mcpHub.connect.copyPrompt"));
  }, [copy, prompt, t]);
  return (
    <SettingsSection
      title={t("settings.mcpHub.connect.title")}
      description={t("settings.mcpHub.connect.description")}
    >
      <div className="flex flex-col gap-3">
        {state.recopyNeeded ? (
          <Alert>
            <AlertTitle>{t("settings.mcpHub.connect.recopyTitle")}</AlertTitle>
            <AlertDescription>{t("settings.mcpHub.connect.recopyDescription")}</AlertDescription>
          </Alert>
        ) : null}
        {entry ? (
          <CodeBlock>
            <CodeBlockHeader>
              <CodeBlockTitle>{t("settings.mcpHub.connect.entry")}</CodeBlockTitle>
              <CodeBlockActions>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("settings.mcpHub.connect.copyEntry")}
                  data-testid="mcp-hub-copy-entry"
                  onClick={copyEntry}
                >
                  <Copy aria-hidden="true" />
                </Button>
              </CodeBlockActions>
            </CodeBlockHeader>
            <CodeBlockContent>{entry}</CodeBlockContent>
          </CodeBlock>
        ) : null}
        <p className="text-sm text-muted-foreground">
          {t("settings.mcpHub.connect.recopyReminder")}
        </p>
        {prompt ? (
          <div>
            <Button variant="outline" data-testid="mcp-hub-copy-setup-prompt" onClick={copyPrompt}>
              <Copy data-icon="inline-start" />
              {t("settings.mcpHub.connect.copyPrompt")}
            </Button>
          </div>
        ) : null}
      </div>
    </SettingsSection>
  );
}
