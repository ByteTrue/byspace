import "../../index.css";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { createMemoryRouter, RouterProvider } from "react-router";
import { expect, it, onTestFinished } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
void i18n;
import { CodexEditor, type Setup } from "./codex-setup";

it("stages the folder and protects an unsaved key when cancelling", async () => {
  const saved: Setup = {
    serverId: "host",
    provider: "codex",
    generation: "owner",
    revision: "one",
    present: false,
    mode: "default",
    source: "cli_login",
    path: "",
    share: false,
    baseUrl: "",
    variables: {},
    login: "codex login",
  };
  const node = document.body.appendChild(document.createElement("div"));
  const root = createRoot(node);
  const router = createMemoryRouter([
    {
      path: "/",
      element: (
        <CodexEditor
          saved={saved}
          disabled={false}
          write={async () => {
            throw Error();
          }}
        />
      ),
    },
  ]);
  flushSync(() => root.render(<RouterProvider router={router} />));
  onTestFinished(() => {
    root.unmount();
    router.dispose();
    node.remove();
  });
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  await button("Managed").click();
  await expect.element(page.getByText("Share instructions and skills")).toBeVisible();
  await page.getByRole("combobox", { name: "Credential source" }).click();
  await page.getByRole("option", { name: "API key" }).click();
  const input = page.getByLabelText("API key", { exact: true });
  await expect.element(input).toHaveAttribute("type", "password");
  await input.fill("fixture-only");
  await expect.element(page.getByText("codex login")).not.toBeInTheDocument();
  await button("Cancel").click();
  await expect.element(input).not.toBeInTheDocument();
  await expect.element(page.getByText("codex login")).toBeVisible();
});
