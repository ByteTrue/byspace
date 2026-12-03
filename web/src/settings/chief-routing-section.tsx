import type { AgentModelDefinition } from "@/protocol/agent-types";
import { ChiefProviderOptionsSchema } from "@/protocol/messages";
import type { ChiefConfig, ChiefConfigPatch, ChiefProvider } from "@/protocol/messages";
import type { TFunction } from "i18next";
import { Check, CircleAlert, Copy, QrCode, RefreshCw } from "lucide-react";
import QRCode from "qrcode";
import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ChangeEvent,
  type Dispatch,
  type ReactElement,
  type SetStateAction,
} from "react";
import { useTranslation } from "react-i18next";
import { useChiefStatus } from "@/chief/use-chief-missions";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { toErrorMessage } from "@/lib/error-messages";
import { writeText as copyStringToClipboard } from "@/platform/clipboard";
import { filterSelectableModels } from "@/provider-selection/model-catalog";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Spinner } from "@/ui/spinner";
import { Switch } from "@/ui/switch";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";
import { SelectField, type SelectFieldOption } from "@/widgets/select-field";

export const CHIEF_PROVIDERS: readonly ChiefProvider[] = ["pi", "opencode"];
export const DEFAULT_CHIEF_PROVIDER: ChiefProvider = "pi";
export const DEFAULT_CHIEF_MODE = "yolo";
export const DEFAULT_HEARTBEAT_INTERVAL_MINS = 30;
export const DEFAULT_DREAM_INTERVAL_HOURS = 6;
export const DEFAULT_DREAM_MIN_ENTRIES = 6;

const AUTO_OPTION_VALUE = "__auto__";
const FALLBACK_THINKING_IDS = ["off", "minimal", "low", "medium", "high", "xhigh"] as const;

export interface ChiefSettingsDraft {
  workspace: string;
  provider: ChiefProvider;
  providerOptions: string;
  model: string;
  thinking: string;
  mode: string;
  telegramEnabled: boolean;
  telegramToken: string;
  telegramAllowFrom: string;
  telegramGroupReplyAll: boolean;
  telegramShowThinking: boolean;
  telegramShowTools: boolean;
  heartbeatEnabled: boolean;
  heartbeatIntervalMins: string;
  dreamEnabled: boolean;
  dreamIntervalHours: string;
  dreamMinEntries: string;
}

export interface ChiefSettingsValidationResult {
  heartbeatError: string | null;
  dreamError: string | null;
  providerOptionsError: string | null;
  hasErrors: boolean;
}

function normalizeTrimmedString(value: unknown, fallback = ""): string {
  return typeof value === "string" && value.trim().length > 0 ? value.trim() : fallback;
}

function normalizeAllowFromDraft(rawAllowFrom: unknown): string {
  if (Array.isArray(rawAllowFrom)) {
    return rawAllowFrom.join(", ");
  }
  return normalizeTrimmedString(rawAllowFrom);
}

function resolveTelegramDraft(telegram: ChiefConfig["telegram"]): {
  telegramEnabled: boolean;
  telegramToken: string;
  telegramAllowFrom: string;
  telegramGroupReplyAll: boolean;
  telegramShowThinking: boolean;
  telegramShowTools: boolean;
} {
  const telegramToken = typeof telegram?.token === "string" ? telegram.token : "";
  return {
    telegramEnabled: telegram?.enabled ?? Boolean(telegramToken.trim()),
    telegramToken,
    telegramAllowFrom: normalizeAllowFromDraft(telegram?.allowFrom),
    telegramGroupReplyAll: telegram?.groupReplyAll ?? false,
    telegramShowThinking: telegram?.showThinking ?? true,
    telegramShowTools: telegram?.showTools ?? true,
  };
}

function resolveSchedulerDraft(
  heartbeat: ChiefConfig["heartbeat"],
  dream: ChiefConfig["dream"],
): {
  heartbeatEnabled: boolean;
  heartbeatIntervalMins: string;
  dreamEnabled: boolean;
  dreamIntervalHours: string;
  dreamMinEntries: string;
} {
  return {
    heartbeatEnabled: heartbeat?.enabled ?? true,
    heartbeatIntervalMins: String(heartbeat?.intervalMins ?? DEFAULT_HEARTBEAT_INTERVAL_MINS),
    dreamEnabled: dream?.enabled ?? true,
    dreamIntervalHours: String(dream?.intervalHours ?? DEFAULT_DREAM_INTERVAL_HOURS),
    dreamMinEntries: String(dream?.minEntries ?? DEFAULT_DREAM_MIN_ENTRIES),
  };
}

