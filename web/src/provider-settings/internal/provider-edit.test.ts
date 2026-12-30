import { expect, it } from "vitest";
import { providerEdit, type ProviderTarget } from "./provider-edit";

const target: ProviderTarget = {
  serverId: "host-a",
  provider: "work",
  label: "Work",
  source: "custom",
  revision: "one",
  registered: new Set(["codex", "claude"]),
  listed: new Set(["codex-team"]),
  configured: {
    work: { extends: "codex", command: ["private"], env: { CODEX_HOME: "private" } },
    "codex-team-2": { enabled: false },
  },
};
it("duplicates the registered base without copying a command, state or hidden siblings", () => {
  expect(providerEdit(target, "duplicate", " Team ")).toEqual({
    serverId: "host-a",
    provider: "work",
    revision: "one",
    kind: "duplicate",
    id: "codex-team-3",
    patch: { providers: { "codex-team-3": { extends: "codex", label: "Team" } } },
  });
});

it("repairs a user ACP command without interpreting wrapper arguments or copying metadata", () => {
  const custom = { ...target, configured: { work: { extends: "acp", command: ["old", ""] } } };
  expect(providerEdit(custom, "duplicate", "Team")).toBeNull();
  expect(
    providerEdit(custom, "command", JSON.stringify(["tool", " spaced ", "--option", "a b"]))?.patch,
  ).toEqual({ providers: { work: { command: ["tool", " spaced ", "--option", "a b"] } } });
  for (const value of [[], ["x", " "], ["x", "\0"], ["x", 42], "tool"]) {
    expect(providerEdit(custom, "command", JSON.stringify(value))).toBeNull();
  }
  expect(providerEdit(target, "command", '["tool"]')).toBeNull();
  expect(
    providerEdit(
      { ...custom, provider: "agy", configured: { agy: { extends: "acp", command: ["agy"] } } },
      "command",
      '["tool"]',
    ),
  ).toBeNull();
});

it("renames only the selected configured entry, retaining its ID", () => {
  expect(providerEdit(target, "rename", "  Display  ")?.patch).toEqual({
    providers: { work: { label: "Display" } },
  });
  expect(providerEdit({ ...target, configured: null }, "rename", "Other")).toBeNull();
  expect(providerEdit({ ...target, source: "builtin" }, "remove", "")).toBeNull();
  expect(providerEdit(target, "remove", "")?.patch).toEqual({ removeProviders: ["work"] });
});
