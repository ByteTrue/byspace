import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { ProjectSuggestionList } from "./project-suggestions";

// Do not request folder icons or mount the real suggestion controller.
vi.mock("./folder-project-icon", () => ({ FolderProjectIcon: () => null }));
afterEach(cleanup);

it("names duplicate switches by their visible paths and keeps selection on reorder", async () => {
  const north = "C:/example/north/Atlas";
  const south = "C:/example/south/Atlas";
  const toggle = vi.fn();
  function list(paths: string[], selected?: string) {
    const rows = paths.map((rootPath) => ({
      suggestion: {
        rootPath,
        displayName: "Atlas",
        sessionCount: 1,
        providerIds: [],
        lastActivityAt: "2026-10-30T12:00:00.000Z",
      },
      checked: rootPath === selected,
      addFailure: undefined,
    }));
    function buildSuggestions() {
      return {
        list: { status: "ready" as const, rows, isReading: false, isAdding: false, toggle },
        checkedCount: selected ? 1 : 0,
        isAdding: false,
        addChecked: async () => {
          throw new Error("Unexpected add");
        },
      };
    }
    return <ProjectSuggestionList serverId="sample" suggestions={buildSuggestions()} />;
  }
  const view = render(list([north]));
  expect(screen.getByRole("switch", { name: "Atlas" })).toBeTruthy();
  view.rerender(list([north, south]));
  const switches = () => screen.getAllByRole("switch");
  expect(switches().map((el) => el.getAttribute("aria-label"))).toEqual([
    `Atlas (${north})`,
    `Atlas (${south})`,
  ]);
  await userEvent.click(screen.getByRole("switch", { name: `Atlas (${south})` }));
  expect(toggle).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ rootPath: south }));
  view.rerender(list([south, north], south));
  expect(
    switches().map((el) => [el.getAttribute("aria-label"), el.getAttribute("aria-checked")]),
  ).toEqual([
    [`Atlas (${south})`, "true"],
    [`Atlas (${north})`, "false"],
  ]);
  view.rerender(list([south], south));
  expect(screen.getByRole("switch", { name: "Atlas", checked: true })).toBeTruthy();
});
