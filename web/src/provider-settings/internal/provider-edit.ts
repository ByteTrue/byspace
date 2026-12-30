import type { MutableDaemonConfigPatch } from "@/protocol/messages";
import { getAcpProviderCatalog } from "@/settings/use-acp-provider-catalog";

export interface ProviderTarget {
  serverId: string;
  provider: string;
  label: string;
  source: string;
  /** Opaque Host revision captured when opening the editor. */
  revision: string;
  /** Registered adapter IDs eligible as bases on this Host. */
  registered: ReadonlySet<string>;
  listed: ReadonlySet<string>;
  configured: Readonly<Record<string, Readonly<Record<string, unknown>>>> | null;
}

const catalogIds = new Set(getAcpProviderCatalog().map(({ id }) => id));

export function duplicateBase(target: ProviderTarget): string | null {
  const { provider, configured, registered } = target;
  if (!configured) return null;
  const seen = new Set<string>();
  let id = provider;
  while (!seen.has(id)) {
    seen.add(id);
    const base: unknown = Object.hasOwn(configured, id) ? configured[id].extends : undefined;
    if (base === undefined || base === id) return registered.has(id) && id !== "acp" ? id : null;
    if (typeof base !== "string" || base === "acp") return null;
    id = base;
  }
  return null;
}

function copyId(target: ProviderTarget, base: string, label: string) {
  const slug =
    label
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-|-$/g, "") || "copy";
  const stem = slug.startsWith(base + "-") ? slug : base + "-" + slug;
  let id = stem;
  for (
    let n = 2;
    target.listed.has(id) ||
    target.registered.has(id) ||
    catalogIds.has(id) ||
    Object.hasOwn(target.configured ?? {}, id);
    n++
  )
    id = stem + "-" + n;
  return id;
}

export function savedCommand({ configured, provider, source }: ProviderTarget): string | null {
  const entry = configured?.[provider];
  if (
    source !== "custom" ||
    catalogIds.has(provider) ||
    entry?.extends !== "acp" ||
    !Object.hasOwn(entry, "command")
  )
    return null;
  const value = entry.command;
  return JSON.stringify(typeof value === "string" ? [value] : value) ?? "[]";
}

function parseCommand(input: string): string[] | null {
  try {
    const argv: unknown = JSON.parse(input);
    if (
      Array.isArray(argv) &&
      argv.length > 0 &&
      argv.every((arg) => typeof arg === "string" && arg.trim() && !arg.includes("\0"))
    )
      return argv;
  } catch {
    return null;
  }
  return null;
}

export type ProviderEditKind = "duplicate" | "command" | "rename" | "remove";
export function canEdit(target: ProviderTarget, kind: ProviderEditKind) {
  const { configured, provider, revision } = target;
  if (!configured || !revision) return false;
  if (kind === "duplicate") return duplicateBase(target) !== null;
  if (kind === "command") return savedCommand(target) !== null;
  return (
    target.source === "custom" &&
    Object.hasOwn(configured, provider) &&
    Boolean(configured[provider].extends || catalogIds.has(provider))
  );
}
export interface ProviderMutation {
  serverId: string;
  provider: string;
  revision: string;
  kind: ProviderEditKind;
  id: string;
  patch: MutableDaemonConfigPatch;
}
export function providerEdit(
  target: ProviderTarget,
  kind: ProviderEditKind,
  input: string,
): ProviderMutation | null {
  const { serverId, provider, revision } = target;
  if (!canEdit(target, kind)) return null;
  if (kind === "remove")
    return {
      serverId,
      provider,
      revision,
      kind,
      id: provider,
      patch: { removeProviders: [provider] },
    };
  if (kind === "command") {
    const command = parseCommand(input);
    if (!command) return null;
    return {
      serverId,
      provider,
      revision,
      kind,
      id: provider,
      patch: { providers: { [provider]: { command } } },
    };
  }
  const label = input.trim();
  if (!label || label.includes("\0")) return null;
  if (kind === "rename")
    return {
      serverId,
      provider,
      revision,
      kind,
      id: provider,
      patch: { providers: { [provider]: { label } } },
    };
  const base = duplicateBase(target);
  if (!base) return null;
  const id = copyId(target, base, label);
  return {
    serverId,
    provider,
    revision,
    kind,
    id,
    patch: { providers: { [id]: { extends: base, label } } },
  };
}