export function buildChiefSettingsDraft(chief: ChiefConfig | undefined): ChiefSettingsDraft {
  const provider: ChiefProvider = chief?.provider || DEFAULT_CHIEF_PROVIDER;
  return {
    workspace: normalizeTrimmedString(chief?.workspace),
    provider,
    providerOptions: chief?.providerOptions ? JSON.stringify(chief.providerOptions) : "",
    model: normalizeTrimmedString(chief?.model),
    thinking: normalizeTrimmedString(chief?.thinkingOptionId),
    mode: normalizeTrimmedString(chief?.modeId, DEFAULT_CHIEF_MODE),
    ...resolveTelegramDraft(chief?.telegram),
    ...resolveSchedulerDraft(chief?.heartbeat, chief?.dream),
  };
}

const DRAFT_KEYS: readonly (keyof ChiefSettingsDraft)[] = [
  "workspace",
  "provider",
  "providerOptions",
  "model",
  "thinking",
  "mode",
  "telegramEnabled",
  "telegramToken",
  "telegramAllowFrom",
  "telegramGroupReplyAll",
  "telegramShowThinking",
  "telegramShowTools",
  "heartbeatEnabled",
  "heartbeatIntervalMins",
  "dreamEnabled",
  "dreamIntervalHours",
  "dreamMinEntries",
];

export function chiefSettingsDraftsEqual(a: ChiefSettingsDraft, b: ChiefSettingsDraft): boolean {
  return DRAFT_KEYS.every((key) => a[key] === b[key]);
}

function parsePositiveInt(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^[1-9]\d*$/.test(trimmed)) {
    return null;
  }
  const value = Number.parseInt(trimmed, 10);
  return Number.isSafeInteger(value) && value > 0 ? value : null;
}

export function validateChiefSettingsDraft(
  draft: ChiefSettingsDraft,
  t: TFunction,
): ChiefSettingsValidationResult {
  const hbInterval = parsePositiveInt(draft.heartbeatIntervalMins);
  const heartbeatError =
    hbInterval === null ? t("settings.host.chief.errors.invalidHeartbeatInterval") : null;

  const dreamHours = parsePositiveInt(draft.dreamIntervalHours);
  const dreamEntries = parsePositiveInt(draft.dreamMinEntries);
  let dreamError: string | null = null;
  if (dreamHours === null) {
    dreamError = t("settings.host.chief.errors.invalidDreamInterval");
  } else if (dreamEntries === null) {
    dreamError = t("settings.host.chief.errors.invalidDreamMinEntries");
  }

  let providerOptionsError: string | null = null;
  if (parseChiefProviderOptions(draft.providerOptions) === undefined) {
    providerOptionsError = t("settings.host.chief.errors.invalidProviderOptions");
  }

  return {
    heartbeatError,
    dreamError,
    providerOptionsError,
    hasErrors: Boolean(heartbeatError || dreamError || providerOptionsError),
  };
}

function parseChiefProviderOptions(
  raw: string,
): NonNullable<ChiefConfig["providerOptions"]> | null | undefined {
  if (!raw.trim()) return null;
  try {
    const parsed = ChiefProviderOptionsSchema.safeParse(JSON.parse(raw));
    return parsed.success ? parsed.data : undefined;
  } catch {
    return undefined;
  }
}

export function buildChiefConfigPatch(draft: ChiefSettingsDraft): ChiefConfigPatch | null {
  const hbInterval = parsePositiveInt(draft.heartbeatIntervalMins);
  const dreamHours = parsePositiveInt(draft.dreamIntervalHours);
  const dreamEntries = parsePositiveInt(draft.dreamMinEntries);
  if (hbInterval === null || dreamHours === null || dreamEntries === null) {
    return null;
  }

  const providerOptions = parseChiefProviderOptions(draft.providerOptions);
  if (providerOptions === undefined) return null;

  const allowFrom = draft.telegramAllowFrom
    .split(/[\s,]+/)
    .map((entry) => entry.trim())
    .filter(Boolean)
    .join(", ");

  return {
    workspace: draft.workspace.trim() || null,
    provider: draft.provider,
    providerOptions,
    model: draft.model.trim() || null,
    thinkingOptionId: draft.thinking.trim() || null,
    modeId: draft.mode.trim() || DEFAULT_CHIEF_MODE,
    telegram: {
      enabled: draft.telegramEnabled,
      token: draft.telegramToken.trim(),
      allowFrom,
      groupReplyAll: draft.telegramGroupReplyAll,
      showThinking: draft.telegramShowThinking,
      showTools: draft.telegramShowTools,
    },
    heartbeat: {
      enabled: draft.heartbeatEnabled,
      intervalMins: hbInterval,
    },
    dream: {
      enabled: draft.dreamEnabled,
      intervalHours: dreamHours,
      minEntries: dreamEntries,
    },
  };
}

