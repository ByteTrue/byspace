import { useCallback, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import type { McpServerStatus } from "@/protocol/messages";
import type { TunnelProviderInfo } from "@/protocol/tunnels";
import { SettingsCard, SettingsRow, SettingsSection, SettingsSwitch } from "@/components/settings";
import { useFetchQuery } from "@/data/query";
import { Alert, AlertDescription } from "@/ui/alert";
import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { TunnelProviderMenuItems, type TunnelProvidersLoad } from "@/tunnels/provider-picker";
import { mcpMutationOptions } from "./host";
import type { McpServerConfigPatch, McpServerModel } from "./model";
import { McpMenuButton, type McpMenuItem } from "./menu-button";
import { useCopy } from "./parts";
import { customMcpUrl, hostMcpUrls, mcpUrlKind, tunnelView, type TunnelView } from "./presentation";

const noop = (): void => undefined;

function serverBadge(enabled: boolean, t: TFunction): { label: string; className: string } {
  if (enabled)
    return { label: t("mcpServer.server.statusListening"), className: "text-status-success" };
  return { label: t("mcpServer.server.statusStopped"), className: "text-muted-foreground" };
}

export function ServerSection({
  model,
  status,
  readOnly = false,
}: {
  readOnly?: boolean;
  model: McpServerModel;
  status: McpServerStatus;
}) {
  const { t } = useTranslation();
  const configure = useMutation({
    ...mcpMutationOptions,
    mutationFn: (patch: McpServerConfigPatch) => model.configure(patch),
  });
  const { mutate } = configure;
  const setEnabled = useCallback((enabled: boolean) => mutate({ enabled }), [mutate]);
  const enabled =
    configure.isPending && configure.variables?.enabled !== undefined
      ? configure.variables.enabled
      : status.enabled;
  const badge = serverBadge(status.enabled, t);
  const badgeClassName = useMemo(() => `text-xs ${badge.className}`, [badge.className]);
  const statusBadge = useMemo(
    () => (
      <Badge variant="secondary" className={badgeClassName} data-testid="mcp-server-status">
        {badge.label}
      </Badge>
    ),
    [badge.label, badgeClassName],
  );
  return (
    <SettingsSection title={t("mcpServer.server.section")}>
      <SettingsCard>
        <SettingsSwitch
          label={t("mcpServer.server.enable")}
          labelAccessory={statusBadge}
          hint={t("mcpServer.server.enableHint")}
          value={enabled}
          onValueChange={configure.isPending ? noop : setEnabled}
          disabled={readOnly || configure.isPending}
          error={
            configure.error
              ? t("mcpServer.server.saveFailed", { message: configure.error.message })
              : undefined
          }
          testID="mcp-server-enabled"
        />
      </SettingsCard>
    </SettingsSection>
  );
}

export function UrlsSection({
  serverId,
  model,
  status,
}: {
  serverId: string;
  model: McpServerModel;
  status: McpServerStatus;
}) {
  const { t } = useTranslation();
  const [editingCustomUrl, setEditingCustomUrl] = useState(false);
  const openCustomUrl = useCallback(() => setEditingCustomUrl(true), []);
  const closeCustomUrl = useCallback(() => setEditingCustomUrl(false), []);
  const hostUrls = useMemo(() => hostMcpUrls(status), [status]);
  return (
    <SettingsSection title={t("mcpServer.urls.section")}>
      <SettingsCard testID="mcp-server-urls">
        {hostUrls.length === 0 ? (
          <SettingsRow label="" hint={t("mcpServer.urls.none")} />
        ) : (
          hostUrls.map((url) => <HostUrlRow key={url} status={status} url={url} />)
        )}
        <TunnelRow serverId={serverId} model={model} status={status} />
        <CustomUrlRow model={model} status={status} onEdit={openCustomUrl} />
      </SettingsCard>
      <CustomUrlSheet
        model={model}
        status={status}
        visible={editingCustomUrl}
        onClose={closeCustomUrl}
      />
    </SettingsSection>
  );
}

function HostUrlRow({ status, url }: { status: McpServerStatus; url: string }) {
  const { t } = useTranslation();
  const copy = useCopy();
  const onCopy = useCallback(() => copy(url), [copy, url]);
  const hint = t(
    mcpUrlKind(status, url) === "local" ? "mcpServer.urls.local" : "mcpServer.urls.network",
  );
  const copyLabel = useMemo(
    () => (
      <span className="rounded-md border border-input px-2.5 py-1 text-xs font-medium">
        {t("common.actions.copy")}
      </span>
    ),
    [t],
  );
  return (
    <SettingsRow
      label={url}
      hint={hint}
      onPress={onCopy}
      testID="mcp-server-url"
      right={copyLabel}
    />
  );
}

function useTunnelProviders(serverId: string, model: McpServerModel) {
  const providers = useFetchQuery({
    queryKey: ["mcp-server-tunnel-providers", serverId],
    queryFn: () => model.listTunnelProviders(),
    staleTimeMs: 30_000,
    dataShape: "list",
  });
  const load = useMemo<TunnelProvidersLoad>(() => {
    if (providers.isError) return { status: "error", message: providers.error?.message ?? null };
    if (!providers.data) return { status: "loading" };
    return { status: "ready", providers: providers.data };
  }, [providers.data, providers.error, providers.isError]);
  const { refetch } = providers;
  const retry = useCallback(() => {
    void refetch();
  }, [refetch]);
  return { load, retry, list: providers.data };
}

function providerLabel(
  providers: readonly TunnelProviderInfo[] | undefined,
  providerId: string,
): string {
  return providers?.find((provider) => provider.id === providerId)?.label ?? providerId;
}

interface TunnelRowContent {
  label: string;
  hint: string;
  error?: string;
}

function tunnelRowContent(view: TunnelView, provider: string, t: TFunction): TunnelRowContent {
  const label = t("mcpServer.urls.tunnel");
  switch (view.kind) {
    case "none":
      return {
        label,
        hint: t(
          view.requiresAuth ? "mcpServer.urls.tunnelRequiresAuth" : "mcpServer.urls.tunnelHint",
        ),
      };
    case "waiting":
      return { label, hint: t("mcpServer.urls.tunnelOpensWhenOn", { provider }) };
    case "connecting":
      return {
        label: view.url ?? label,
        hint: t(
          view.reconnecting
            ? "mcpServer.urls.tunnelReconnecting"
            : "mcpServer.urls.tunnelConnecting",
        ),
      };
    case "ready":
      return {
        label: view.url,
        hint: view.ephemeral ? t("mcpServer.urls.tunnelEphemeral", { provider }) : provider,
      };
    case "failed":
      return {
        label,
        hint: t("mcpServer.urls.tunnelFailed"),
        error: view.error ?? undefined,
      };
  }
}

function TunnelRow({
  serverId,
  model,
  status,
}: {
  serverId: string;
  model: McpServerModel;
  status: McpServerStatus;
}) {
  const { t } = useTranslation();
  const copy = useCopy();
  const [providerMenuOpen, setProviderMenuOpen] = useState(false);
  const providers = useTunnelProviders(serverId, model);
  const choose = useMutation({
    ...mcpMutationOptions,
    mutationFn: (tunnelProviderId: string | null) => model.configure({ tunnelProviderId }),
  });
  const { mutate } = choose;
  const stop = useCallback(() => mutate(null), [mutate]);
  const saved = useMemo(() => tunnelView(status), [status]);
  const requiresAuth = saved.kind === "none" && saved.requiresAuth;
  const toggleProviderMenu = useCallback(() => {
    if (!requiresAuth) setProviderMenuOpen((current) => !current);
  }, [requiresAuth]);
  const closeProviderMenu = useCallback(() => setProviderMenuOpen(false), []);
  const chooseProviderAndClose = useCallback(
    (providerId: string) => {
      closeProviderMenu();
      mutate(providerId);
    },
    [closeProviderMenu, mutate],
  );
  const openingProviderId = choose.isPending ? (choose.variables ?? null) : null;
  let view = saved;
  if (openingProviderId && (saved.kind === "none" || saved.kind === "failed")) {
    view = { kind: "connecting", providerId: openingProviderId, url: null, reconnecting: false };
  }
  const failedProviderId = view.kind === "failed" ? view.providerId : null;
  const readyUrl = view.kind === "ready" ? view.url : null;
  const retry = useCallback(() => {
    if (failedProviderId) mutate(failedProviderId);
  }, [failedProviderId, mutate]);
  const copyUrl = useCallback(() => {
    if (readyUrl) copy(readyUrl);
  }, [copy, readyUrl]);
  const content = tunnelRowContent(
    view,
    view.kind === "none" ? "" : providerLabel(providers.list, view.providerId),
    t,
  );
  const error = choose.error
    ? t("mcpServer.server.saveFailed", { message: choose.error.message })
    : content.error;
  const stopItems = useMemo<McpMenuItem[]>(
    () => [
      { testID: "mcp-server-tunnel-stop", label: t("mcpServer.urls.tunnelStop"), onSelect: stop },
    ],
    [stop, t],
  );
  const tunnelTrigger = useMemo(
    () => (
      <div className="relative inline-block">
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={requiresAuth}
          aria-disabled={requiresAuth ? true : undefined}
          aria-haspopup="menu"
          aria-expanded={providerMenuOpen}
          onClick={toggleProviderMenu}
          data-testid="mcp-server-tunnel-add"
        >
          {t("mcpServer.urls.tunnelAdd")}
        </Button>
        {providerMenuOpen ? (
          <div
            role="menu"
            className="absolute right-0 top-full z-50 mt-1 w-72 rounded-lg bg-popover p-1 text-popover-foreground shadow-md ring-1 ring-foreground/10"
          >
            <TunnelProviderMenuItems
              load={providers.load}
              onRetry={providers.retry}
              onSelect={chooseProviderAndClose}
              testID="mcp-server-tunnel"
            />
          </div>
        ) : null}
      </div>
    ),
    [
      chooseProviderAndClose,
      providerMenuOpen,
      providers.load,
      providers.retry,
      requiresAuth,
      t,
      toggleProviderMenu,
    ],
  );
  let trailing = tunnelTrigger;
  if (view.kind !== "none") {
    trailing = (
      <div className="flex items-center gap-2">
        {view.kind === "ready" ? (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={copyUrl}
            data-testid="mcp-server-tunnel-copy"
          >
            {t("common.actions.copy")}
          </Button>
        ) : null}
        {view.kind === "failed" ? (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={retry}
            disabled={choose.isPending}
            data-testid="mcp-server-tunnel-retry"
          >
            {t("common.actions.retry")}
          </Button>
        ) : null}
        <McpMenuButton
          triggerTestID="mcp-server-tunnel-menu"
          label={t("mcpServer.urls.tunnelActions")}
          disabled={choose.isPending}
          items={stopItems}
        />
      </div>
    );
  }
  return (
    <SettingsRow
      label={content.label}
      hint={content.hint}
      error={error}
      errorTestID="mcp-server-tunnel-error"
      testID="mcp-server-tunnel"
      right={trailing}
    />
  );
}

function CustomUrlRow({
  model,
  status,
  onEdit,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  onEdit(): void;
}) {
  const { t } = useTranslation();
  const copy = useCopy();
  const remove = useMutation({
    ...mcpMutationOptions,
    mutationFn: () => model.configure({ publicUrl: null }),
  });
  const { mutate } = remove;
  const removeUrl = useCallback(() => mutate(), [mutate]);
  const mcpUrl = useMemo(() => customMcpUrl(status), [status]);
  const copyUrl = useCallback(() => {
    if (mcpUrl) copy(mcpUrl);
  }, [copy, mcpUrl]);
  const items = useMemo<McpMenuItem[]>(
    () => [
      {
        testID: "mcp-server-public-url-edit",
        label: t("mcpServer.urls.customUrlEdit"),
        onSelect: onEdit,
      },
      {
        testID: "mcp-server-public-url-remove",
        label: t("mcpServer.urls.customUrlRemove"),
        onSelect: removeUrl,
      },
    ],
    [onEdit, removeUrl, t],
  );
  const actions = useMemo(
    () => (
      <div className="flex items-center gap-2">
        {mcpUrl ? (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={copyUrl}
            data-testid="mcp-server-public-url-copy"
          >
            {t("common.actions.copy")}
          </Button>
        ) : null}
        <McpMenuButton
          triggerTestID="mcp-server-public-url-menu"
          label={t("mcpServer.urls.customUrlActions")}
          disabled={remove.isPending}
          items={items}
        />
      </div>
    ),
    [copyUrl, items, mcpUrl, remove.isPending, t],
  );
  if (!status.publicUrl) {
    return (
      <SettingsRow
        label={t("mcpServer.urls.customUrlAdd")}
        onPress={onEdit}
        testID="mcp-server-public-url-add"
      />
    );
  }
  return (
    <SettingsRow
      label={mcpUrl ?? status.publicUrl}
      hint={t("mcpServer.urls.customUrl")}
      error={
        remove.error
          ? t("mcpServer.server.saveFailed", { message: remove.error.message })
          : undefined
      }
      testID="mcp-server-public-url"
      right={actions}
    />
  );
}

function CustomUrlSheet({
  model,
  status,
  visible,
  onClose,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  visible: boolean;
  onClose(): void;
}) {
  const { t } = useTranslation();
  const header = useMemo<SheetHeader>(() => ({ title: t("mcpServer.urls.customUrl") }), [t]);
  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={onClose}
      desktopMaxWidth={440}
      testID="mcp-server-public-url-sheet"
    >
      {visible ? <CustomUrlForm model={model} status={status} onDone={onClose} /> : null}
    </AdaptiveModalSheet>
  );
}

