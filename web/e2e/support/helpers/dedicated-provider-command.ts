import { accessSync, constants, realpathSync, statSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const providerLabels = {
  copilot: "GitHub Copilot CLI",
  cursor: "Cursor",
  kimi: "Kimi Code CLI",
  kiro: "Kiro CLI",
  traecli: "TRAE CLI",
  omp: "Oh My Pi",
  muse: "Muse Code",
};
export type Provider = keyof typeof providerLabels;

const presetBinaries: Record<Provider, string> = {
  copilot: "copilot",
  cursor: "cursor-agent",
  kimi: "kimi",
  kiro: "kiro-cli",
  traecli: "traecli",
  omp: "omp",
  muse: "muse",
};

const presetPrefixes: Record<Provider, readonly string[]> = {
  copilot: ["--acp"],
  cursor: ["acp"],
  kimi: ["acp"],
  kiro: ["acp"],
  traecli: ["acp", "serve"],
  omp: ["--mode", "rpc-ui"],
  muse: [],
};

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function validateCommand(value: unknown): string[] {
  if (!Array.isArray(value) || value.length === 0) throw new Error("Missing command argv");
  const command: string[] = [];
  for (const arg of value) {
    if (typeof arg !== "string" || !arg.trim() || arg.includes("\0")) {
      throw new Error("Every command argument must be a nonblank string without NUL");
    }
    command.push(arg);
  }
  return command;
}

export function validateFixtureFile(file: string, executable: boolean): string {
  if (!path.isAbsolute(file)) throw new Error(`Fixture path must be absolute: ${file}`);
  const resolved = realpathSync(file);
  if (!statSync(resolved).isFile()) throw new Error(`Fixture path must be a file: ${file}`);
  accessSync(resolved, executable ? constants.R_OK | constants.X_OK : constants.R_OK);
  return resolved;
}

export function dedicatedFiles(provider: Provider): string[] {
  const native = provider === "omp" || provider === "muse";
  const fixture = native ? "native-provider-catalog.mjs" : "dedicated-acp-controls.mjs";
  return [
    validateFixtureFile(process.execPath, true),
    validateFixtureFile(
      fileURLToPath(new URL(`../../fixtures/${fixture}`, import.meta.url)),
      false,
    ),
  ];
}

interface BindOptions {
  provider: Provider;
  preset: unknown;
  scenario?: string;
}

// Called before forwarding a config write, not after the daemon has probed the provider.
export function bindDedicatedProvider({ provider, preset, scenario = "success" }: BindOptions) {
  if (!isRecord(preset)) throw new Error("Invalid dedicated provider preset");
  const original = validateCommand(preset.command);
  const native = provider === "omp" || provider === "muse";
  const expectedBase = native ? provider : "acp";
  if (preset.extends !== expectedBase || preset.label !== providerLabels[provider]) {
    throw new Error(`Wrong preset shape for ${provider}`);
  }
  if (original[0] !== presetBinaries[provider])
    throw new Error(`Wrong preset command for ${provider}`);
  if (presetPrefixes[provider].some((arg, index) => original[index + 1] !== arg)) {
    throw new Error(`Wrong preset arguments for ${provider}`);
  }
  if (!["success", "reject", "old-cli"].includes(scenario))
    throw new Error("Invalid fixture scenario");
  const command = validateCommand([
    ...dedicatedFiles(provider),
    "--byspace-fixture",
    provider,
    scenario,
    "--",
    ...original.slice(1),
  ]);
  return { ...preset, command };
}
