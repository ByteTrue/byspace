import React from "react";
import { cleanup, render } from "@testing-library/react";
import type { WorkspaceLabelDefinition } from "@getpaseo/protocol/workspace-labels";
import { afterEach, expect, it } from "vitest";
import { HostWorkspaceLabelReplica } from "./internal/host-replica";
import { WorkspaceLabelChip } from "./chip";
import { selectWorkspaceLabelDefinitions } from "./index";

afterEach(cleanup);

const red = { name: "ΟΣ", color: "red" } as const;
const blue = { name: "ος", color: "blue" } as const;

function chips(
  labels: readonly WorkspaceLabelDefinition[],
  names: string[],
  displayLabels?: readonly WorkspaceLabelDefinition[],
) {
  const definitions = selectWorkspaceLabelDefinitions({
    hostsById: {
      local: { serverId: "local", labels, displayLabels, status: "offline", error: null },
    },
    serverId: "local",
    names,
  });
  const { container } = render(
    <>
      {definitions.map((label, index) => (
        <WorkspaceLabelChip key={index} label={label} />
      ))}
    </>,
  );
  return Array.from(
    container.querySelectorAll('[data-testid^="workspace-label-chip-"]'),
    (chip) => [chip.textContent, getComputedStyle(chip.firstElementChild!).color],
  );
}

it("resolves a unique key and preserves dotted I distinctions and assignment order", () => {
  expect(
    chips(
      [red, { name: "İstanbul", color: "blue" }, { name: "istanbul", color: "red" }],
      ["istanbul", "ος", "i\u0307stanbul", "missing"],
    ),
  ).toEqual([
    ["istanbul", "rgb(156, 66, 67)"],
    ["ΟΣ", "rgb(156, 66, 67)"],
    ["İstanbul", "rgb(57, 100, 158)"],
  ]);
});

it("keeps both legacy spellings in their own colors regardless of catalog order", () => {
  for (const catalog of [
    [red, blue],
    [blue, red],
  ]) {
    expect(chips(catalog, ["ΟΣ", "ος"])).toEqual([
      ["ΟΣ", "rgb(156, 66, 67)"],
      ["ος", "rgb(57, 100, 158)"],
    ]);
  }
});

it("keeps the original spelling neutral when neither colliding definition is exact", () => {
  expect(chips([red, blue, { name: "Other", color: "red" }], ["Ος", "other"])).toEqual([
    ["Ος", "rgb(102, 102, 102)"],
    ["Other", "rgb(156, 66, 67)"],
  ]);
});

it("retains passive snapshot colors through unrelated changes without changing picker data", () => {
  const replica = new HostWorkspaceLabelReplica();
  const sync = { generation: "test", headSeq: 1, removals: [] };
  replica.applyList({ requestId: "one", labels: [red, blue], sync: { ...sync, mode: "snapshot" } });
  expect(replica.readLabels()).toEqual([blue]);
  replica.applyList({
    requestId: "two",
    labels: [{ name: "Other", color: "red" }],
    sync: { ...sync, mode: "changes", headSeq: 2 },
  });
  expect(chips(replica.readLabels(), [red.name, blue.name], replica.displayLabels)).toEqual([
    [red.name, "rgb(156, 66, 67)"],
    [blue.name, "rgb(57, 100, 158)"],
  ]);
  replica.applyList({
    requestId: "three",
    labels: [blue],
    sync: { ...sync, mode: "snapshot", headSeq: 3 },
  });
  expect(chips(replica.readLabels(), [red.name], replica.displayLabels)).toEqual([
    [blue.name, "rgb(57, 100, 158)"],
  ]);
});
