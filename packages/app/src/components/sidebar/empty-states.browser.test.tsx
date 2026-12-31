import { userEvent } from "vitest/browser";
import React from "react";
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nextProvider } from "react-i18next";
import { i18n } from "@/i18n/i18next";
import { useSidebarViewStore } from "@/stores/sidebar-view-store";
import { SidebarFilterEmptyState, SidebarProjectEmptyState } from "./empty-states";

// App sources compile against the classic JSX runtime, which expects React on the global.
beforeEach(() => vi.stubGlobal("React", React));

afterEach(() => {
  cleanup();
  useSidebarViewStore.getState().clearLabelFilter();
  useSidebarViewStore.getState().clearProjectFilters();
});

function renderEmptyState(node: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>);
}

describe("SidebarProjectEmptyState", () => {
  it("invokes onAddProject and onImportSession on click", async () => {
    const onAddProject = vi.fn();
    const onImportSession = vi.fn();
    const { getByRole } = renderEmptyState(
      <SidebarProjectEmptyState onAddProject={onAddProject} onImportSession={onImportSession} />,
    );

    await act(async () => {
      await userEvent.click(getByRole("button", { name: "Add project" }));
    });
    expect(onAddProject).toHaveBeenCalledTimes(1);

    await act(async () => {
      await userEvent.click(getByRole("button", { name: "Import session" }));
    });
    expect(onImportSession).toHaveBeenCalledTimes(1);
  });
});

describe("SidebarFilterEmptyState", () => {
  it("clears both label and project filters when clicked", async () => {
    useSidebarViewStore.getState().toggleLabelFilter("bug");
    useSidebarViewStore.getState().toggleProjectFilter("project-1");
    expect(useSidebarViewStore.getState().labelFilter.labels).toEqual(["bug"]);
    expect(useSidebarViewStore.getState().projectFilters).toEqual(["project-1"]);

    const { getByRole } = renderEmptyState(<SidebarFilterEmptyState />);

    await act(async () => {
      await userEvent.click(getByRole("button", { name: "Clear filters" }));
    });

    expect(useSidebarViewStore.getState().labelFilter.labels).toEqual([]);
    expect(useSidebarViewStore.getState().projectFilters).toEqual([]);
  });
});