function buildModelOptions(
  models: readonly AgentModelDefinition[],
  t: TFunction,
): SelectFieldOption<string>[] {
  const opts: SelectFieldOption<string>[] = [
    {
      id: AUTO_OPTION_VALUE,
      value: AUTO_OPTION_VALUE,
      label: t("settings.host.chief.model.defaultOption"),
      description: t("settings.host.chief.model.defaultHint"),
      testID: "chief-model-option-default",
    },
  ];
  for (const model of models) {
    opts.push({
      id: model.id,
      value: model.id,
      label: model.label || model.id,
      description: model.description ?? model.id,
      testID: `chief-model-option-${model.id}`,
    });
  }
  return opts;
}

function buildThinkingOptions(
  rawThinking: AgentModelDefinition["thinkingOptions"],
  t: TFunction,
): SelectFieldOption<string>[] {
  const opts: SelectFieldOption<string>[] = [
    {
      id: AUTO_OPTION_VALUE,
      value: AUTO_OPTION_VALUE,
      label: t("settings.host.chief.thinking.defaultOption"),
      description: t("settings.host.chief.thinking.defaultHint"),
      testID: "chief-thinking-option-default",
    },
  ];
  const seen = new Set<string>();
  for (const option of rawThinking ?? []) {
    seen.add(option.id);
    opts.push({
      id: option.id,
      value: option.id,
      label: option.label || option.id,
      ...(option.description ? { description: option.description } : {}),
      testID: `chief-thinking-option-${option.id}`,
    });
  }
  for (const fallbackId of FALLBACK_THINKING_IDS) {
    if (!seen.has(fallbackId)) {
      opts.push({
        id: fallbackId,
        value: fallbackId,
        label: fallbackId,
        testID: `chief-thinking-option-${fallbackId}`,
      });
    }
  }
  return opts;
}

function buildModeOptions(
  rawModes: ReadonlyArray<{ id: string; label?: string; description?: string }> | null | undefined,
): SelectFieldOption<string>[] {
  const seen = new Set<string>();
  const opts: SelectFieldOption<string>[] = [];
  for (const mode of rawModes ?? []) {
    seen.add(mode.id);
    opts.push({
      id: mode.id,
      value: mode.id,
      label: mode.label || mode.id,
      ...(mode.description ? { description: mode.description } : {}),
      testID: `chief-mode-option-${mode.id}`,
    });
  }
  if (!seen.has("yolo")) {
    opts.unshift({
      id: "yolo",
      value: "yolo",
      label: "YOLO",
      testID: "chief-mode-option-yolo",
    });
  }
  return opts;
}

