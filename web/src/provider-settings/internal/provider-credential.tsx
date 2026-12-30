import { useCallback, useRef, useState, type FormEvent } from "react";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";

interface CredentialView {
  serverId: string;
  provider: string;
  generation: string;
  revision: string;
  present: boolean;
  required: boolean;
}

type CredentialChange = CredentialView & { field: "apiKey" } & (
    | { kind: "set"; value: string }
    | { kind: "clear" }
  );
type Status = "saving" | "checking" | "saved" | "replaced" | "cleared" | "failed" | "invalid";
export interface CredentialFieldProps {
  field: CredentialView;
  manage: boolean;
  labels: Record<
    Status | "label" | "missing" | "optional" | "present" | "save" | "replace" | "clear" | "check",
    string
  >;
  /** Use a direct, non-retrying transport. Do not retain mutation variables. */
  write: (change: CredentialChange) => Promise<CredentialView>;
  read: (target: CredentialView) => Promise<CredentialView>;
}

export function ProviderCredentialField(props: CredentialFieldProps) {
  const { serverId, provider, generation, revision } = props.field;
  return (
    <CredentialEditor
      key={JSON.stringify([serverId, provider, generation, revision, props.manage])}
      {...props}
    />
  );
}

function sameOwner(a: CredentialView, b: CredentialView) {
  return a.serverId === b.serverId && a.provider === b.provider && a.generation === b.generation;
}

function validInput(value: string) {
  return (
    value.trim() !== "" &&
    !value.includes("\0") &&
    !value.includes("\n") &&
    !value.includes("\r") &&
    new TextEncoder().encode(value).length <= 4096
  );
}

function publicView({
  serverId,
  provider,
  generation,
  revision,
  present,
  required,
}: CredentialView): CredentialView {
  return { serverId, provider, generation, revision, present, required };
}

function acknowledged(kind: "check" | "clear" | "set", present: boolean): Status | null {
  if (kind === "check") return null;
  if (kind === "clear") return "cleared";
  return present ? "replaced" : "saved";
}

function CredentialEditor({ field, manage, labels, read, write }: CredentialFieldProps) {
  const [current, setCurrent] = useState(() => publicView(field));
  const [status, setStatus] = useState<Status | null>(null);
  const pending = useRef(false);
  const input = useRef<HTMLInputElement | null>(null);
  const bind = useCallback((node: HTMLInputElement | null) => {
    if (input.current) input.current.value = "";
    input.current = node;
  }, []);
  const busy = status === "saving" || status === "checking";
  const blocked = busy || status === "failed";
  const update = useCallback(
    async (kind: "set" | "clear" | "check") => {
      if (!manage || pending.current || (status === "failed" && kind !== "check")) return;
      const value = input.current?.value ?? "";
      if (input.current) input.current.value = "";
      if (kind === "set" && !validInput(value)) {
        setStatus("invalid");
        return;
      }
      pending.current = true;
      setStatus(kind === "check" ? "checking" : "saving");
      try {
        let next: CredentialView;
        if (kind === "check") next = await read(current);
        else {
          const change: CredentialChange =
            kind === "clear"
              ? { ...current, field: "apiKey", kind }
              : { ...current, field: "apiKey", kind, value };
          next = await write(change);
          if (next.revision === current.revision || next.present !== (kind === "set"))
            throw new Error();
        }
        if (!sameOwner(current, next) || !next.revision) throw new Error();
        setCurrent(publicView(next));
        setStatus(acknowledged(kind, current.present));
      } catch {
        setStatus("failed");
      } finally {
        pending.current = false;
      }
    },
    [current, manage, read, status, write],
  );
  const submit = useCallback(
    (event: FormEvent) => {
      event.preventDefault();
      void update("set");
    },
    [update],
  );
  const clear = useCallback(() => void update("clear"), [update]);
  const check = useCallback(() => void update("check"), [update]);
  const missing = current.required ? labels.missing : labels.optional;
  return (
    <section aria-label={labels.label} className="grid min-w-0 gap-2">
      <p className="text-sm">{current.present ? labels.present : missing}</p>
      {manage ? (
        <form className="grid gap-2" onSubmit={submit}>
          <label className="grid gap-1 text-sm">
            {labels.label}
            <Input
              ref={bind}
              type="password"
              autoComplete="new-password"
              spellCheck={false}
              disabled={blocked}
            />
          </label>
          <div className="flex flex-wrap gap-2">
            <Button type="submit" disabled={blocked}>
              {current.present ? labels.replace : labels.save}
            </Button>
            {current.present ? (
              <Button type="button" variant="destructive" disabled={blocked} onClick={clear}>
                {labels.clear}
              </Button>
            ) : null}
            {status === "failed" ? (
              <Button type="button" variant="outline" onClick={check}>
                {labels.check}
              </Button>
            ) : null}
          </div>
        </form>
      ) : null}
      {status === "failed" || status === "invalid" ? (
        <p role="alert" className="text-sm text-destructive">
          {labels[status]}
        </p>
      ) : (
        <p role="status" className="text-sm">
          {status ? labels[status] : null}
        </p>
      )}
    </section>
  );
}
