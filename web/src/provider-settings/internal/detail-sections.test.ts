import { describe, expect, it } from "vitest";
import { readDetailSections, readProviderDetailSections } from "./detail-sections";

describe("readProviderDetailSections", () => {
  it("shows models and terminal for an enabled installed hook provider", () => {
    expect(
      readProviderDetailSections({
        provider: "claude",
        enabled: true,
        status: "ready",
        notInstalled: false,
      }),
    ).toEqual({
      discoveredModels: true,
      customModels: true,
      terminal: true,
    });
  });

  it("hides models when disabled while keeping terminal integration", () => {
    expect(
      readProviderDetailSections({
        provider: "claude",
        enabled: false,
        status: "ready",
        notInstalled: false,
      }),
    ).toEqual({
      discoveredModels: false,
      customModels: false,
      terminal: true,
    });
  });

  it("hides everything when unavailable", () => {
    expect(
      readProviderDetailSections({
        provider: "claude",
        enabled: true,
        status: "unavailable",
        notInstalled: false,
      }),
    ).toEqual({
      discoveredModels: false,
      customModels: false,
      terminal: false,
    });
  });
});

describe("readDetailSections", () => {
  it("shows discovered models and diagnostics for an enabled ready provider", () => {
    expect(
      readDetailSections({
        status: "ready",
        enabled: true,
        hasInstallGuide: false,
        hasCustomModels: false,
        canRemove: false,
      }),
    ).toEqual({
      statusCheck: false,
      installGuide: false,
      models: true,
      discoveredModels: true,
      diagnostics: true,
      remove: false,
    });
  });

  it("shows install guide and status check when unavailable", () => {
    expect(
      readDetailSections({
        status: "unavailable",
        enabled: true,
        hasInstallGuide: true,
        hasCustomModels: false,
        canRemove: true,
      }),
    ).toEqual({
      statusCheck: true,
      installGuide: true,
      models: false,
      discoveredModels: false,
      diagnostics: false,
      remove: true,
    });
  });
});

it("keeps retained models visible with a retry after a failed check", () => {
  expect(
    readDetailSections({
      status: "error",
      enabled: true,
      hasRetainedModels: true,
      hasInstallGuide: false,
      hasCustomModels: false,
      canRemove: false,
    }),
  ).toEqual({
    statusCheck: true,
    installGuide: false,
    models: true,
    discoveredModels: true,
    diagnostics: true,
    remove: false,
  });
});
