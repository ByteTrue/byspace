import { expect, it } from "vitest";
import { orderedProviders, moveProvider } from "./provider-order";

it("orders visible rows and keeps absent IDs in their slots when saving a move", () => {
  const rows = [
    { provider: "claude", enabled: false },
    { provider: "codex", enabled: true },
    { provider: "pi", enabled: true },
  ];
  const saved = ["pi", "absent", "claude"];
  const ordered = orderedProviders(rows, saved);
  expect(ordered).toEqual([rows[2], rows[0], rows[1]]);
  expect(moveProvider(ordered, saved, "claude", -1)).toEqual(["claude", "absent", "pi", "codex"]);
  expect(moveProvider(ordered, saved, "pi", -1)).toBeNull();
});

it("uses stable IDs for new custom entries even if the Host map arrives in a different order", () => {
  const entries = [
    { provider: "pi", source: "builtin" },
    { provider: "z", source: "custom" },
    { provider: "a", source: "custom" },
  ];
  expect(orderedProviders(entries, []).map((row) => row.provider)).toEqual(["pi", "a", "z"]);
});
