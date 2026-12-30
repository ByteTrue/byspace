import { describe, expect, it } from "vitest";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { readRowSummary } from "./row-summary";

const t = (key: string, values?: Record<string, unknown>) => {
  if (key === "settings.providers.models.many") return `${values?.count} models`;
  if (key === "settings.providers.models.one") return "1 model";
  return key;
};

function makeEntry(overrides: Partial<ProviderSnapshotEntry> = {}): ProviderSnapshotEntry {
  return {
    provider: "claude",
    status: "ready",
    enabled: true,
    ...overrides,
  };
}

describe("readRowSummary", () => {
  it("reports disabled when provider is disabled", () => {
    expect(readRowSummary({ entry: makeEntry({ enabled: false }), t })).toEqual({
      text: "settings.providers.statuses.disabled",
      tone: "muted",
    });
  });

  it("reports model count when ready", () => {
    expect(
      readRowSummary({
        entry: makeEntry({
          models: [
            { provider: "claude", id: "sonnet", label: "Sonnet" },
            { provider: "claude", id: "opus", label: "Opus" },
          ],
        }),
        t,
      }),
    ).toEqual({
      text: "2 models",
      tone: "muted",
    });
  });

  it("reports error in danger tone", () => {
    expect(
      readRowSummary({
        entry: makeEntry({ status: "error", error: "Auth token expired" }),
        t,
      }),
    ).toEqual({
      text: "Auth token expired",
      tone: "danger",
    });
  });
});

it("does not advertise stale models as available", () => {
  expect(
    readRowSummary({
      entry: makeEntry({
        modelsStale: true,
        models: [{ provider: "claude", id: "old", label: "Old" }],
      }),
      t,
    }),
  ).toEqual({ text: "settings.providers.list.stale", tone: "warning" });
});
