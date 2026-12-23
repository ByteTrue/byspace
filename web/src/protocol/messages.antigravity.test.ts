import { expect, test } from "vitest";
import { ProviderSnapshotEntrySchema } from "./messages";

test("Antigravity mode tiers survive catalog decoding independently of warning color", () => {
  const modes = [
    {
      id: "plan",
      label: "Plan",
      permissionTier: "safe",
      colorTier: "safe",
      icon: "ShieldEllipsis",
      isUnattended: false,
    },
    {
      id: "auto",
      label: "Auto",
      permissionTier: "dangerous",
      icon: "ShieldAlert",
      isUnattended: false,
    },
    {
      id: "full-access",
      label: "Full access",
      permissionTier: "dangerous",
      colorTier: "dangerous",
      icon: "ShieldOff",
      isUnattended: true,
    },
  ];
  const entry = ProviderSnapshotEntrySchema.parse({
    provider: "antigravity",
    label: "Antigravity",
    status: "ready",
    modes,
  });
  expect(entry.modes).toEqual(modes);
});
