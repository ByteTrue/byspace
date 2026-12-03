import { describe, expect, it } from "vitest";
import type { ProviderSelectorProvider } from "@/provider-selection/provider-selection";
import {
  AGENT_SHEET_HOME,
  resolveAgentSheetEscape,
  resolveModelSheetOpening,
} from "./model-sheet-flow";

function provider(id: string, label: string): ProviderSelectorProvider {
  return { id, label, modelSelection: { kind: "models", rows: [] } };
}

const codex = provider("codex", "Codex");
const claude = provider("claude", "Claude Code");

describe("agent settings sheet Escape", () => {
  it("clears a search before it leaves the page", () => {
    expect(resolveAgentSheetEscape({ page: { kind: "model" }, query: "opus" })).toBe("clearQuery");
  });

  it("returns from a page to home", () => {
    expect(resolveAgentSheetEscape({ page: { kind: "model" }, query: "" })).toBe("home");
    expect(
      resolveAgentSheetEscape({ page: { kind: "select", controlId: "feature-branch" }, query: "" }),
    ).toBe("home");
  });

  it("closes the sheet from home", () => {
    expect(resolveAgentSheetEscape({ page: AGENT_SHEET_HOME, query: "" })).toBe("close");
  });
});

describe("model sheet opening", () => {
  it("starts drafts at providers even when only one provider is available", () => {
    expect(
      resolveModelSheetOpening({
        canSwitchProvider: true,
        providers: [codex],
        selectedProvider: "codex",
      }),
    ).toEqual({ kind: "all" });
  });

  it("opens a running agent directly at its fixed provider", () => {
    expect(
      resolveModelSheetOpening({
        canSwitchProvider: false,
        providers: [claude, codex],
        selectedProvider: "codex",
      }),
    ).toEqual({ kind: "provider", providerId: "codex", providerLabel: "Codex" });
  });

  it("falls back to the only provider while live state catches up", () => {
    expect(
      resolveModelSheetOpening({
        canSwitchProvider: false,
        providers: [codex],
        selectedProvider: "",
      }),
    ).toEqual({ kind: "provider", providerId: "codex", providerLabel: "Codex" });
  });
});
