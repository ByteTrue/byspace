import type { ConnectAppId } from "./connect-apps";

const LABELS: Record<ConnectAppId, string> = {
  claude: "C",
  chatgpt: "G",
  poke: "P",
  grok: "G",
  "claude-code": "C",
  codex: "X",
  cursor: "C",
  openclaw: "O",
  hermes: "H",
  other: "M",
};

export function ConnectAppIcon({ id }: { id: ConnectAppId }) {
  return (
    <span
      aria-hidden="true"
      className="flex size-6 items-center justify-center rounded-md border border-border bg-muted text-xs font-semibold"
    >
      {LABELS[id]}
    </span>
  );
}
