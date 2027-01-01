import { CoreRegistriesProvider } from "@/core-actions/testing";
import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import { ProjectEditSheet } from "./project-edit-sheet";

afterEach(cleanup);

function renderDraft(projectName: string, supportsCustomIcon: boolean, onClose: () => void) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <CoreRegistriesProvider>
          <ToastProvider>
            <ProjectEditSheet
              visible
              serverId="fixture"
              projectId="sample"
              projectViewKey="fixture:sample"
              client={null}
              supportsCustomIcon={supportsCustomIcon}
              onClose={onClose}
              snapshot={{
                projectName,
                projectCustomName: null,
                hasCustomIcon: false,
                currentIconDataUri: null,
              }}
            />
          </ToastProvider>
        </CoreRegistriesProvider>
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

it.each([
  ["🚀计划", "🚀"],
  ["Team/Notes", "N"],
  ["计划", "计"],
  ["atlas", "A"],
  ["   ", "?"],
])("renders the project initial for %j without an image", async (name, initial) => {
  const view = renderDraft(name, true, vi.fn());
  await view.findByTestId("project-edit-offline-alert");
  expect(view.getByText(initial).textContent).toBe(initial);
});

it("allows editing a local project draft without a client, disables Save and cancels", async () => {
  await i18n.changeLanguage("en");
  const onClose = vi.fn();
  const view = renderDraft("Sample", false, onClose);
  await view.findByTestId("project-edit-offline-alert");
  const name = await view.findByRole("textbox");
  expect(view.queryByTestId("project-edit-choose-image")).toBeNull();
  await act(async () => {
    await userEvent.type(name, "Local draft");
  });
  expect((name as HTMLInputElement).value).toBe("Local draft");
  expect(view.getByTestId("project-edit-save").getAttribute("aria-disabled")).toBe("true");
  expect(onClose).not.toHaveBeenCalled();
  await act(async () => {
    await userEvent.click(view.getByRole("button", { name: "Cancel" }));
  });
  expect(onClose).toHaveBeenCalledTimes(1);
});
