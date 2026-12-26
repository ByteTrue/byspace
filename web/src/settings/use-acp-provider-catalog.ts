import { useCallback, useState } from "react";
import { ACP_PROVIDER_ICON_SVGS } from "@/widgets/acp-provider-icons";
import type { MutableDaemonConfigPatch } from "@/protocol/messages";
import {
  ACP_PROVIDER_CATALOG,
  type AcpProviderCatalogEntry,
} from "@/settings/acp-provider-catalog";

export type AcpProviderCatalogItem = AcpProviderCatalogEntry;

// These launch the host's CLI on PATH. The vendored directory's binary versions don't apply.
const localPresets: AcpProviderCatalogItem[] = [
  {
    id: "agy",
    title: "Antigravity",
    description: "Google Antigravity CLI (agy acp)",
    summaryKey: "providerCatalog.antigravity.summary",
    iconSvg: ACP_PROVIDER_ICON_SVGS.agy,
    installLink: "https://antigravity.google/docs/getting-started?tab=cli",
    command: ["agy", "acp"],
  },
  {
    id: "muse",
    title: "Muse Code",
    description: "Meta Muse Code native MSP agent",
    iconSvg: null,
    installLink: "https://dev.meta.ai/docs/muse-code",
    extends: "muse",
    command: ["muse"],
  },
  {
    id: "omp",
    title: "Oh My Pi",
    description: "Oh My Pi native JSONL RPC coding agent",
    iconSvg: null,
    installLink: "https://github.com/can1357/oh-my-pi",
    extends: "omp",
    command: ["omp", "--mode", "rpc-ui"],
  },
];

const catalog = [...ACP_PROVIDER_CATALOG, ...localPresets].sort((a, b) =>
  a.title.localeCompare(b.title),
);

export function getAcpProviderCatalog(): AcpProviderCatalogItem[] {
  return catalog;
}

// A newly saved or disabled provider may be absent from the runtime snapshot.
export function configuredCatalogIds(
  config: { providers?: Record<string, unknown> } | null,
  entries: readonly { provider: string }[] | undefined,
): ReadonlySet<string> | null {
  if (!config || !entries) return null;
  return new Set([
    ...Object.keys(config.providers ?? {}),
    ...entries.map((entry) => entry.provider),
  ]);
}

export function buildAcpProviderConfigPatch(
  entry: AcpProviderCatalogItem,
): MutableDaemonConfigPatch {
  return {
    providers: {
      [entry.id]: {
        extends: entry.extends ?? "acp",
        label: entry.title,
        description: entry.description,
        command: [...entry.command],
        env: entry.env ? { ...entry.env } : {},
        ...(entry.params ? { params: { ...entry.params } } : {}),
      },
    },
  };
}

export function useAcpProviderCatalog() {
  const [entries] = useState(getAcpProviderCatalog);
  const refetch = useCallback(async () => entries, [entries]);
  return { entries, loading: false, error: null, refetch };
}
