import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { CoreRegistriesProvider } from "@/core-actions/testing";
import { i18n } from "@/i18n/i18next";
import { WorkspaceArchivedToast } from "@/workspace/archive-undo/internal/workspace-archived-toast";
import { WorkspaceTabRenameModal } from "./workspace-tab-rename-modal";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(cleanup);

function mount(content: React.ReactElement) {
  const queryClient = new QueryClient();
  return render(content, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={queryClient}>
        <I18nextProvider i18n={i18n}>
          <CoreRegistriesProvider>{children}</CoreRegistriesProvider>
        </I18nextProvider>
      </QueryClientProvider>
    ),
  });
}

it("distinguishes pending from archived workspaces and forwards a single Undo click", async () => {
  const undo = vi.fn();
  const view = mount(<WorkspaceArchivedToast pending count={2} onUndo={undo} />);
  expect(view.getByText("Archiving...")).toBeTruthy();
  expect(view.queryByText("2 workspaces archived")).toBeNull();
  view.rerender(<WorkspaceArchivedToast count={2} onUndo={undo} />);
  expect(view.queryByText("Archiving...")).toBeNull();
  expect(view.getByText("2 workspaces archived")).toBeTruthy();
  expect(undo).not.toHaveBeenCalled();
  await act(async () => {
    await userEvent.click(view.getByTestId("workspace-archived-toast-undo"));
  });
  expect(undo).toHaveBeenCalledTimes(1);
});

const renamingTab = { kind: "agent", id: "sample", currentTitle: "Notes" } as const;
it("keeps a rejected tab title editable, clears the error on correction and closes after retry", async () => {
  const close = vi.fn();
  const submit = vi
    .fn(async (_title: string) => {})
    .mockRejectedValueOnce(new Error("Title already used"));
  const view = mount(
    <WorkspaceTabRenameModal renamingTab={renamingTab} onClose={close} onSubmit={submit} />,
  );
  const field = await view.findByRole("textbox");
  await act(async () => {
    await userEvent.clear(field);
    await userEvent.type(field, "Taken");
  });
  await act(async () => {
    await userEvent.keyboard("{Enter}");
  });
  await view.findByText("Title already used");
  expect(close).not.toHaveBeenCalled();
  expect((field as HTMLInputElement).value).toBe("Taken");
  await act(async () => {
    await userEvent.type(field, " 2");
  });
  expect(view.queryByText("Title already used")).toBeNull();
  await act(async () => {
    await userEvent.click(view.getByTestId("workspace-tab-rename-modal-agent-sample-submit"));
  });
  expect(submit.mock.calls).toEqual([["Taken"], ["Taken 2"]]);
  expect(close).toHaveBeenCalledTimes(1);
});
