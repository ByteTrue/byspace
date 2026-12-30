import { useState, useCallback, type ChangeEvent } from "react";
import { useTranslation } from "react-i18next";
import { Ellipsis, Plus } from "lucide-react";
import { SettingsSection, SettingsCard, SettingsRow } from "@/components/settings";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { Dialog, DialogContent, DialogTitle, DialogFooter, DialogDescription } from "@/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
  DropdownMenuItem,
} from "@/ui/dropdown-menu";
import type { EditorProps } from "./codex-setup";

export function CodexVariables({ saved, write, disabled }: EditorProps) {
  const { t } = useTranslation();
  const [editing, setEditing] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  const open = useCallback(
    (key: string) => {
      setEditing(key);
      setName(key);
      setValue(saved.variables[key] ?? "");
      setFailed(false);
    },
    [saved],
  );
  const conflict = Object.keys(saved.variables).some(
    (key) => key !== editing && key.toUpperCase() === name.toUpperCase(),
  );
  const change = useCallback(
    async (remove?: string) => {
      if (disabled || busy) return;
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
      } = saved;
      const variables = { ...saved.variables };
      if (remove) delete variables[remove];
      else {
        if (!name || conflict) return;
        if (editing) delete variables[editing];
        variables[name] = value;
      }
      setBusy(true);
      try {
        await write({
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
        });
      } catch {
        setFailed(true);
      } finally {
        setBusy(false);
      }
    },
    [disabled, busy, saved, editing, write, name, value, conflict],
  );
  const begin = useCallback(() => open(""), [open]);
  const close = useCallback(() => setEditing(null), []);
  const onOpenChange = useCallback(
    (show: boolean) => {
      if (!show && !busy) close();
    },
    [busy, close],
  );
  const onName = useCallback((e: ChangeEvent<HTMLInputElement>) => {
    setName(e.target.value);
    setFailed(false);
  }, []);
  const onValue = useCallback((e: ChangeEvent<HTMLInputElement>) => setValue(e.target.value), []);
  const submit = useCallback(() => void change(), [change]);
  const select = useCallback(
    (event: Event) => {
      const target = event.currentTarget;
      if (!(target instanceof HTMLElement) || !target.dataset.name) return;
      if (target.dataset.remove) void change(target.dataset.name);
      else open(target.dataset.name);
    },
    [change, open],
  );
  const add = t("settings.providers.codexSetup.add");
  const edit = t("settings.providers.codexSetup.edit");
  const label = t("settings.providers.codexSetup.environment");
  const problem = (
    <p role="alert" className="text-xs text-destructive">
      {t("settings.providers.codexSetup.invalid")}
    </p>
  );
  return (
    <SettingsSection title={t("settings.providers.codexSetup.advanced")}>
      <SettingsCard className="!gap-0 divide-y rounded-lg border [&_[data-slot=item]]:border-0">
        <div className="bg-muted/20 p-3.5 text-sm">{label}</div>
        {Object.entries(saved.variables).map(([key, text]) => (
          <SettingsRow key={key} label={key} hint={text}>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button disabled={disabled || busy} variant="ghost" aria-label={edit + " " + key}>
                  <Ellipsis />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem data-name={key} onSelect={select}>
                  {edit}
                </DropdownMenuItem>
                <DropdownMenuItem
                  variant="destructive"
                  data-name={key}
                  data-remove="true"
                  onSelect={select}
                >
                  {t("settings.providers.providerEdit.remove")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </SettingsRow>
        ))}
        <Button
          variant="ghost"
          disabled={disabled || busy}
          className="h-11 justify-start px-4 text-muted-foreground"
          onClick={begin}
        >
          <Plus />
          {add}
        </Button>
      </SettingsCard>
      {failed && editing === null ? problem : null}
      <Dialog open={editing !== null} onOpenChange={onOpenChange}>
        <DialogContent>
          <DialogTitle>{editing ? edit : add}</DialogTitle>
          <DialogDescription>{label}</DialogDescription>
          <label>
            {t("settings.providers.codexSetup.name")}
            <Input value={name} onChange={onName} />
          </label>
          <label>
            {t("settings.providers.codexSetup.value")}
            <Input value={value} onChange={onValue} />
          </label>
          {failed || conflict ? problem : null}
          <DialogFooter>
            <Button disabled={busy} variant="ghost" onClick={close}>
              {t("common.actions.cancel")}
            </Button>
            <Button disabled={!name || conflict || busy} onClick={submit}>
              {t("settings.providers.providerEdit.save")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SettingsSection>
  );
}
