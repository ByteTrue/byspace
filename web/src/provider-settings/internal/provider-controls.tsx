import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import { useToast } from "@/contexts/toast-context";
import { getAcpProviderCatalog } from "@/settings/use-acp-provider-catalog";
import type { ProviderEntry } from "./provider-config";
import { DiagnosticSheet } from "./diagnostic-sheet";
import { ProviderActions } from "./provider-actions";
import { ProviderCredentialField, type CredentialFieldProps } from "./provider-credential";
import type { ProviderMutation } from "./provider-edit";
import { useProviderAccess } from "./use-provider-access";

interface ControlsProps {
  serverId: string;
  entry: ProviderEntry;
  label: string;
  onSetup?: (provider: string) => void;
  onRemoved?: () => void;
}

export function ProviderControls({ serverId, entry, label, onSetup, onRemoved }: ControlsProps) {
  const { t } = useTranslation();
  const toast = useToast();
  const { readable, manageable } = useProviderAccess(serverId);
  const { config, patchConfig, readError } = useDaemonConfig(readable ? serverId : null);
  const { entries, refresh } = useProvidersSnapshot(readable ? serverId : null);
  const [diagnostic, setDiagnostic] = useState(false);
  const id = entry.provider;
  const preset = getAcpProviderCatalog().find((item) => item.id === id);
  const field = config?.providerCredentials?.[id];
  const native = config?.codexSetups?.[id];
  const eligible = useMemo(
    () => ({
      check: entry.enabled && !(field?.required && !field.present),
      diagnostics: entry.enabled && entry.status !== "unavailable" && !field,
      setup: onSetup && (native || field || preset || entry.status !== "ready"),
    }),
    [entry, field, native, onSetup, preset],
  );
  const openDiagnostic = useCallback(() => setDiagnostic(true), []);
  const closeDiagnostic = useCallback(() => setDiagnostic(false), []);
  const docs = useCallback(() => {
    if (preset) window.open(preset.installLink, "_blank", "noopener,noreferrer");
  }, [preset]);
  const setup = useCallback(() => onSetup?.(id), [id, onSetup]);
  const check = useCallback(() => {
    void refresh([id]).catch(() => toast.error(t("settings.providers.unableToLoad")));
  }, [id, refresh, t, toast]);
  const write = useCallback(
    async ({ patch, ...edit }: ProviderMutation) => {
      await patchConfig(patch, edit);
      if (edit.kind === "remove") onRemoved?.();
    },
    [onRemoved, patchConfig],
  );
  const target = useMemo(
    () => ({
      serverId,
      provider: id,
      label,
      source: entry.source ?? "",
      revision: config?.providerRevision ?? "",
      configured: config?.providers ?? null,
      listed: new Set(entries?.map((row) => row.provider)),
      registered: new Set(config?.providerBases),
    }),
    [serverId, id, label, entry.source, config, entries],
  );
  const actionLabels = useMemo(
    () => ({
      actions: t("settings.providers.providerEdit.actions"),
      check: t("settings.providers.providerEdit.check"),
      duplicate: t("settings.providers.providerEdit.duplicate"),
      rename: t("settings.providers.providerEdit.rename"),
      command: t("settings.providers.providerEdit.command"),
      setup: t("settings.providers.providerEdit.setup"),
      diagnostics: t("settings.providers.providerEdit.diagnostics"),
      docs: t("settings.providers.providerEdit.docs"),
      remove: t("settings.providers.providerEdit.remove"),
      confirm: t("settings.providers.providerEdit.confirm"),
      name: t("settings.providers.providerEdit.name"),
      argv: t("settings.providers.providerEdit.argv"),
      cancel: t("settings.providers.providerEdit.cancel"),
      save: t("settings.providers.providerEdit.save"),
      saving: t("settings.providers.providerEdit.saving"),
      invalid: t("settings.providers.providerEdit.invalid"),
      failed: t("settings.providers.providerEdit.failed"),
      changed: t("settings.providers.providerEdit.changed"),
      saved: t("settings.providers.providerEdit.saved"),
    }),
    [t],
  );
  if (!readable) return null;
  const manage = manageable && !!config && !readError;
  return (
    <>
      <ProviderActions
        target={target}
        manage={manage}
        labels={actionLabels}
        onWrite={manage ? write : undefined}
        onCheck={eligible.check ? check : undefined}
        onDiagnostics={eligible.diagnostics ? openDiagnostic : undefined}
        onDocs={preset ? docs : undefined}
        onSetup={eligible.setup ? setup : undefined}
      />
      {diagnostic ? (
        <DiagnosticSheet serverId={serverId} provider={id} visible onClose={closeDiagnostic} />
      ) : null}
    </>
  );
}

export function ProviderCredentialControl({
  serverId,
  provider,
}: {
  serverId: string;
  provider: string;
}) {
  const { t } = useTranslation();
  const { readable, manageable } = useProviderAccess(serverId);
  const { config, readError } = useDaemonConfig(readable ? serverId : null);
  const connection = useHostRuntimeConnection(serverId);
  const field = config?.providerCredentials?.[provider];
  const [confirmation, setConfirmation] = useState<{ revision: string; message: string } | null>(
    null,
  );
  const labels = useMemo(
    () => ({
      label: t("settings.providers.credential.label"),
      missing: t("settings.providers.credential.missing"),
      optional: t("settings.providers.credential.optional"),
      present: t("settings.providers.credential.present"),
      save: t("settings.providers.credential.save"),
      replace: t("settings.providers.credential.replace"),
      clear: t("settings.providers.credential.clear"),
      saving: t("settings.providers.credential.saving"),
      saved: t("settings.providers.credential.saved"),
      replaced: t("settings.providers.credential.replaced"),
      cleared: t("settings.providers.credential.cleared"),
      failed: t("settings.providers.credential.failed"),
      check: t("settings.providers.credential.check"),
      checking: t("settings.providers.credential.checking"),
      invalid: t("settings.providers.credential.invalid"),
    }),
    [t],
  );
  const read = useCallback<CredentialFieldProps["read"]>(async () => {
    const current = (await connection?.getDaemonConfig())?.config.providerCredentials?.[provider];
    if (!current) throw new Error();
    return current;
  }, [connection, provider]);
  const write = useCallback<CredentialFieldProps["write"]>(
    async (change) => {
      const {
        serverId: host,
        provider: id,
        field: key,
        generation,
        revision,
        present,
        kind,
      } = change;
      const result = await connection?.patchDaemonConfig({}, undefined, {
        providerCredential: {
          serverId: host,
          provider: id,
          field: key,
          generation,
          revision,
          present,
          kind,
          value: kind === "set" ? change.value : undefined,
        },
      });
      const next = result?.config.providerCredentials?.[provider];
      if (
        !next ||
        next.generation !== generation ||
        next.revision === revision ||
        next.present !== (kind === "set")
      )
        throw new Error();
      const savedMessage = present ? labels.replaced : labels.saved;
      setConfirmation({
        revision: next.revision,
        message: kind === "clear" ? labels.cleared : savedMessage,
      });
      return next;
    },
    [connection, labels, provider],
  );
  if (!readable || !connection || !field || field.serverId !== serverId || readError) return null;
  return (
    <div className="grid gap-2">
      <ProviderCredentialField
        field={field}
        manage={manageable}
        labels={labels}
        read={read}
        write={write}
      />
      {confirmation?.revision === field.revision ? (
        <p role="status" className="text-sm">
          {confirmation.message}
        </p>
      ) : null}
    </div>
  );
}
