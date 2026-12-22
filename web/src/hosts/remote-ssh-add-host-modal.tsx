import { useCallback, useMemo, useState, type ChangeEvent } from "react";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Button } from "@/ui/button";
import { Field, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { useHostMutations } from "@/runtime/host-runtime";
import type { HostProfile } from "@/types/host-connection";
import { createRemoteSshHostConnection } from "@/types/host-connection";
import { getConnectionHelloRejection } from "@/utils/test-daemon-connection";
import { resolveHostRefusal, type HostRefusalPresentation } from "@/hosts/host-refusal";
import { HostRefusalInlineAlert } from "@/hosts/host-refusal-body";

export interface RemoteSshAddHostModalProps {
  visible: boolean;
  onClose: () => void;
  onCancel?: () => void;
  onSaved?: (input: { profile: HostProfile; serverId: string }) => void;
}

function parseRemoteSshTarget(raw: string): {
  host: string;
  sshPort?: number;
  daemonPort?: number;
} {
  const trimmed = raw.trim();
  if (!trimmed) throw new Error("SSH host is required");
  const uriText = trimmed.includes("://") ? trimmed : `ssh://${trimmed}`;
  let uri: URL;
  try {
    uri = new URL(uriText);
  } catch {
    throw new Error("SSH host is invalid");
  }
  if (uri.protocol !== "ssh:" || !uri.hostname || uri.password || uri.hash) {
    throw new Error("SSH host is invalid");
  }
  if (uri.pathname !== "" && uri.pathname !== "/") {
    throw new Error("SSH host is invalid");
  }
  const daemonPortText = uri.searchParams.get("daemonPort");
  const daemonPort = daemonPortText === null ? 6767 : Number(daemonPortText);
  const sshPort = uri.port ? Number(uri.port) : undefined;
  const username = decodeURIComponent(uri.username);
  const rawHostname = uri.hostname.replace(/^\[|\]$/g, "");
  const hostname = rawHostname.includes(":") ? `[${rawHostname}]` : rawHostname;
  return {
    host: username ? `${username}@${hostname}` : hostname,
    ...(sshPort !== undefined ? { sshPort } : {}),
    daemonPort,
  };
}

export function RemoteSshAddHostModal({
  visible,
  onClose,
  onCancel,
  onSaved,
}: RemoteSshAddHostModalProps) {
  if (!visible) return null;
  return <RemoteSshAddHostForm onClose={onClose} onCancel={onCancel} onSaved={onSaved} />;
}

function RemoteSshAddHostForm({
  onClose,
  onCancel,
  onSaved,
}: Omit<RemoteSshAddHostModalProps, "visible">) {
  const { t } = useTranslation();
  const { probeAndUpsertConnection } = useHostMutations();
  const [target, setTarget] = useState("");
  const [password, setPassword] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [refusalPresentation, setRefusalPresentation] = useState<HostRefusalPresentation | null>(
    null,
  );
  const header = useMemo<SheetHeader>(() => ({ title: t("pairing.remoteSsh.title") }), [t]);
  const handleTargetChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    setTarget(event.target.value);
    setError(null);
    setRefusalPresentation(null);
  }, []);
  const handlePasswordChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    setPassword(event.target.value);
    setError(null);
  }, []);
  const handleSubmit = useCallback(() => {
    if (saving) return;
    let parsed: ReturnType<typeof parseRemoteSshTarget>;
    try {
      parsed = parseRemoteSshTarget(target);
    } catch (parseError) {
      setError(parseError instanceof Error ? parseError.message : String(parseError));
      return;
    }
    let connection: ReturnType<typeof createRemoteSshHostConnection>;
    try {
      connection = createRemoteSshHostConnection(parsed);
    } catch (connectionError) {
      setError(
        connectionError instanceof Error ? connectionError.message : String(connectionError),
      );
      return;
    }
    setSaving(true);
    setError(null);
    setRefusalPresentation(null);
    void probeAndUpsertConnection({
      connection,
      ...(password.trim() ? { password: password.trim() } : {}),
    })
      .then(({ profile, serverId }) => {
        onSaved?.({ profile, serverId });
        onClose();
        return undefined;
      })
      .catch((cause: unknown) => {
        const rejection = getConnectionHelloRejection(cause);
        if (rejection) {
          setRefusalPresentation(
            resolveHostRefusal({
              rejection,
              hostName: parsed.host,
              t,
              canUpdateApp: true,
              canScanQr: false,
            }),
          );
          return;
        }
        setError(cause instanceof Error ? cause.message : String(cause));
      })
      .finally(() => setSaving(false));
  }, [onClose, onSaved, password, probeAndUpsertConnection, saving, target, t]);
  const handleCancel = useCallback(() => (onCancel ?? onClose)(), [onCancel, onClose]);

  return (
    <AdaptiveModalSheet
      visible
      header={header}
      onClose={onClose}
      dismissable={!saving}
      desktopMaxWidth={440}
      testID="remote-ssh-add-host-modal"
    >
      <div className="flex flex-col gap-4">
        <span className="text-sm text-muted-foreground">{t("pairing.remoteSsh.helper")}</span>
        <Field>
          <FieldLabel htmlFor="remote-ssh-target-input">
            {t("pairing.remoteSsh.fields.target")}
          </FieldLabel>
          <Input
            id="remote-ssh-target-input"
            data-testid="remote-ssh-target-input"
            value={target}
            onChange={handleTargetChange}
            disabled={saving}
            placeholder="ssh://user@host:22?daemonPort=6767"
            autoCapitalize="none"
            autoCorrect="off"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="remote-ssh-password-input">
            {t("pairing.remoteSsh.fields.password")}
          </FieldLabel>
          <Input
            id="remote-ssh-password-input"
            data-testid="remote-ssh-password-input"
            type="password"
            value={password}
            onChange={handlePasswordChange}
            disabled={saving}
            placeholder={t("pairing.remoteSsh.fields.optional")}
            autoCapitalize="none"
            autoCorrect="off"
          />
        </Field>
        {refusalPresentation ? (
          <HostRefusalInlineAlert presentation={refusalPresentation} testID="remote-ssh-refusal" />
        ) : null}
        {error ? (
          <span className="text-sm text-destructive" data-testid="remote-ssh-error">
            {error}
          </span>
        ) : null}
        <div className="flex justify-end gap-2">
          <Button
            variant="secondary"
            disabled={saving}
            data-testid="remote-ssh-cancel"
            onClick={handleCancel}
          >
            {t("common.actions.cancel")}
          </Button>
          <Button disabled={saving} data-testid="remote-ssh-submit" onClick={handleSubmit}>
            {t("common.actions.save")}
          </Button>
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}
