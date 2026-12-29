import { useLayoutEffect, useRef, useCallback, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import {
  MCP_SERVER_PERMISSION_PRESETS,
  MCP_SERVER_PERMISSION_PRESET_ORDER,
  type McpServerApproval,
  type McpServerConfigureAuthPatch,
  type McpServerCredential,
  type McpServerStatus,
} from "@/protocol/messages";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { Switch } from "@/ui/switch";
import { formatTimeAgo } from "@/lib/time";
import { confirmDialog, getPendingConfirmDialog } from "@/utils/confirm-dialog";
import { ApprovalCodeSheet, TokenSheet } from "./grant-sheets";
import { mcpMutationOptions } from "./host";
import type { McpServerAccess, McpServerAccessLoad, McpServerModel } from "./model";
import {
  credentialAccess,
  defaultAccessSelection,
  type DefaultAccessSelection,
} from "./presentation";
import { ActionRow } from "./parts";
import { McpMenuButton, type McpMenuItem } from "./menu-button";

const noop = (): void => undefined;

function defaultAccessHint(
  selection: DefaultAccessSelection,
  status: McpServerStatus,
  t: TFunction,
): string {
  if (selection === "none") return t("mcpServer.auth.defaultAccessNoneHint");
  if (selection === "custom") return status.auth.defaultPermissions.join(", ");
  return t(`mcpServer.presets.${selection}Hint`);
}

type Grant = "token" | "code";

function isOpen(status: McpServerStatus): boolean {
  return !status.auth.bearerTokens && status.auth.oauth !== true;
}

export function AccessSection({
  model,
  status,
  access,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  access: McpServerAccessLoad;
}) {
  const { t } = useTranslation();
  const [creating, setCreating] = useState<Grant | null>(null);
  const createToken = useCallback(() => setCreating("token"), []);
  const createCode = useCallback(() => setCreating("code"), []);
  const stopCreating = useCallback(() => setCreating(null), []);

  if (access.kind === "forbidden") return null;
  if (access.kind === "loading") return <AccessLoadingCard />;
  if (access.kind === "error")
    return (
      <Alert variant="destructive">
        <AlertDescription>
          {t("mcpServer.access.loadFailed", { message: access.message })}
        </AlertDescription>
      </Alert>
    );

  return (
    <>
      <SettingsSection title={t("mcpServer.auth.section")}>
        <AuthCard model={model} status={status} onCreateCode={createCode} />
        {isOpen(status) ? <UnauthenticatedAccess model={model} status={status} /> : null}
        <AccessGrants
          model={model}
          status={status}
          access={access.value}
          onCreateToken={createToken}
        />
      </SettingsSection>
      <TokenSheet model={model} visible={creating === "token"} onClose={stopCreating} />
      <ApprovalCodeSheet model={model} visible={creating === "code"} onClose={stopCreating} />
    </>
  );
}

interface AuthSwitches {
  bearerEnabled: boolean;
  signInEnabled: boolean;
  bearerLocked: boolean;
  signInLocked: boolean;
}

function authSwitches(
  status: McpServerStatus,
  pending: McpServerConfigureAuthPatch | undefined,
): AuthSwitches {
  const bearerEnabled = pending?.bearerTokens ?? status.auth.bearerTokens;
  const signInEnabled = pending?.oauth ?? status.auth.oauth === true;
  const lastWayIn = status.tunnel !== null && bearerEnabled !== signInEnabled;
  return {
    bearerEnabled,
    signInEnabled,
    bearerLocked: lastWayIn && bearerEnabled,
    signInLocked: lastWayIn && signInEnabled,
  };
}

function AuthSwitchRow({
  label,
  hint,
  value,
  onValueChange,
  disabled,
  error,
  testID,
  menu,
}: {
  label: string;
  hint: string;
  value: boolean;
  onValueChange(value: boolean): void;
  disabled: boolean;
  error?: string;
  testID: string;
  menu?: React.ReactNode;
}) {
  const handleChange = useCallback(
    (next: boolean) => {
      if (!disabled) onValueChange(next);
    },
    [disabled, onValueChange],
  );
  return (
    <SettingsRow label={label} hint={hint} error={error} testID={testID} disabled={disabled}>
      <div className="flex items-center gap-2">
        {menu}
        <Switch
          checked={value}
          onCheckedChange={handleChange}
          disabled={disabled}
          aria-label={label}
        />
      </div>
    </SettingsRow>
  );
}

function AuthCard({
  model,
  status,
  onCreateCode,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  onCreateCode(): void;
}) {
  const { t } = useTranslation();
  const configureAuth = useMutation({
    ...mcpMutationOptions,
    mutationFn: (auth: McpServerConfigureAuthPatch) => model.configure({ auth }),
  });
  const { mutate: mutateAuth } = configureAuth;
  const setBearerTokens = useCallback(
    (bearerTokens: boolean) => mutateAuth({ bearerTokens }),
    [mutateAuth],
  );
  const setSignIn = useCallback((oauth: boolean) => mutateAuth({ oauth }), [mutateAuth]);
  const { bearerEnabled, signInEnabled, bearerLocked, signInLocked } = authSwitches(
    status,
    configureAuth.isPending ? configureAuth.variables : undefined,
  );
  const error = configureAuth.error
    ? t("mcpServer.server.saveFailed", { message: configureAuth.error.message })
    : undefined;
  const changedSignIn = configureAuth.variables?.oauth !== undefined;
  const oauthItems = useMemo<McpMenuItem[]>(
    () => [
      {
        testID: "mcp-server-create-code",
        label: t("mcpServer.access.createCode"),
        description: t("mcpServer.access.createCodeHint"),
        onSelect: onCreateCode,
      },
    ],
    [onCreateCode, t],
  );
  const oauthMenu = useMemo(
    () =>
      status.auth.oauth === true ? (
        <McpMenuButton
          triggerTestID="mcp-server-oauth-menu"
          label={t("mcpServer.auth.oauthActions")}
          disabled={configureAuth.isPending}
          items={oauthItems}
        />
      ) : null,
    [configureAuth.isPending, oauthItems, status.auth.oauth, t],
  );
  return (
    <SettingsCard>
      <AuthSwitchRow
        label={t("mcpServer.auth.bearerTokens")}
        hint={
          bearerLocked ? t("mcpServer.auth.lastWayInHint") : t("mcpServer.auth.bearerTokensHint")
        }
        value={bearerEnabled}
        onValueChange={configureAuth.isPending ? noop : setBearerTokens}
        disabled={configureAuth.isPending || bearerLocked}
        error={changedSignIn ? undefined : error}
        testID="mcp-server-auth-bearer"
      />
      <AuthSwitchRow
        label={t("mcpServer.auth.oauth")}
        hint={signInLocked ? t("mcpServer.auth.lastWayInHint") : t("mcpServer.auth.oauthHint")}
        value={signInEnabled}
        onValueChange={configureAuth.isPending ? noop : setSignIn}
        disabled={configureAuth.isPending || signInLocked}
        error={changedSignIn ? error : undefined}
        testID="mcp-server-auth-sign-in"
        menu={oauthMenu}
      />
    </SettingsCard>
  );
}

function UnauthenticatedAccess({
  model,
  status,
}: {
  model: McpServerModel;
  status: McpServerStatus;
}) {
  const { t } = useTranslation();
  return (
    <>
      <Alert data-testid="mcp-server-no-auth-warning">
        <div className="flex flex-col gap-1">
          <span className="font-medium">{t("mcpServer.auth.noAuthTitle")}</span>
          <AlertDescription>{t("mcpServer.auth.noAuthDescription")}</AlertDescription>
        </div>
      </Alert>
      <SettingsCard>
        <DefaultAccessRow model={model} status={status} />
      </SettingsCard>
    </>
  );
}

function AccessGrants({
  model,
  status,
  access,
  onCreateToken,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  access: McpServerAccess;
  onCreateToken(): void;
}) {
  const { t } = useTranslation();
  const { credentials, approvals } = access;
  const showCredentials = !isOpen(status) || credentials.length > 0;
  return (
    <>
      {status.auth.bearerTokens ? (
        <SettingsCard>
          <ActionRow
            label={t("mcpServer.access.createToken")}
            hint={t("mcpServer.access.createTokenHint")}
            actionLabel={t("mcpServer.token.create")}
            onPress={onCreateToken}
            testID="mcp-server-create-token"
          />
        </SettingsCard>
      ) : null}
      {approvals.length > 0 ? <ApprovalsCard model={model} approvals={approvals} /> : null}
      {showCredentials ? <CredentialsCard model={model} credentials={credentials} /> : null}
    </>
  );
}

function ApprovalsCard({
  model,
  approvals,
}: {
  model: McpServerModel;
  approvals: readonly McpServerApproval[];
}) {
  const { t } = useTranslation();
  return (
    <SettingsCard testID="mcp-server-approvals">
      <SettingsRow label="" hint={t("mcpServer.access.waiting")} />
      {approvals.map((approval) => (
        <ApprovalRow key={approval.id} model={model} approval={approval} />
      ))}
    </SettingsCard>
  );
}

function ApprovalRow({ model, approval }: { model: McpServerModel; approval: McpServerApproval }) {
  const { t } = useTranslation();
  const review = useCallback(() => model.reviewApproval(approval.id), [model, approval.id]);
  const hint = t("mcpServer.access.waitingHint", {
    host: approval.redirectHost,
    code: approval.verificationCode,
  });
  return (
    <ActionRow
      label={approval.clientName}
      hint={hint}
      actionLabel={t("mcpServer.access.review")}
      onPress={review}
      testID={`mcp-server-approval-${approval.id}`}
    />
  );
}

function AccessLoadingCard() {
  const { t } = useTranslation();
  const spinner = useMemo(() => <Spinner className="size-3.5" />, []);
  return (
    <SettingsCard testID="mcp-server-access-loading">
      <SettingsRow label="" leading={spinner} hint={t("common.states.loading")} />
    </SettingsCard>
  );
}

function CredentialsCard({
  model,
  credentials,
}: {
  model: McpServerModel;
  credentials: readonly McpServerCredential[];
}) {
  const { t } = useTranslation();
  return (
    <SettingsCard testID="mcp-server-credentials">
      {credentials.length === 0 ? (
        <SettingsRow label="" hint={t("mcpServer.access.empty")} />
      ) : (
        credentials.map((credential) => (
          <CredentialRow key={credential.id} model={model} credential={credential} />
        ))
      )}
    </SettingsCard>
  );
}

function DefaultAccessRow({ model, status }: { model: McpServerModel; status: McpServerStatus }) {
  const { t } = useTranslation();
  const selection = defaultAccessSelection(status.auth.defaultPermissions);
  const choose = useMutation({
    ...mcpMutationOptions,
    mutationFn: (value: DefaultAccessSelection) => {
      if (value === "custom") return Promise.resolve(undefined);
      const defaultPermissions = value === "none" ? [] : [...MCP_SERVER_PERMISSION_PRESETS[value]];
      return model.configure({ auth: { defaultPermissions } });
    },
  });
  const activeValue = choose.isPending && choose.variables ? choose.variables : selection;
  const options = useMemo(() => {
    const list: { value: DefaultAccessSelection; label: string }[] = [
      { value: "none", label: t("mcpServer.auth.defaultAccessNone") },
      ...MCP_SERVER_PERMISSION_PRESET_ORDER.map((preset) => ({
        value: preset,
        label: t(`mcpServer.presets.${preset}`),
      })),
    ];
    if (selection === "custom") {
      list.push({ value: "custom", label: t("mcpServer.auth.defaultAccessCustom") });
    }
    return list;
  }, [selection, t]);
  const handleChange = useCallback(
    (event: React.ChangeEvent<HTMLSelectElement>) => {
      choose.mutate(event.target.value as DefaultAccessSelection);
    },
    [choose],
  );
  const hint = defaultAccessHint(activeValue, status, t);
  const error = choose.error
    ? t("mcpServer.server.saveFailed", { message: choose.error.message })
    : undefined;
  const selectControl = useMemo(
    () => (
      <select
        value={activeValue}
        onChange={handleChange}
        disabled={choose.isPending}
        aria-label={t("mcpServer.auth.defaultAccess")}
        className="h-8 rounded-lg border border-input bg-transparent px-2 text-sm"
        data-testid="mcp-server-default-access-select"
      >
        {options.map((option) => (
          <option key={option.value} value={option.value}>
            {option.label}
          </option>
        ))}
      </select>
    ),
    [activeValue, choose.isPending, handleChange, options, t],
  );
  return (
    <SettingsRow
      label={t("mcpServer.auth.defaultAccess")}
      hint={hint}
      error={error}
      testID="mcp-server-default-access"
      right={selectControl}
    />
  );
}

function describeCredential(credential: McpServerCredential, t: TFunction): string {
  const access = credentialAccess(credential);
  const signedIn: string[] = [];
  if (credential.authKind === "oauth") {
    signedIn.push(t("mcpServer.access.signedIn"));
    if (credential.redirectHost) signedIn.push(credential.redirectHost);
  }
  const parts = [
    ...signedIn,
    access.kind === "preset" ? t(`mcpServer.presets.${access.preset}`) : access.permissions,
    credential.lastUsedAt
      ? t("mcpServer.access.lastUsed", { time: formatTimeAgo(new Date(credential.lastUsedAt)) })
      : t("mcpServer.access.neverUsed"),
  ];
  return parts.join(" · ");
}

function CredentialRow({
  model,
  credential,
}: {
  model: McpServerModel;
  credential: McpServerCredential;
}) {
  const { t } = useTranslation();
  const revoke = useMutation({
    ...mcpMutationOptions,
    mutationFn: () => model.revoke(credential.id),
  });
  const { mutate } = revoke;
  const pending = useRef<ReturnType<typeof getPendingConfirmDialog>>(null);
  useLayoutEffect(
    () => () => {
      pending.current?.settle(false);
      pending.current = null;
    },
    [],
  );
  const confirmRevoke = useCallback(async () => {
    const confirmation = confirmDialog({
      title: t("mcpServer.access.revokeTitle", { label: credential.label }),
      message: t("mcpServer.access.revokeMessage", { label: credential.label }),
      confirmLabel: t("mcpServer.access.revoke"),
      cancelLabel: t("common.actions.cancel"),
      destructive: true,
    });
    const dialog = getPendingConfirmDialog();
    pending.current = dialog;
    const confirmed = await confirmation;
    if (dialog !== pending.current) return;
    pending.current = null;
    if (confirmed) mutate();
  }, [credential.label, mutate, t]);
  const onRevoke = useCallback(() => {
    void confirmRevoke();
  }, [confirmRevoke]);
  const hint = describeCredential(credential, t);
  const error = revoke.error
    ? t("mcpServer.access.revokeFailed", { message: revoke.error.message })
    : undefined;
  const revokeButton = useMemo(
    () => (
      <Button
        type="button"
        variant="outline"
        size="sm"
        onClick={onRevoke}
        disabled={revoke.isPending}
        aria-label={`${t("mcpServer.access.revoke")} ${credential.label}`}
        data-testid={`mcp-server-revoke-${credential.id}`}
      >
        {t("mcpServer.access.revoke")}
      </Button>
    ),
    [credential.id, credential.label, onRevoke, revoke.isPending, t],
  );
  return (
    <SettingsRow
      label={credential.label}
      hint={hint}
      error={error}
      testID={`mcp-server-credential-${credential.id}`}
      right={revokeButton}
    />
  );
}
