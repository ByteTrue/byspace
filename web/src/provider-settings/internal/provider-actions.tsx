import { Ellipsis } from "lucide-react";
import { useCallback, useRef, useState, type ChangeEvent, type FormEvent } from "react";
import { Button } from "@/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogTitle } from "@/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { Input } from "@/ui/input";
import { Textarea } from "@/ui/textarea";
import {
  canEdit,
  providerEdit,
  savedCommand,
  type ProviderEditKind,
  type ProviderMutation,
  type ProviderTarget,
} from "./provider-edit";

type ReadAction = "check" | "diagnostics" | "docs" | "setup";
type ActionLabels = Record<
  | ReadAction
  | ProviderEditKind
  | "actions"
  | "confirm"
  | "name"
  | "argv"
  | "cancel"
  | "save"
  | "saving"
  | "invalid"
  | "failed"
  | "changed"
  | "saved",
  string
>;
type OpenAction = (serverId: string, provider: string) => void;

export interface ProviderActionsProps {
  target: ProviderTarget;
  labels: ActionLabels;
  manage: boolean;
  /** Supply only the supported and currently authorized actions. */
  onCheck?: OpenAction;
  onDiagnostics?: OpenAction;
  onDocs?: OpenAction;
  onSetup?: OpenAction;
  /** Compare revision and require an absent destination on duplicate at commit. */
  onWrite?: (change: ProviderMutation) => Promise<void>;
}

export function ProviderActions(props: ProviderActionsProps) {
  const { serverId, provider } = props.target;
  return <ActionMenu key={JSON.stringify([serverId, provider, props.manage])} {...props} />;
}

interface Edit {
  kind: ProviderEditKind;
  value: string;
  revision: string;
}

function ActionMenu(props: ProviderActionsProps) {
  const { target, manage, labels, onCheck, onDiagnostics, onDocs, onSetup, onWrite } = props;
  const trigger = useRef<HTMLButtonElement>(null);
  const [edit, setEdit] = useState<Edit | null>(null);
  const [saved, setSaved] = useState(false);
  const allowed = (kind: ProviderEditKind) => manage && onWrite && canEdit(target, kind);
  const close = useCallback((success: boolean) => {
    setEdit(null);
    setSaved(success);
  }, []);
  const focus = useCallback((event: Event) => {
    event.preventDefault();
    trigger.current?.focus();
  }, []);
  const menuFocus = useCallback(
    (event: Event) => {
      if (edit) event.preventDefault();
    },
    [edit],
  );
  const begin = useCallback(
    (kind: ProviderEditKind) => {
      let value = "";
      if (kind === "rename") value = target.label;
      if (kind === "command") value = savedCommand(target) ?? "";
      setSaved(false);
      setEdit({ kind, revision: target.revision, value });
    },
    [target],
  );
  const action = (kind: ReadAction, open?: OpenAction) =>
    open ? <ReadItem label={labels[kind]} target={target} open={open} /> : null;
  const item = (kind: ProviderEditKind) =>
    allowed(kind) ? <EditItem kind={kind} label={labels[kind]} begin={begin} /> : null;
  const hasOther =
    onCheck ||
    onDiagnostics ||
    onDocs ||
    onSetup ||
    allowed("duplicate") ||
    allowed("rename") ||
    allowed("command");
  if (!hasOther && !allowed("remove") && !edit) return null;
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            ref={trigger}
            type="button"
            size="icon-xs"
            variant="ghost"
            aria-label={labels.actions + " " + target.label}
          >
            <Ellipsis />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-48" onCloseAutoFocus={menuFocus}>
          {action("check", onCheck)}
          {item("duplicate")}
          {item("rename")}
          {item("command")}
          {action("setup", onSetup)}
          {action("diagnostics", onDiagnostics)}
          {action("docs", onDocs)}
          {hasOther && allowed("remove") ? <DropdownMenuSeparator /> : null}
          {item("remove")}
        </DropdownMenuContent>
      </DropdownMenu>
      <span className="sr-only" role="status">
        {saved ? labels.saved : ""}
      </span>
      {edit ? <Editor {...props} edit={edit} close={close} focus={focus} /> : null}
    </>
  );
}

function ReadItem({
  label,
  target,
  open,
}: {
  label: string;
  target: ProviderTarget;
  open: OpenAction;
}) {
  const select = useCallback(() => open(target.serverId, target.provider), [target, open]);
  return <DropdownMenuItem onSelect={select}>{label}</DropdownMenuItem>;
}
function EditItem({
  label,
  kind,
  begin,
}: {
  label: string;
  kind: ProviderEditKind;
  begin: (kind: ProviderEditKind) => void;
}) {
  const select = useCallback(() => begin(kind), [kind, begin]);
  return (
    <DropdownMenuItem variant={kind === "remove" ? "destructive" : "default"} onSelect={select}>
      {label}
    </DropdownMenuItem>
  );
}

function Editor({
  target,
  labels,
  onWrite,
  edit,
  close,
  focus,
}: ProviderActionsProps & {
  edit: Edit;
  close: (success: boolean) => void;
  focus: (event: Event) => void;
}) {
  const { kind } = edit;
  const [value, setValue] = useState(edit.value);
  const [status, setStatus] = useState<"idle" | "saving" | "failed">("idle");
  const busy = useRef(false);
  const pending = status === "saving";
  const changed = target.revision !== edit.revision || !onWrite || !canEdit(target, kind);
  const mutation = changed ? null : providerEdit(target, kind, value);
  const cancel = useCallback(() => {
    if (!busy.current) close(false);
  }, [close]);
  const change = useCallback((event: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
    setStatus("idle");
    setValue(event.target.value);
  }, []);
  const submit = useCallback(
    async (event: FormEvent) => {
      event.preventDefault();
      if (busy.current || !mutation || !onWrite) return;
      busy.current = true;
      setStatus("saving");
      try {
        await onWrite(mutation);
        close(true);
      } catch {
        setStatus("failed");
      } finally {
        busy.current = false;
      }
    },
    [close, mutation, onWrite],
  );
  let message = !mutation && value ? labels.invalid : "";
  if (status === "failed") message = labels.failed;
  if (changed) message = labels.changed;
  const confirm = kind === "remove" ? labels.remove : labels.save;
  return (
    <Dialog open onOpenChange={cancel}>
      <DialogContent showCloseButton={false} onCloseAutoFocus={focus}>
        <DialogTitle>{labels[kind]}</DialogTitle>
        <DialogDescription className="break-words">
          {target.label} · {target.provider}
        </DialogDescription>
        <form className="grid min-w-0 gap-4" onSubmit={submit}>
          {kind === "remove" ? (
            <p>{labels.confirm}</p>
          ) : (
            <label className="grid min-w-0 gap-2">
              {kind === "command" ? labels.argv : labels.name}
              {kind === "command" ? (
                <Textarea
                  spellCheck={false}
                  autoComplete="off"
                  className="max-h-52 font-mono"
                  value={value}
                  disabled={pending}
                  onChange={change}
                />
              ) : (
                <Input value={value} disabled={pending} onChange={change} />
              )}
            </label>
          )}
          {message ? (
            <p role="alert" className="text-destructive">
              {message}
            </p>
          ) : null}
          <DialogFooter>
            <Button variant="outline" type="button" disabled={pending} onClick={cancel}>
              {labels.cancel}
            </Button>
            <Button
              type="submit"
              variant={kind === "remove" ? "destructive" : "default"}
              disabled={!mutation || pending}
            >
              {pending ? labels.saving : confirm}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
