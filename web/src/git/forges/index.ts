import type { AppForgeLogicModule, ForgeSpecificEnvelope } from "@/git/app-forge-module";
import { codebergForgeLogic } from "./codeberg";
import { forgejoForgeLogic } from "./forgejo";
import { giteaForgeLogic } from "./gitea";
import { githubForgeLogic } from "./github";
import { gitlabForgeLogic } from "./gitlab";

/**
 * Pure logic registry. Import this (never the view registry) from URL builders,
 * merge-capability, and native-check derivations so those paths — and the
 * Node-based e2e harness that transitively imports them — stay free of the
 * app rendering stack (React components and icons).
 */
export const APP_FORGE_LOGIC_MODULES: readonly AppForgeLogicModule[] = [
  githubForgeLogic,
  gitlabForgeLogic,
  giteaForgeLogic,
  forgejoForgeLogic,
  codebergForgeLogic,
];

export function getAppForgeLogicModule(id: string): AppForgeLogicModule | null {
  return APP_FORGE_LOGIC_MODULES.find((module) => module.id === id) ?? null;
}

export function parseAppForgeFacts(facts: unknown): ForgeSpecificEnvelope | null {
  for (const module of APP_FORGE_LOGIC_MODULES) {
    const parsed = module.facts?.parse(facts);
    if (parsed) {
      return parsed;
    }
  }
  return null;
}
