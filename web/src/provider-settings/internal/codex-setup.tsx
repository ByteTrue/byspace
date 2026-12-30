import {
  useMemo,
  useCallback,
  useEffect,
  useRef,
  useState,
  type MouseEvent,
  type ChangeEvent,
  type ReactNode,
} from "react";
import { useBlocker, useBeforeUnload } from "react-router";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import { Copy } from "lucide-react";
import { SettingsSection, SettingsCard, SettingsSwitch } from "@/components/settings";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { daemonConfigQueryKey } from "@/data/daemon-config";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import type { MutableDaemonConfig } from "@/protocol/messages";
import { useProviderAccess } from "./use-provider-access";

export type Setup = NonNullable<MutableDaemonConfig["codexSetups"]>[string];
type Change = Omit<Setup, "login" | "managed"> & { value?: string; clear?: boolean };
export interface EditorProps {
  saved: Setup;
  disabled: boolean;
  write: (change: Change) => Promise<void>;
}

export function useCodexSetup(serverId: string, provider: string) {
  const { readable, manageable } = useProviderAccess(serverId);
  const { config, readError } = useDaemonConfig(readable ? serverId : null);
  const connection = useHostRuntimeConnection(serverId);
  const cache = useQueryClient();
  const saved = config?.codexSetups?.[provider];
  const [editing, setEditing] = useState(false);
  const disabled = !manageable || !!readError;
  const write = useCallback(
    async (change: Change) => {
      if (disabled || !connection || change.serverId !== serverId || change.provider !== provider)
        throw Error();
      const result = await connection.patchDaemonConfig({}, undefined, {
        providerCredential: change,
      });
      const next = result.config.codexSetups?.[provider];
      if (
        !next ||
        next.revision === change.revision ||
        next.serverId !== serverId ||
        next.provider !== provider
      )
        throw Error();
      cache.setQueryData(daemonConfigQueryKey(serverId), result.config);
    },
    [cache, connection, provider, serverId, disabled],
  );
  if (!readable || !saved || saved.serverId !== serverId || saved.provider !== provider)
    return null;
  return {
    saved,
    disabled,
    write,
    editing,
    onEditing: setEditing,
    identity: JSON.stringify([serverId, provider, saved.generation, saved.revision, disabled]),
  };
}

function CopyButton({ text }: { text: string }) {
  const { t } = useTranslation();
  const [result, setResult] = useState<"copied" | "copyError" | null>(null);
  const copy = useCallback(async () => {
    try {
      await navigator.clipboard.writeText(text);
      setResult("copied");
    } catch {
      setResult("copyError");
    }
  }, [text]);
  return (
    <div className="flex flex-wrap items-center gap-1">
      {result === "copyError" ? (
        <span role="alert" className="text-xs text-destructive">
          {t("settings.providers.codexSetup.copyError")}
        </span>
      ) : null}
      <Button variant="ghost" size="sm" onClick={copy}>
        <Copy />
        {result === "copied"
          ? t("settings.providers.codexSetup.copied")
          : t("settings.providers.codexSetup.copy")}
      </Button>
    </div>
  );
}

function Field({ title, hint, children }: { title: string; hint?: string; children: ReactNode }) {
  return (
    <div className="grid min-w-0 gap-2 px-4 py-4 text-sm">
      <div>
        {title}
        {hint ? <p className="mt-0.5 text-xs text-muted-foreground">{hint}</p> : null}
      </div>
      {children}
    </div>
  );
}

