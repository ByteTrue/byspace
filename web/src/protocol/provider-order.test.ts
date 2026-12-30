import { expect, it } from "vitest";
import { MutableDaemonConfigPatchSchema } from "./messages";

it("accepts a provider order independently of overrides and rejects empty IDs", () => {
  const patch = { providerOrder: ["codex", "claude"] };
  expect(MutableDaemonConfigPatchSchema.parse(patch)).toEqual(patch);
  expect(MutableDaemonConfigPatchSchema.safeParse({ providerOrder: [""] }).success).toBe(false);
});
