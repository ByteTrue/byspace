import "../../index.css";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { it, expect } from "vitest";
import { page, userEvent } from "vitest/browser";
import { ProviderActions } from "./provider-actions";
import type { ProviderMutation, ProviderTarget } from "./provider-edit";

const labels = {
  actions: "Actions",
  check: "Check again",
  duplicate: "Duplicate",
  rename: "Rename",
  command: "Edit command",
  diagnostics: "Diagnostics",
  docs: "Docs",
  setup: "Setup",
  remove: "Remove",
  confirm: "Remove this provider?",
  name: "Name",
  argv: "Command as JSON array",
  cancel: "Cancel",
  save: "Save",
  saving: "Saving",
  invalid: "Check the input",
  failed: "Save failed",
  changed: "Provider changed",
  saved: "Saved",
};
const target: ProviderTarget = {
  serverId: "host-a",
  provider: "work",
  label: "Work",
  source: "custom",
  registered: new Set(["claude"]),
  listed: new Set(["work"]),
  revision: "v1",
  configured: { work: { extends: "acp", command: ["tool", "old"] } },
};

it("keeps a rejected edit, guards Host changes and returns focus on cancel", async () => {
  const container = document.body.appendChild(document.createElement("div"));
  const root = createRoot(container);
  const writes: ProviderMutation[] = [];
  const render = (current: ProviderTarget, manage = true) =>
    flushSync(() =>
      root.render(
        <ProviderActions
          labels={labels}
          target={current}
          manage={manage}
          onCheck={() => {}}
          onWrite={async (change) => {
            writes.push(change);
            throw new Error("private");
          }}
        />,
      ),
    );
  try {
    render(target);
    const trigger = page.getByRole("button", { name: "Actions Work" });
    await trigger.click();
    await expect.element(page.getByRole("menuitem", { name: "Duplicate" })).not.toBeInTheDocument();
    await page.getByRole("menuitem", { name: "Edit command" }).click();
    const field = page.getByRole("textbox", { name: labels.argv });
    await field.fill('["tool"," value "]');
    await page.getByRole("button", { name: "Save" }).click();
    await expect.element(page.getByRole("alert")).toHaveTextContent(labels.failed);
    await expect.element(field).toHaveValue('["tool"," value "]');
    expect(writes).toEqual([
      {
        serverId: "host-a",
        provider: "work",
        id: "work",
        revision: "v1",
        kind: "command",
        patch: { providers: { work: { command: ["tool", " value "] } } },
      },
    ]);
    await userEvent.keyboard("{Escape}");
    await expect.element(trigger).toHaveFocus();
    await trigger.click();
    await page.getByRole("menuitem", { name: "Remove" }).click();
    await expect.element(page.getByText(labels.confirm)).toBeVisible();
    render({ ...target, serverId: "host-b" }, false);
    await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
    await trigger.click();
    await expect.element(page.getByRole("menuitem", { name: "Check again" })).toBeVisible();
    await expect.element(page.getByRole("menuitem", { name: "Remove" })).not.toBeInTheDocument();
    expect(writes).toHaveLength(1);
  } finally {
    flushSync(() => root.unmount());
    container.remove();
  }
});

it("blocks a stale rename and saves a fresh duplicate to the selected Host once", async () => {
  await page.viewport(390, 844);
  const container = document.body.appendChild(document.createElement("div"));
  const root = createRoot(container);
  const writes: ProviderMutation[] = [];
  const render = (revision: string) =>
    flushSync(() =>
      root.render(
        <ProviderActions
          labels={labels}
          target={{ ...target, revision, configured: { work: { extends: "claude" } } }}
          manage
          onWrite={async (mutation) => {
            writes.push(mutation);
          }}
        />,
      ),
    );
  try {
    render("old");
    const trigger = page.getByRole("button", { name: "Actions Work" });
    await trigger.click();
    await page.getByRole("menuitem", { name: "Rename" }).click();
    const name = page.getByRole("textbox", { name: "Name" });
    await name.fill("Team");
    render("fresh");
    await expect.element(name).toHaveValue("Team");
    await expect.element(page.getByRole("alert")).toHaveTextContent(labels.changed);
    await expect.element(page.getByRole("button", { name: "Save" })).toBeDisabled();
    await page.getByRole("button", { name: "Cancel" }).click();
    await expect.element(trigger).toHaveFocus();
    await trigger.click();
    await page.getByRole("menuitem", { name: "Duplicate" }).click();
    await name.fill("Team");
    await page.getByRole("button", { name: "Save" }).click();
    await expect.element(page.getByRole("status")).toHaveTextContent("Saved");
    await expect.element(trigger).toHaveFocus();
    expect(writes).toEqual([
      {
        kind: "duplicate",
        serverId: "host-a",
        provider: "work",
        revision: "fresh",
        id: "claude-team",
        patch: { providers: { "claude-team": { label: "Team", extends: "claude" } } },
      },
    ]);
  } finally {
    flushSync(() => root.unmount());
    container.remove();
  }
});