export function CodexEditor({
  saved,
  disabled,
  write,
  onEditing,
}: EditorProps & { onEditing?: (editing: boolean) => void }) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState(saved);
  const [clear, setClear] = useState(false);
  const [typed, setTyped] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const secret = useRef<HTMLInputElement | null>(null);
  const bindSecret = useCallback((node: HTMLInputElement | null) => {
    if (secret.current) secret.current.value = "";
    secret.current = node;
  }, []);
  const dirty = changed(draft, saved, typed, clear);
  useEffect(() => {
    onEditing?.(dirty || busy);
    return () => onEditing?.(false);
  }, [onEditing, dirty, busy]);
  const locked = busy || disabled;
  const blocker = useBlocker(dirty || busy);
  useEffect(() => {
    if (blocker.state !== "blocked") return;
    if (!busy && window.confirm(t("settings.providers.codexSetup.discard"))) blocker.proceed();
    else blocker.reset();
  }, [blocker, busy, t]);
  useBeforeUnload(
    useCallback(
      (e) => {
        if (dirty || busy) e.preventDefault();
      },
      [dirty, busy],
    ),
  );
  const resetKey = useCallback(() => {
    if (secret.current) secret.current.value = "";
    setTyped(false);
    setClear(false);
  }, []);
  const cancel = useCallback(() => {
    resetKey();
    setDraft(saved);
    setFailed(false);
  }, [resetKey, saved]);
  const save = useCallback(async () => {
    if (locked || !dirty) return;
    const value = secret.current?.value || undefined;
    resetKey();
    setBusy(true);
    setFailed(false);
    try {
      const {
        serverId,
        provider,
        generation,
        revision,
        present,
        mode,
        path,
        share,
        source,
        baseUrl,
        variables,
      } = draft;
      await write({
        serverId,
        provider,
        generation,
        revision,
        present,
        mode,
        path: mode === "custom" ? path.trim() : "",
        share: mode === "managed" && share,
        source,
        baseUrl: baseUrl.trim(),
        variables,
        value,
        clear,
      });
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }, [locked, dirty, draft, write, clear, resetKey]);
  const typeKey = useCallback((e: ChangeEvent<HTMLInputElement>) => setTyped(!!e.target.value), []);
  const toggleClear = useCallback(() => {
    resetKey();
    setClear(!clear);
  }, [clear, resetKey]);
  const chooseMode = useCallback(
    (e: MouseEvent<HTMLButtonElement>) => {
      const mode = e.currentTarget.value;
      if (mode === "default" || mode === "managed" || mode === "custom")
        setDraft({ ...draft, mode });
    },
    [draft],
  );
  const chooseSource = useCallback(
    (source: string) => {
      if (source === "api_key" || source === "cli_login") {
        resetKey();
        setDraft({ ...draft, source });
      }
    },
    [draft, resetKey],
  );
  const changeShare = useCallback((share: boolean) => setDraft({ ...draft, share }), [draft]);
  const changePath = useCallback(
    (e: ChangeEvent<HTMLInputElement>) => setDraft({ ...draft, path: e.target.value }),
    [draft],
  );
  const changeURL = useCallback(
    (e: ChangeEvent<HTMLInputElement>) => setDraft({ ...draft, baseUrl: e.target.value }),
    [draft],
  );
  const copy = useMemo(
    () => (saved.login ? <CopyButton text={saved.login} /> : null),
    [saved.login],
  );
  const hint = {
    default: t("settings.providers.codexSetup.defaultHint"),
    managed: t("settings.providers.codexSetup.managedHint"),
    custom: t("settings.providers.codexSetup.customHint"),
  };
  const folder = t("settings.providers.codexSetup.folder");
  const api = t("settings.providers.codexSetup.key");
  const url = t("settings.providers.codexSetup.url");
  return (
    <>
      <SettingsSection flush title={t("settings.providers.codexSetup.settings")}>
        <SettingsCard
          testID="provider-settings-form"
          className="!gap-0 divide-y overflow-hidden rounded-lg border bg-muted/20 [&_[data-slot=item]]:rounded-none [&_[data-slot=item]]:border-0 [&_[data-slot=item]]:py-3.5 [&_input]:border-transparent [&_input]:bg-muted/60"
        >
          <Field title={folder} hint={hint[draft.mode]}>
            <div role="group" aria-label={folder} className="flex rounded-full bg-muted p-0.5">
              {(["default", "managed", "custom"] as const).map((mode) => (
                <Button
                  type="button"
                  key={mode}
                  variant="ghost"
                  className="h-7 flex-1 rounded-full px-1 text-sm font-normal aria-pressed:bg-background dark:aria-pressed:bg-foreground/15 aria-pressed:shadow-sm"
                  aria-pressed={draft.mode === mode}
                  disabled={locked}
                  value={mode}
                  onClick={chooseMode}
                >
                  {t(`settings.providers.codexSetup.${mode}`)}
                </Button>
              ))}
            </div>
            {draft.mode === "custom" ? (
              <Input
                aria-label={folder}
                placeholder={t("settings.providers.codexSetup.folderPath")}
                disabled={locked}
                value={draft.path}
                onChange={changePath}
              />
            ) : null}
            {draft.mode === "managed" && saved.managed ? (
              <div className="flex items-center gap-2">
                <code className="min-w-0 flex-1 break-all text-xs">{saved.managed}</code>
                <CopyButton text={saved.managed} />
              </div>
            ) : null}
          </Field>
          {draft.mode === "managed" ? (
            <SettingsSwitch
              label={t("settings.providers.codexSetup.share")}
              hint={t("settings.providers.codexSetup.shareHint")}
              value={draft.share}
              disabled={locked}
              onValueChange={changeShare}
            />
          ) : null}
          <div className="flex items-center justify-between gap-2 border-b px-4 py-4 text-sm">
            {t("settings.providers.codexSetup.source")}
            <Select value={draft.source} disabled={locked} onValueChange={chooseSource}>
              <SelectTrigger
                className="min-w-24 justify-center rounded-full px-4 font-normal dark:bg-transparent [&>svg]:hidden"
                aria-label={t("settings.providers.codexSetup.source")}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent align="end" position="popper" className="w-54">
                <SelectItem value="cli_login">{t("settings.providers.codexSetup.cli")}</SelectItem>
                <SelectItem value="api_key">{api}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          {draft.source === "api_key" ? (
            <KeyField
              api={api}
              stored={saved.present}
              locked={locked}
              clear={clear}
              typed={typed}
              bindSecret={bindSecret}
              onChange={typeKey}
              onClear={toggleClear}
            />
          ) : null}
          <Field title={url} hint={t("settings.providers.codexSetup.urlHint")}>
            <Input
              aria-label={url}
              placeholder={t("settings.providers.codexSetup.notSet")}
              disabled={locked}
              value={draft.baseUrl}
              onChange={changeURL}
            />
          </Field>
        </SettingsCard>
        <div className="flex items-center justify-end gap-2">
          {failed ? (
            <span className="flex-1 text-xs text-destructive" role="alert">
              {saved.share && (draft.mode !== "managed" || !draft.share)
                ? t("settings.providers.codexSetup.unshareFailed")
                : t("settings.providers.codexSetup.failed")}
            </span>
          ) : null}
          {dirty || failed ? (
            <Button size="sm" variant="ghost" disabled={locked} onClick={cancel}>
              {t("common.actions.cancel")}
            </Button>
          ) : null}
          <Button
            size="sm"
            className="h-8 rounded-full px-4"
            data-testid="provider-settings-save"
            disabled={locked || !dirty}
            onClick={save}
          >
            {busy
              ? t("settings.providers.providerEdit.saving")
              : t("settings.providers.providerEdit.save")}
          </Button>
        </div>
      </SettingsSection>
      {saved.login && draft.source === "cli_login" ? (
        <SettingsSection flush title={t("settings.providers.codexSetup.login")} trailing={copy}>
          <code
            className="rounded-lg border bg-muted/20 p-3 text-xs break-all select-all"
            data-testid="provider-sign-in-command"
          >
            {saved.login}
          </code>
        </SettingsSection>
      ) : null}
    </>
  );
}

