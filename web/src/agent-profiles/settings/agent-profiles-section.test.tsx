// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { getPendingConfirmDialog } from "@/utils/confirm-dialog";
import { AgentProfilesPage } from "./agent-profiles-section";

vi.mock("@/constants/layout", () => ({ useIsCompactFormFactor: () => false }));
vi.mock("@/contexts/toast-context", () => ({ useToast: () => ({}) }));
vi.mock("@/hooks/use-providers-snapshot", () => ({ useProvidersSnapshot: () => ({}) }));
vi.mock("../internal/use-agent-profiles", () => ({ useAgentProfiles: () => ({ profiles: [] }) }));
vi.mock("../internal/use-profile-form-inputs", () => ({
  useAgentProfileFormCatalog: () => {},
  useAgentProfileFormFeatures: () => {},
}));
vi.mock("./agent-profile-appearance-field", () => ({ AgentProfileIconButton: () => null }));
vi.mock("./agent-profile-row", () => ({ AgentProfileRow: () => null }));
vi.mock("@/provider-selection/combined-model-selector", () => ({
  CombinedModelSelector: () => null,
}));

afterEach(() => {
  cleanup();
  getPendingConfirmDialog()?.settle(false);
});

it("keeps an incomplete profile draft until a settings route change is confirmed", async () => {
  const router = createMemoryRouter(
    [
      { path: "/", element: <AgentProfilesPage serverId="host" /> },
      { path: "/settings/general", element: <p>General</p> },
    ],
    { initialEntries: ["/settings/general", "/"] },
  );
  render(<RouterProvider router={router} />);
  fireEvent.click(screen.getByTestId("agent-profiles-add-button"));
  fireEvent.change(screen.getByTestId("agent-profile-name-input"), { target: { value: "Draft" } });
  await act(() => router.navigate("/settings/general", { replace: true }));
  expect(getPendingConfirmDialog()).not.toBeNull();
  await act(async () => getPendingConfirmDialog()?.settle(false));
  expect(screen.getByDisplayValue("Draft")).toBeTruthy();
  await act(() => router.navigate(-1));
  await act(async () => getPendingConfirmDialog()?.settle(true));
  expect(screen.getByText("General")).toBeTruthy();
});
