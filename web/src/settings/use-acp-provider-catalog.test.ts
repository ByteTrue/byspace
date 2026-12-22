import { describe, expect, it } from "vitest";
import { ACP_PROVIDER_CATALOG } from "@/settings/acp-provider-catalog";
import { BUILTIN_PROVIDER_IDS } from "@/protocol/provider-manifest";
import {
  buildAcpProviderConfigPatch,
  getAcpProviderCatalog,
  configuredCatalogIds,
} from "./use-acp-provider-catalog";

function findProvider(id: string) {
  const entry = getAcpProviderCatalog().find((provider) => provider.id === id);
  if (!entry) throw new Error(`Missing ACP provider catalog entry: ${id}`);
  return entry;
}

describe("configuredCatalogIds", () => {
  it("reserves IDs from config and the runtime snapshot, including disabled providers", () => {
    const config = { providers: { agy: { command: ["custom"], enabled: false } } };
    const entries = [{ provider: "muse-code" }];
    expect(configuredCatalogIds(config, entries)).toEqual(new Set(["agy", "muse-code"]));
    expect(configuredCatalogIds(null, entries)).toBeNull();
    expect(configuredCatalogIds(config, undefined)).toBeNull();
  });
});

describe("buildAcpProviderConfigPatch", () => {
  it("maps a preset to a generic ACP provider without enabling anything eagerly", () => {
    expect(buildAcpProviderConfigPatch(findProvider("amp-acp"))).toEqual({
      providers: {
        "amp-acp": {
          extends: "acp",
          label: "Amp",
          description: "ACP wrapper for Amp - the frontier coding agent",
          command: ["amp-acp"],
          env: {},
        },
      },
    });
  });

  it("offers Goose as an opt-in ACP preset without changing defaults", () => {
    expect(findProvider("goose")).toMatchObject({
      id: "goose",
      title: "goose",
      command: ["goose", "acp"],
    });
    expect(buildAcpProviderConfigPatch(findProvider("goose"))).toEqual({
      providers: {
        goose: {
          extends: "acp",
          label: "goose",
          description: expect.any(String),
          command: ["goose", "acp"],
          env: {},
        },
      },
    });
  });

  it("preserves pinned env and params", () => {
    expect(
      buildAcpProviderConfigPatch(findProvider("factory-droid")).providers?.["factory-droid"]
        ?.command,
    ).toEqual(["npx", "-y", "droid@1.20.0", "exec", "--output-format", "acp-daemon"]);
    expect(buildAcpProviderConfigPatch(findProvider("auggie")).providers?.auggie?.env).toEqual({
      AUGMENT_DISABLE_AUTO_UPDATE: "1",
    });
    expect(
      buildAcpProviderConfigPatch(findProvider("factory-droid")).providers?.["factory-droid"]
        ?.params,
    ).toEqual({
      supportsMcpServers: false,
    });
  });

  it.each(["fx", "goose", "hoplite"])("uses declarative ACP for former bundled preset %s", (id) => {
    const entry = findProvider(id);
    expect(buildAcpProviderConfigPatch(entry).providers?.[id]).toMatchObject({
      extends: "acp",
      command: [...entry.command],
    });
    expect("bundledProvider" in entry).toBe(false);
  });

  it.each([
    { id: "agy", label: "Antigravity", extends: "acp", command: ["agy", "acp"], env: {} },
    {
      id: "muse",
      label: "Muse Code",
      command: ["muse"],
      env: {},
      extends: "muse",
    },
  ])(
    "serializes only the selected local preset $id",
    ({ id, label, command, env, extends: base }) => {
      const patch = buildAcpProviderConfigPatch(findProvider(id));
      expect(JSON.parse(JSON.stringify(patch))).toEqual({
        providers: {
          [id]: { extends: base, label, description: expect.any(String), command, env },
        },
      });
    },
  );

  it.each([
    { id: "omp", label: "Oh My Pi", command: ["omp", "--mode", "rpc-ui"] },
    { id: "muse", label: "Muse Code", command: ["muse"] },
  ])("configures $label with its native protocol", ({ id, label, command }) => {
    const entry = findProvider(id);
    expect(entry).toMatchObject({ id, title: label, extends: id, command });
    expect(buildAcpProviderConfigPatch(entry).providers?.[id]).toMatchObject({
      extends: id,
      label,
      command,
    });
  });

  it.each([
    { id: "fx", command: ["fx", "acp"] },
    { id: "hermes", command: ["hermes", "acp"] },
    { id: "hoplite", command: ["hoplite", "acp"] },
    { id: "mistral-vibe", command: ["vibe-acp"] },
  ])("adds only the selected optional integration $id", ({ id, command }) => {
    const patch = buildAcpProviderConfigPatch(findProvider(id));
    expect(Object.keys(patch.providers ?? {})).toEqual([id]);
    expect(patch.providers?.[id]).toMatchObject({ extends: "acp", command, env: {} });
    expect(BUILTIN_PROVIDER_IDS).toEqual(["claude", "codex", "opencode", "pi"]);
  });

  it("keeps the vendored presets and unique IDs in the combined catalog", () => {
    const catalog = getAcpProviderCatalog();
    expect(catalog).toEqual(expect.arrayContaining([...ACP_PROVIDER_CATALOG]));
    expect(new Set(catalog.map(({ id }) => id)).size).toBe(catalog.length);
  });
});