function usePairingQrSvg(pairingLink: string, showQr: boolean): string | null {
  const [qrSvg, setQrSvg] = useState<string | null>(null);
  useEffect(() => {
    if (!pairingLink || !showQr) {
      setQrSvg(null);
      return;
    }
    let cancelled = false;
    void (async () => {
      try {
        const svg = await QRCode.toString(pairingLink, {
          type: "svg",
          errorCorrectionLevel: "M",
          margin: 0,
          color: { dark: "#000000", light: "#ffffff" },
        });
        if (!cancelled) {
          setQrSvg(svg);
        }
      } catch {
        if (!cancelled) {
          setQrSvg(null);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [pairingLink, showQr]);
  return qrSvg;
}

interface ChiefAgentCardProps {
  draft: ChiefSettingsDraft;
  customProviders: readonly string[];
  isSaving: boolean;
  modelOptions: SelectFieldOption<string>[];
  thinkingOptions: SelectFieldOption<string>[];
  modeOptions: SelectFieldOption<string>[];
  setDraft: Dispatch<SetStateAction<ChiefSettingsDraft>>;
  clearSaveError: () => void;
}

function ChiefAgentConfigCard({
  draft,
  customProviders,
  isSaving,
  modelOptions,
  thinkingOptions,
  modeOptions,
  setDraft,
  clearSaveError,
}: ChiefAgentCardProps): ReactElement {
  const { t } = useTranslation();

  const handleProviderChange = useCallback(
    (value: string) => {
      if (!value) return;
      clearSaveError();
      setDraft((current) => ({
        ...current,
        provider: value,
        model: "",
        thinking: "",
      }));
    },
    [clearSaveError, setDraft],
  );

  const handleWorkspaceChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearSaveError();
      setDraft((current) => ({ ...current, workspace: event.target.value }));
    },
    [clearSaveError, setDraft],
  );

  const handleProviderOptionsChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearSaveError();
      setDraft((current) => ({ ...current, providerOptions: event.target.value }));
    },
    [clearSaveError, setDraft],
  );

  const handleModelSelectChange = useCallback(
    (value: string) => {
      clearSaveError();
      setDraft((current) => ({
        ...current,
        model: value === AUTO_OPTION_VALUE ? "" : value,
      }));
    },
    [clearSaveError, setDraft],
  );

  const handleModelInputChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearSaveError();
      const value = event.target.value;
      setDraft((current) => ({ ...current, model: value }));
    },
    [clearSaveError, setDraft],
  );

  const handleThinkingChange = useCallback(
    (value: string) => {
      clearSaveError();
      setDraft((current) => ({
        ...current,
        thinking: value === AUTO_OPTION_VALUE ? "" : value,
      }));
    },
    [clearSaveError, setDraft],
  );

  const handleModeChange = useCallback(
    (value: string) => {
      clearSaveError();
      setDraft((current) => ({ ...current, mode: value }));
    },
    [clearSaveError, setDraft],
  );

  const modelSelectedDisplay = useMemo(
    () => ({
      label:
        modelOptions.find((opt) => opt.value === (draft.model || AUTO_OPTION_VALUE))?.label ??
        (draft.model || t("settings.host.chief.model.defaultOption")),
    }),
    [draft.model, modelOptions, t],
  );

  const thinkingSelectedDisplay = useMemo(
    () => ({
      label:
        thinkingOptions.find((opt) => opt.value === (draft.thinking || AUTO_OPTION_VALUE))?.label ??
        (draft.thinking || t("settings.host.chief.thinking.defaultOption")),
    }),
    [draft.thinking, t, thinkingOptions],
  );

  const modeSelectedDisplay = useMemo(
    () => ({
      label:
        modeOptions.find((opt) => opt.value === (draft.mode || DEFAULT_CHIEF_MODE))?.label ??
        (draft.mode || DEFAULT_CHIEF_MODE),
    }),
    [draft.mode, modeOptions],
  );

  return (
    <ItemGroup data-testid="chief-agent-config-card">
      <Item variant="outline">
        <div className="flex w-full flex-col gap-2">
          <ItemTitle>{t("settings.host.chief.workspace.label")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.workspace.hint")}</ItemDescription>
          <Input
            value={draft.workspace}
            onChange={handleWorkspaceChange}
            placeholder={t("settings.host.chief.workspace.placeholder")}
            disabled={isSaving}
            data-testid="chief-workspace-input"
          />
        </div>
      </Item>

      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.provider.label")}</ItemTitle>
          <ItemDescription>
            {CHIEF_PROVIDERS.includes(draft.provider)
              ? t(`settings.host.chief.provider.descriptions.${draft.provider}`)
              : t("settings.host.chief.provider.descriptions.custom")}
          </ItemDescription>
        </ItemContent>
        <Tabs
          value={draft.provider}
          onValueChange={handleProviderChange}
          data-testid="chief-provider-tabs"
        >
          <TabsList>
            {[...CHIEF_PROVIDERS, ...customProviders].map((provider) => (
              <TabsTrigger
                key={provider}
                value={provider}
                disabled={isSaving}
                data-testid={`chief-provider-${provider}`}
              >
                {CHIEF_PROVIDERS.includes(provider)
                  ? t(`settings.host.chief.provider.options.${provider}`)
                  : provider}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
      </Item>

      <Item variant="outline">
        <div className="flex w-full flex-col gap-3">
          <SelectField
            label={t("settings.host.chief.model.label")}
            value={draft.model || AUTO_OPTION_VALUE}
            selectedDisplay={modelSelectedDisplay}
            options={modelOptions}
            onChange={handleModelSelectChange}
            placeholder={t("settings.host.chief.model.defaultOption")}
            emptyText={t("settings.host.chief.model.empty")}
            disabled={isSaving}
            searchable={modelOptions.length > 6}
            title={t("settings.host.chief.model.label")}
            testID="chief-model-field"
            triggerTestID="chief-model-trigger"
          />
          <Input
            value={draft.model}
            onChange={handleModelInputChange}
            placeholder={t("settings.host.chief.model.customPlaceholder")}
            disabled={isSaving}
            aria-label={t("settings.host.chief.model.label")}
            data-testid="chief-model-input"
          />
        </div>
      </Item>

      <Item variant="outline">
        <div className="w-full">
          <SelectField
            label={t("settings.host.chief.thinking.label")}
            value={draft.thinking || AUTO_OPTION_VALUE}
            selectedDisplay={thinkingSelectedDisplay}
            options={thinkingOptions}
            onChange={handleThinkingChange}
            placeholder={t("settings.host.chief.thinking.defaultOption")}
            emptyText={t("settings.host.chief.thinking.empty")}
            disabled={isSaving}
            searchable={thinkingOptions.length > 6}
            title={t("settings.host.chief.thinking.label")}
            testID="chief-thinking-field"
            triggerTestID="chief-thinking-trigger"
          />
        </div>
      </Item>

      <Item variant="outline">
        <div className="w-full">
          <SelectField
            label={t("settings.host.chief.mode.label")}
            value={draft.mode || DEFAULT_CHIEF_MODE}
            selectedDisplay={modeSelectedDisplay}
            options={modeOptions}
            onChange={handleModeChange}
            placeholder={DEFAULT_CHIEF_MODE}
            emptyText={DEFAULT_CHIEF_MODE}
            disabled={isSaving}
            searchable={modeOptions.length > 6}
            title={t("settings.host.chief.mode.label")}
            testID="chief-mode-field"
            triggerTestID="chief-mode-trigger"
          />
        </div>
      </Item>

      <Item variant="outline">
        <div className="flex w-full flex-col gap-2">
          <ItemTitle>{t("settings.host.chief.providerOptions.label")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.providerOptions.hint")}</ItemDescription>
          <Input
            value={draft.providerOptions}
            onChange={handleProviderOptionsChange}
            placeholder='{"agent":"reviewer"}'
            disabled={isSaving}
            data-testid="chief-provider-options-input"
          />
        </div>
      </Item>
    </ItemGroup>
  );
}

interface ChiefTelegramCardProps {
  draft: ChiefSettingsDraft;
  isSaving: boolean;
  telegramConnected: boolean;
  telegramBotUsername: string;
  pairingLink: string;
  refreshChiefStatus: () => Promise<unknown>;
  setDraft: Dispatch<SetStateAction<ChiefSettingsDraft>>;
  clearSaveError: () => void;
}

function resolveTelegramStatusText(connected: boolean, botUsername: string, t: TFunction): string {
  if (!connected) {
    return t("settings.host.chief.telegram.disconnected");
  }
  return botUsername ? `@${botUsername}` : t("settings.host.chief.telegram.connected");
}

function ChiefTelegramCard({
  draft,
  isSaving,
  telegramConnected,
  telegramBotUsername,
  pairingLink,
  refreshChiefStatus,
  setDraft,
  clearSaveError,
}: ChiefTelegramCardProps): ReactElement {
  const { t } = useTranslation();
  const [showQr, setShowQr] = useState(false);
  const [copiedLink, setCopiedLink] = useState(false);
  const qrSvg = usePairingQrSvg(pairingLink, showQr);
  const qrHtml = useMemo(() => (qrSvg ? { __html: qrSvg } : undefined), [qrSvg]);

  const handleEnabledChange = useCallback(
    (checked: boolean) => {
      clearSaveError();
      setDraft((current) => ({ ...current, telegramEnabled: checked }));
    },
    [clearSaveError, setDraft],
  );

  const handleTokenChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearSaveError();
      const token = event.target.value;
      setDraft((current) => ({
        ...current,
        telegramToken: token,
        telegramEnabled: token.trim() ? true : current.telegramEnabled,
      }));
    },
    [clearSaveError, setDraft],
  );

  const handleAllowFromChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearSaveError();
      const value = event.target.value;
      setDraft((current) => ({ ...current, telegramAllowFrom: value }));
    },
    [clearSaveError, setDraft],
  );

  const handleGroupReplyAllChange = useCallback(
    (checked: boolean) => {
      clearSaveError();
      setDraft((current) => ({ ...current, telegramGroupReplyAll: checked }));
    },
    [clearSaveError, setDraft],
  );

  const handleShowThinkingChange = useCallback(
    (checked: boolean) => {
      clearSaveError();
      setDraft((current) => ({ ...current, telegramShowThinking: checked }));
    },
    [clearSaveError, setDraft],
  );

  const handleShowToolsChange = useCallback(
    (checked: boolean) => {
      clearSaveError();
      setDraft((current) => ({ ...current, telegramShowTools: checked }));
    },
    [clearSaveError, setDraft],
  );

  const handleCopyPairingLink = useCallback(() => {
    if (!pairingLink) {
      return;
    }
    void copyStringToClipboard(pairingLink);
    setCopiedLink(true);
    window.setTimeout(() => setCopiedLink(false), 2000);
  }, [pairingLink]);

  const handleToggleQr = useCallback(() => {
    setShowQr((prev) => !prev);
  }, []);

  const handleRefreshStatus = useCallback(() => {
    void refreshChiefStatus();
  }, [refreshChiefStatus]);

  return (
    <ItemGroup data-testid="chief-telegram-card">
      <Item variant="outline">
        <ItemContent>
          <div className="flex items-center gap-2">
            <ItemTitle>{t("settings.host.chief.telegram.enableTitle")}</ItemTitle>
            <Badge
              variant={telegramConnected ? "default" : "outline"}
              data-testid="chief-telegram-status-badge"
            >
              {resolveTelegramStatusText(telegramConnected, telegramBotUsername, t)}
            </Badge>
          </div>
          <ItemDescription>{t("settings.host.chief.telegram.enableHint")}</ItemDescription>
        </ItemContent>
        <Switch
          checked={draft.telegramEnabled}
          onCheckedChange={handleEnabledChange}
          disabled={isSaving}
          aria-label={t("settings.host.chief.telegram.enableTitle")}
          data-testid="chief-telegram-enabled-switch"
        />
      </Item>

      <Item variant="outline">
        <div className="flex w-full flex-col gap-2">
          <ItemTitle>{t("settings.host.chief.telegram.tokenLabel")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.telegram.tokenHint")}</ItemDescription>
          <Input
            type="password"
            value={draft.telegramToken}
            onChange={handleTokenChange}
            placeholder={t("settings.host.chief.telegram.tokenPlaceholder")}
            disabled={isSaving}
            aria-label={t("settings.host.chief.telegram.tokenLabel")}
            data-testid="chief-telegram-token-input"
          />
        </div>
      </Item>

      {pairingLink ? (
        <Item variant="outline" data-testid="chief-telegram-pairing-row">
          <div className="flex w-full flex-col gap-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <ItemTitle>{t("settings.host.chief.telegram.pairingTitle")}</ItemTitle>
                <ItemDescription>{t("settings.host.chief.telegram.pairingHint")}</ItemDescription>
              </div>
              <div className="flex items-center gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  type="button"
                  onClick={handleCopyPairingLink}
                  data-testid="chief-telegram-copy-link"
                >
                  {copiedLink ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
                  <span>
                    {copiedLink
                      ? t("settings.host.chief.telegram.copied")
                      : t("settings.host.chief.telegram.copyLink")}
                  </span>
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  type="button"
                  onClick={handleToggleQr}
                  data-testid="chief-telegram-toggle-qr"
                >
                  <QrCode className="size-3.5" />
                  <span>
                    {showQr
                      ? t("settings.host.chief.telegram.hideQr")
                      : t("settings.host.chief.telegram.showQr")}
                  </span>
                </Button>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  type="button"
                  onClick={handleRefreshStatus}
                  aria-label={t("chief.actions.refresh")}
                  data-testid="chief-telegram-refresh-status"
                >
                  <RefreshCw className="size-3.5" />
                </Button>
              </div>
            </div>
            <Input
              value={pairingLink}
              readOnly
              aria-label={t("settings.host.chief.telegram.pairingTitle")}
              data-testid="chief-telegram-pairing-link-input"
            />
            {showQr && qrHtml ? (
              <div
                className="flex aspect-square w-[220px] max-w-full items-center justify-center self-center rounded-xl border bg-white p-3 [&>svg]:size-full"
                data-testid="chief-telegram-qr-code"
                dangerouslySetInnerHTML={qrHtml}
              />
            ) : null}
          </div>
        </Item>
      ) : null}

      <Item variant="outline">
        <div className="flex w-full flex-col gap-2">
          <ItemTitle>{t("settings.host.chief.telegram.allowFromLabel")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.telegram.allowFromHint")}</ItemDescription>
          <Input
            value={draft.telegramAllowFrom}
            onChange={handleAllowFromChange}
            placeholder={t("settings.host.chief.telegram.allowFromPlaceholder")}
            disabled={isSaving}
            aria-label={t("settings.host.chief.telegram.allowFromLabel")}
            data-testid="chief-telegram-allow-from-input"
          />
        </div>
      </Item>

      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.telegram.groupReplyAllTitle")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.telegram.groupReplyAllHint")}</ItemDescription>
        </ItemContent>
        <Switch
          checked={draft.telegramGroupReplyAll}
          onCheckedChange={handleGroupReplyAllChange}
          disabled={isSaving}
          aria-label={t("settings.host.chief.telegram.groupReplyAllTitle")}
          data-testid="chief-telegram-group-reply-all-switch"
        />
      </Item>

      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.telegram.showThinkingTitle")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.telegram.showThinkingHint")}</ItemDescription>
        </ItemContent>
        <Switch
          checked={draft.telegramShowThinking}
          onCheckedChange={handleShowThinkingChange}
          disabled={isSaving}
          aria-label={t("settings.host.chief.telegram.showThinkingTitle")}
          data-testid="chief-telegram-show-thinking-switch"
        />
      </Item>

      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.telegram.showToolsTitle")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.telegram.showToolsHint")}</ItemDescription>
        </ItemContent>
        <Switch
          checked={draft.telegramShowTools}
          onCheckedChange={handleShowToolsChange}
          disabled={isSaving}
          aria-label={t("settings.host.chief.telegram.showToolsTitle")}
          data-testid="chief-telegram-show-tools-switch"
        />
      </Item>
    </ItemGroup>
  );
}

