import { expect, test } from "vitest";
import {
  MutableDaemonConfigSchema,
  MutableDaemonConfigPatchSchema,
  ProviderSnapshotEntrySchema,
} from "./messages.js";

test("display-only profile labels are optional and never carry a path", () => {
  const entry = { provider: "codex", status: "ready" };
  expect(ProviderSnapshotEntrySchema.parse(entry)).not.toHaveProperty("codexProfile");
  for (const codexProfile of ["managed-default", "managed-instance"]) {
    expect(ProviderSnapshotEntrySchema.parse({ ...entry, codexProfile }).codexProfile).toBe(
      codexProfile,
    );
  }
  expect(ProviderSnapshotEntrySchema.safeParse({ ...entry, codexProfile: "custom" }).success).toBe(
    false,
  );
});

test("usage policy is read-only and older hosts can omit it", () => {
  const mcp = { injectIntoAgents: false };
  const usage = { enabled: true, sourcePolicy: "explicit" };
  expect(MutableDaemonConfigSchema.parse({ mcp, usage }).usage).toEqual(usage);
  expect(MutableDaemonConfigSchema.parse({ mcp, usage: { enabled: true } }).usage).toEqual({
    enabled: true,
  });
  expect(MutableDaemonConfigPatchSchema.parse({ usage }).usage).toEqual({ enabled: true });
});
