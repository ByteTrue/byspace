import { describe, expect, test } from "vitest";

import {
  buildDraftInitialValues,
  filterChiefProviders,
  shouldAllowEmptyDraftText,
  validateDraftSubmission,
} from "./workspace-tab-core";

const baseComposerState = {
  providerDefinitions: [{ id: "codewhale" }],
  selectedProvider: "codewhale",
  isModelLoading: false,
  effectiveModelId: "",
  availableModels: [],
};

function validate(overrides = {}) {
  return validateDraftSubmission({
    text: "hello",
    allowsEmptyAutoSubmit: false,
    composerState: baseComposerState,
    autoSubmitConfig: null,
    workspaceDirectory: "/tmp/project",
    hasConnection: true,
    ...overrides,
  });
}

describe("workspace draft agent model validation", () => {
  test("allows a ready provider with no models to submit without a selected model", () => {
    expect(validate({})).toBeNull();
  });

  test("distinguishes a loading workspace catalog from a confirmed empty one", () => {
    const composerState = {
      ...baseComposerState,
      providerDefinitions: [],
      selectedProvider: "mock",
      effectiveModelId: "one-minute-stream",
    };
    expect(validate({ composerState })).toBe("No available providers on the selected host");
    expect(validate({ composerState: { ...composerState, isModelLoading: true } })).toBe(
      "Model defaults are still loading",
    );
  });

  test("keeps waiting while model defaults are loading", () => {
    expect(
      validate({
        composerState: {
          ...baseComposerState,
          isModelLoading: true,
        },
      }),
    ).toBe("Model defaults are still loading");
  });

  test("still requires a selected model when the provider exposes models", () => {
    expect(
      validate({
        composerState: {
          ...baseComposerState,
          availableModels: [{ id: "deepseek/deepseek-v4-pro" }],
        },
      }),
    ).toBe("No model is available for the selected provider");
  });
});

describe("workspace draft empty text readiness", () => {
  test("allows attachment-only retries after a fork draft create fails", () => {
    expect(
      shouldAllowEmptyDraftText({
        allowsEmptyAutoSubmit: false,
        attachments: [{ kind: "chat_history" }],
      }),
    ).toBe(true);
  });

  test("still rejects empty drafts with no auto-submit and no attachments", () => {
    expect(
      shouldAllowEmptyDraftText({
        allowsEmptyAutoSubmit: false,
        attachments: [],
      }),
    ).toBe(false);
  });
});

describe("buildDraftInitialValues", () => {
  test("returns undefined without initial setup or Chief defaults", () => {
    expect(buildDraftInitialValues({ initialSetup: null })).toBeUndefined();
  });

  test("seeds the Chief model selection for the Home workspace", () => {
    expect(
      buildDraftInitialValues({
        initialSetup: null,
        chiefDefaults: {
          provider: "pi",
          model: "openai/gpt-5.3-codex",
          thinkingOptionId: "xhigh",
          modeId: "full-access",
        },
      }),
    ).toEqual({
      provider: "pi",
      modeId: "full-access",
      model: "openai/gpt-5.3-codex",
      thinkingOptionId: "xhigh",
    });
  });

  test("lets explicit draft setup override the Chief defaults", () => {
    expect(
      buildDraftInitialValues({
        initialSetup: {
          cwd: "/tmp",
          provider: "opencode",
          modeId: "build",
          model: "custom-model",
          thinkingOptionId: "high",
          featureValues: {},
        },
        chiefDefaults: {
          provider: "pi",
          model: "openai/gpt-5.3-codex",
          thinkingOptionId: "xhigh",
          modeId: "full-access",
        },
      }),
    ).toEqual({
      provider: "opencode",
      modeId: "build",
      model: "custom-model",
      thinkingOptionId: "high",
    });
  });
});

describe("filterChiefProviders", () => {
  test("keeps every provider outside the Chief workspace", () => {
    const items = [
      { id: "claude", supportsChief: false },
      { id: "pi", supportsChief: true },
    ];
    expect(filterChiefProviders(items, { chiefHomeWorkspace: false })).toEqual(items);
  });

  test("keeps only declared chief-capable providers in the Chief workspace", () => {
    const items = [
      { id: "pi", supportsChief: true },
      { id: "chief-opencode", supportsChief: true },
      { id: "claude", supportsChief: false },
      { id: "opencode" },
      { id: "unknown" },
    ];
    expect(filterChiefProviders(items, { chiefHomeWorkspace: true })).toEqual([
      { id: "pi", supportsChief: true },
      { id: "chief-opencode", supportsChief: true },
    ]);
  });
});