interface ChiefSchedulersCardProps {
  draft: ChiefSettingsDraft;
  isSaving: boolean;
  validation: ChiefSettingsValidationResult;
  setDraft: Dispatch<SetStateAction<ChiefSettingsDraft>>;
  clearSaveError: () => void;
}

function ChiefSchedulersCard({
  draft,
  isSaving,
  validation,
  setDraft,
  clearSaveError,
}: ChiefSchedulersCardProps): ReactElement {
  const { t } = useTranslation();

  const handleHeartbeatEnabledChange = useCallback(
    (checked: boolean) => {
      clearSaveError();
      setDraft((current) => ({ ...current, heartbeatEnabled: checked }));
    },
    [clearSaveError, setDraft],
  );

  const handleHeartbeatIntervalChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearSaveError();
      const value = event.target.value;
      setDraft((current) => ({ ...current, heartbeatIntervalMins: value }));
    },
    [clearSaveError, setDraft],
  );

  const handleDreamEnabledChange = useCallback(
    (checked: boolean) => {
      clearSaveError();
      setDraft((current) => ({ ...current, dreamEnabled: checked }));
    },
    [clearSaveError, setDraft],
  );

  const handleDreamIntervalChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearSaveError();
      const value = event.target.value;
      setDraft((current) => ({ ...current, dreamIntervalHours: value }));
    },
    [clearSaveError, setDraft],
  );

  const handleDreamMinEntriesChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearSaveError();
      const value = event.target.value;
      setDraft((current) => ({ ...current, dreamMinEntries: value }));
    },
    [clearSaveError, setDraft],
  );

  return (
    <ItemGroup data-testid="chief-schedulers-card">
      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.heartbeat.enableTitle")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.heartbeat.enableHint")}</ItemDescription>
        </ItemContent>
        <Switch
          checked={draft.heartbeatEnabled}
          onCheckedChange={handleHeartbeatEnabledChange}
          disabled={isSaving}
          aria-label={t("settings.host.chief.heartbeat.enableTitle")}
          data-testid="chief-heartbeat-enabled-switch"
        />
      </Item>

      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.heartbeat.intervalTitle")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.heartbeat.intervalHint")}</ItemDescription>
          {validation.heartbeatError ? (
            <ItemDescription
              className="text-destructive"
              data-testid="chief-heartbeat-interval-error"
            >
              {validation.heartbeatError}
            </ItemDescription>
          ) : null}
        </ItemContent>
        <Input
          type="number"
          min={1}
          step={1}
          value={draft.heartbeatIntervalMins}
          onChange={handleHeartbeatIntervalChange}
          disabled={isSaving}
          className="w-28 text-right tabular-nums"
          aria-label={t("settings.host.chief.heartbeat.intervalTitle")}
          data-testid="chief-heartbeat-interval-input"
        />
      </Item>

      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.dream.enableTitle")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.dream.enableHint")}</ItemDescription>
        </ItemContent>
        <Switch
          checked={draft.dreamEnabled}
          onCheckedChange={handleDreamEnabledChange}
          disabled={isSaving}
          aria-label={t("settings.host.chief.dream.enableTitle")}
          data-testid="chief-dream-enabled-switch"
        />
      </Item>

      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.dream.intervalTitle")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.dream.intervalHint")}</ItemDescription>
        </ItemContent>
        <Input
          type="number"
          min={1}
          step={1}
          value={draft.dreamIntervalHours}
          onChange={handleDreamIntervalChange}
          disabled={isSaving}
          className="w-28 text-right tabular-nums"
          aria-label={t("settings.host.chief.dream.intervalTitle")}
          data-testid="chief-dream-interval-input"
        />
      </Item>

      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.chief.dream.minEntriesTitle")}</ItemTitle>
          <ItemDescription>{t("settings.host.chief.dream.minEntriesHint")}</ItemDescription>
          {validation.dreamError ? (
            <ItemDescription className="text-destructive" data-testid="chief-dream-error">
              {validation.dreamError}
            </ItemDescription>
          ) : null}
        </ItemContent>
        <Input
          type="number"
          min={1}
          step={1}
          value={draft.dreamMinEntries}
          onChange={handleDreamMinEntriesChange}
          disabled={isSaving}
          className="w-28 text-right tabular-nums"
          aria-label={t("settings.host.chief.dream.minEntriesTitle")}
          data-testid="chief-dream-min-entries-input"
        />
      </Item>
    </ItemGroup>
  );
}