function changed(draft: Setup, saved: Setup, typed: boolean, clear: boolean) {
  return (
    typed ||
    clear ||
    draft.mode !== saved.mode ||
    (draft.mode === "custom" && draft.path !== saved.path) ||
    draft.source !== saved.source ||
    draft.baseUrl !== saved.baseUrl ||
    (draft.mode === "managed" && draft.share !== saved.share)
  );
}

function KeyField({
  api,
  stored,
  locked,
  clear,
  typed,
  bindSecret,
  onChange,
  onClear,
}: {
  api: string;
  stored: boolean;
  locked: boolean;
  clear: boolean;
  typed: boolean;
  bindSecret: (node: HTMLInputElement | null) => void;
  onChange: (event: ChangeEvent<HTMLInputElement>) => void;
  onClear: () => void;
}) {
  const { t } = useTranslation();
  return (
    <Field title={api}>
      <div className="flex items-center gap-2">
        <Input
          aria-label={api}
          type="password"
          ref={bindSecret}
          autoComplete="new-password"
          spellCheck={false}
          disabled={locked || clear}
          placeholder={stored && !clear ? "••••••••" : t("settings.providers.codexSetup.notSet")}
          onChange={onChange}
        />
        <Button
          variant="ghost"
          size="sm"
          aria-label={
            clear
              ? t("settings.providers.codexSetup.undo")
              : t("settings.providers.codexSetup.clear")
          }
          disabled={locked || !stored}
          onClick={onClear}
        >
          {clear
            ? t("settings.providers.codexSetup.undo")
            : t("settings.providers.codexSetup.clearLabel")}
        </Button>
      </div>
      {(!stored || clear) && !typed ? (
        <p role="status" className="text-xs text-muted-foreground">
          {t("settings.providers.codexSetup.missing")}
        </p>
      ) : null}
    </Field>
  );
}
