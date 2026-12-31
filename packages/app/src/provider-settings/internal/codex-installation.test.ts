import { describe, expect, it } from "vitest";
import type { ProviderSnapshotEntry } from "@getpaseo/protocol/agent-types";
import { readProviderStatus } from "./provider-status";
import { readRowSummary } from "./row-summary";
import { readShownInstallation, readShownModels } from "./detail-sections";
import { updateCheckQuery } from "./installation-answers";

const installed = {
  status: "ready",
  installation: {
    inspection: { status: "installed", version: "0.180.0" },
    canUpdate: false,
  },
} as const;
const blocked: ProviderSnapshotEntry = {
  provider: "codex",
  label: "Codex",
  enabled: true,
  status: "unavailable",
  error: "Disabled or unsupported Codex configuration",
  modes: [],
  models: [],
};
const subject = {
  provider: "codex",
  serverId: "local",
  supported: true,
  entry: blocked,
};

describe("Codex installation and runtime state", () => {
  it.each([false, true])("keeps the installed version while blocked (enabled=%s)", (enabled) => {
    const entry = { ...blocked, enabled };
    expect(
      readRowSummary(entry, {
        state: installed,
        updates: { status: "hidden" },
        action: undefined,
      }),
    ).toEqual(
      enabled
        ? { kind: "failing", message: "Unsupported Codex configuration" }
        : { kind: "disabled" },
    );
    expect(
      readShownInstallation({
        entry,
        installation: installed,
        installGuide: null,
      }),
    ).toEqual(installed);
    expect(
      readProviderStatus({
        entry,
        installation: installed,
        checking: false,
        removing: false,
        missingSecret: null,
      }),
    ).toEqual(
      enabled
        ? { kind: "unavailable", error: "Unsupported Codex configuration" }
        : { kind: "disabled" },
    );
    expect(readShownModels(entry, installed)).toBeNull();
  });
  it("does not add an update check on inspection or refresh", () => {
    for (const refresh of [false, true]) {
      expect(updateCheckQuery(subject, installed, { refresh }).enabled).toBe(false);
      expect(
        updateCheckQuery({ ...subject, entry: { ...blocked, status: "ready" } }, installed, {
          refresh,
        }).enabled,
      ).toBe(true);
    }
  });
  it("retains explicit missing CLI reports", () => {
    expect(
      readRowSummary(
        { ...blocked, enabled: false },
        {
          state: {
            status: "ready",
            installation: { inspection: { status: "not_installed" } },
          },
          updates: { status: "hidden" },
          action: undefined,
        },
      ),
    ).toEqual({ kind: "notInstalled" });
  });
});