function useChiefCatalogOptions(
  entries: ReturnType<typeof useProvidersSnapshot>["entries"],
  provider: ChiefProvider,
  selectedModelId: string,
  t: TFunction,
): {
  modelOptions: SelectFieldOption<string>[];
  thinkingOptions: SelectFieldOption<string>[];
  modeOptions: SelectFieldOption<string>[];
} {
  return useMemo(() => {
    const providerEntry = entries?.find((entry) => entry.provider === provider) ?? null;
    const models = filterSelectableModels(providerEntry?.models ?? null) ?? [];
    const effectiveModel = selectedModelId
      ? (models.find((m: AgentModelDefinition) => m.id === selectedModelId) ?? null)
      : (models.find((m: AgentModelDefinition) => m.isDefault) ?? models[0] ?? null);
    return {
      modelOptions: buildModelOptions(models, t),
      thinkingOptions: buildThinkingOptions(effectiveModel?.thinkingOptions, t),
      modeOptions: buildModeOptions(providerEntry?.modes),
    };
  }, [entries, provider, selectedModelId, t]);
}

export function ChiefRoutingSection({ serverId }: { serverId: string }): ReactElement {
  const { t } = useTranslation();
  const { config, isLoading: isConfigLoading, patchConfig } = useDaemonConfig(serverId);
  const providersSnapshot = useProvidersSnapshot(serverId);
  const { status: chiefStatus, refresh: refreshChiefStatus } = useChiefStatus({
    serverId,
    enabled: true,
  });

  const persistedDraft = useMemo(() => buildChiefSettingsDraft(config?.chief), [config?.chief]);
  const [draft, setDraft] = useState<ChiefSettingsDraft>(persistedDraft);
  const [isSaving, setIsSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  useEffect(() => {
    setDraft(persistedDraft);
    setSaveError(null);
  }, [persistedDraft]);

  const clearSaveError = useCallback(() => {
    setSaveError(null);
  }, []);

  const { modelOptions, thinkingOptions, modeOptions } = useChiefCatalogOptions(
    providersSnapshot.entries,
    draft.provider,
    draft.model,
    t,
  );
  const customProviders = useMemo(
    () =>
      providersSnapshot.entries
        ?.map((entry) => String(entry.provider))
        .filter((provider) => !CHIEF_PROVIDERS.includes(provider)) ?? [],
    [providersSnapshot.entries],
  );

  const validation = useMemo(() => validateChiefSettingsDraft(draft, t), [draft, t]);
  const isDirty = useMemo(
    () => !chiefSettingsDraftsEqual(draft, persistedDraft),
    [draft, persistedDraft],
  );

  const handleReset = useCallback(() => {
    if (isSaving) {
      return;
    }
    setDraft(persistedDraft);
    setSaveError(null);
  }, [isSaving, persistedDraft]);

  const handleSave = useCallback(async () => {
    if (isSaving || validation.hasErrors) {
      return;
    }
    const chiefPatch = buildChiefConfigPatch(draft);
    if (!chiefPatch) {
      return;
    }
    setIsSaving(true);
    setSaveError(null);
    try {
      await patchConfig({ chief: chiefPatch });
      await refreshChiefStatus();
    } catch (error) {
      setSaveError(toErrorMessage(error));
    } finally {
      setIsSaving(false);
    }
  }, [draft, isSaving, patchConfig, refreshChiefStatus, validation.hasErrors]);

  const handleSaveClick = useCallback(() => {
    void handleSave();
  }, [handleSave]);

  if (isConfigLoading && !config) {
    return (
      <SettingsSection
        title={t("settings.host.chief.sectionTitle")}
        info={t("settings.host.chief.sectionHint")}
        testID="chief-routing-section"
      >
        <div
          className="flex min-h-[120px] items-center justify-center text-muted-foreground"
          data-testid="chief-routing-loading"
        >
          <Spinner className="size-6" />
        </div>
      </SettingsSection>
    );
  }

  return (
    <SettingsSection
      title={t("settings.host.chief.sectionTitle")}
      info={t("settings.host.chief.sectionHint")}
      testID="chief-routing-section"
    >
      <ChiefAgentConfigCard
        draft={draft}
        customProviders={customProviders}
        isSaving={isSaving}
        modelOptions={modelOptions}
        thinkingOptions={thinkingOptions}
        modeOptions={modeOptions}
        setDraft={setDraft}
        clearSaveError={clearSaveError}
      />

      <ChiefTelegramCard
        draft={draft}
        isSaving={isSaving}
        telegramConnected={Boolean(chiefStatus?.telegram?.connected)}
        telegramBotUsername={chiefStatus?.telegram?.botUsername?.trim() || ""}
        pairingLink={chiefStatus?.telegram?.pairingUrl?.trim() || ""}
        refreshChiefStatus={refreshChiefStatus}
        setDraft={setDraft}
        clearSaveError={clearSaveError}
      />

      <ChiefSchedulersCard
        draft={draft}
        isSaving={isSaving}
        validation={validation}
        setDraft={setDraft}
        clearSaveError={clearSaveError}
      />

      {saveError ? (
        <Alert variant="destructive" data-testid="chief-routing-save-error">
          <CircleAlert />
          <AlertTitle>{t("settings.host.chief.errors.saveTitle")}</AlertTitle>
          <AlertDescription>{saveError}</AlertDescription>
        </Alert>
      ) : null}

      <div className="flex items-center justify-end gap-2">
        <Button
          variant="outline"
          size="sm"
          type="button"
          disabled={!isDirty || isSaving}
          onClick={handleReset}
          data-testid="chief-routing-reset"
        >
          {t("settings.host.chief.actions.reset")}
        </Button>
        <Button
          size="sm"
          type="button"
          disabled={!isDirty || isSaving || validation.hasErrors}
          onClick={handleSaveClick}
          data-testid="chief-routing-save"
        >
          {isSaving ? <Spinner data-icon="inline-start" /> : null}
          {isSaving
            ? t("settings.host.chief.actions.saving")
            : t("settings.host.chief.actions.save")}
        </Button>
      </div>
    </SettingsSection>
  );
}