function CustomUrlForm({
  model,
  status,
  onDone,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  onDone(): void;
}) {
  const { t } = useTranslation();
  const [url, setUrl] = useState(status.publicUrl ?? "");
  const save = useMutation({
    ...mcpMutationOptions,
    mutationFn: (publicUrl: string | null) => model.configure({ publicUrl }),
    onSuccess: onDone,
  });
  const { mutate } = save;
  const submit = useCallback(() => mutate(url.trim() || null), [mutate, url]);
  const handleChange = useCallback((event: React.ChangeEvent<HTMLInputElement>) => {
    setUrl(event.target.value);
  }, []);
  return (
    <div className="flex flex-col gap-4">
      <label className="flex flex-col gap-1.5">
        <span className="text-sm font-medium">{t("mcpServer.urls.customUrl")}</span>
        <span className="text-xs text-muted-foreground">{t("mcpServer.urls.customUrlHint")}</span>
        <Input
          value={url}
          onChange={handleChange}
          placeholder={t("mcpServer.urls.customUrlPlaceholder")}
          aria-label={t("mcpServer.urls.customUrl")}
          data-testid="mcp-server-public-url-input"
        />
      </label>
      {save.error ? (
        <Alert variant="destructive">
          <AlertDescription>
            {t("mcpServer.server.saveFailed", { message: save.error.message })}
          </AlertDescription>
        </Alert>
      ) : null}
      <Button
        type="button"
        variant="default"
        onClick={submit}
        disabled={save.isPending}
        data-testid="mcp-server-public-url-save"
      >
        {t("common.actions.save")}
      </Button>
    </div>
  );
}
