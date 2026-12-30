import "../../index.css";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";
import { page } from "vitest/browser";
import { ProviderCredentialField, type CredentialFieldProps } from "./provider-credential";

const labels = {
  label: "API key",
  missing: "Add a key before checking this Provider.",
  optional: "Optional",
  present: "Configured",
  save: "Save",
  replace: "Replace",
  clear: "Clear",
  saving: "Saving",
  saved: "Key saved",
  replaced: "Key replaced",
  cleared: "Key cleared",
  failed: "Check status before retrying.",
  check: "Check status",
  checking: "Checking",
  invalid: "Invalid key",
};
const field = {
  serverId: "host-a",
  provider: "work",
  generation: "owner",
  revision: "one",
  present: false,
  required: true,
};
function mount() {
  const container = document.body.appendChild(document.createElement("div"));
  const root = createRoot(container);
  return {
    render: (props: CredentialFieldProps) =>
      flushSync(() => root.render(<ProviderCredentialField {...props} />)),
    close: () => {
      flushSync(() => root.unmount());
      container.remove();
    },
  };
}
function typeInput() {
  const input = document.querySelector("input");
  if (!input || input.type !== "password") throw new Error("missing masked input");
  input.value = crypto.randomUUID();
  input.dispatchEvent(new Event("input", { bubbles: true }));
  return input;
}
it("requires an authoritative read after a lost acknowledgement and confirms replacement", async () => {
  const view = mount();
  let writes = 0;
  try {
    view.render({
      labels,
      field,
      manage: true,
      read: async () => ({ ...field, revision: "two", present: true }),
      write: async (change) => {
        writes++;
        if (writes === 1) throw new Error("lost reply");
        if (
          change.revision !== "two" ||
          change.serverId !== field.serverId ||
          change.provider !== field.provider ||
          change.kind !== "set"
        )
          throw new Error("wrong target");
        return { ...field, revision: "three", present: true };
      },
    });
    await expect.element(page.getByText(labels.missing)).toBeVisible();
    const input = typeInput();
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect.element(page.getByRole("alert")).toHaveTextContent(labels.failed);
    expect(input.value.length).toBe(0);
    await expect.element(page.getByRole("button", { name: "Save", exact: true })).toBeDisabled();
    await page.getByRole("button", { name: "Check status" }).click();
    await expect.element(page.getByText(labels.present)).toBeVisible();
    typeInput();
    await page.getByRole("button", { name: "Replace" }).click();
    await expect.element(page.getByRole("status")).toHaveTextContent(labels.replaced);
    expect(writes).toBe(2);
  } finally {
    view.close();
  }
});

it("discards typed input on revoke and Host changes without browser persistence", async () => {
  await page.viewport(390, 844);
  const view = mount();
  const props: CredentialFieldProps = {
    field,
    manage: true,
    labels,
    write: async () => {
      throw new Error();
    },
    read: async () => field,
  };
  try {
    view.render(props);
    const first = typeInput();
    const leaked = [localStorage, sessionStorage].some((storage) =>
      Object.values(storage).some((item) => String(item).includes(first.value)),
    );
    expect(leaked).toBe(false);
    view.render({ ...props, manage: false });
    expect(first.value.length).toBe(0);
    expect(document.querySelector("input")).toBeNull();
    view.render(props);
    const second = typeInput();
    view.render({ ...props, field: { ...field, serverId: "host-b", required: false } });
    expect(second.value.length).toBe(0);
    await expect.element(page.getByText(labels.optional)).toBeVisible();
    expect(document.querySelector("input")?.value.length).toBe(0);
  } finally {
    view.close();
  }
});

it("handles a successful clear and rejects an unchanged acknowledgement", async () => {
  const view = mount();
  let calls = 0;
  try {
    view.render({
      labels,
      field: { ...field, present: true },
      manage: true,
      read: async () => ({ ...field, present: true }),
      write: async (change) => {
        calls++;
        if (change.kind !== "clear" || "value" in change) throw new Error("wrong operation");
        if (calls === 1) return { ...field, present: true };
        return { ...field, revision: "two" };
      },
    });
    const clear = page.getByRole("button", { name: "Clear", exact: true });
    await clear.click();
    await expect.element(page.getByRole("alert")).toHaveTextContent(labels.failed);
    await page.getByRole("button", { name: labels.check }).click();
    await clear.click();
    await expect.element(page.getByRole("status")).toHaveTextContent(labels.cleared);
    await expect.element(page.getByText(labels.missing)).toBeVisible();
    expect(calls).toBe(2);
  } finally {
    view.close();
  }
});
