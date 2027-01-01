import React, { useState } from "react";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it } from "vitest";
import { page, userEvent } from "vitest/browser";
import { CoreRegistriesProvider } from "@/core-actions/testing";
import { i18n } from "@/i18n/i18next";
import { SettingsSelect } from "./index";

const longLabel =
  "Preferred appearance for all windows when the system switches between light and dark";
const system = "Follow the current system appearance automatically";

function Appearance({ narrow = false }: { narrow?: boolean }) {
  const [value, setValue] = useState("system");
  return (
    <I18nextProvider i18n={i18n}>
      <CoreRegistriesProvider>
        <SettingsSelect
          label={narrow ? longLabel : "Appearance"}
          hint="Choose how the application looks on this device."
          value={value}
          onValueChange={setValue}
          searchable={!narrow}
          searchPlaceholder="Filter themes"
          options={[
            { value: "system", label: narrow ? system : "System" },
            { value: "dark", label: "Dark" },
          ]}
        />
      </CoreRegistriesProvider>
    </I18nextProvider>
  );
}

afterEach(async () => {
  cleanup();
  await page.viewport(1280, 800);
});

it("returns focus to the searchable settings trigger after selection and Escape", async () => {
  render(<Appearance />);
  const trigger = screen.getByRole("button", { name: "Appearance: System" });
  await userEvent.keyboard("{Tab}");
  expect(document.activeElement).toBe(trigger);
  await userEvent.keyboard("{Enter}");
  const search = await screen.findByPlaceholderText("Filter themes");
  await waitFor(() => expect(document.activeElement).toBe(search));
  await userEvent.keyboard("{ArrowDown}{Enter}");
  const selected = await screen.findByRole("button", { name: "Appearance: Dark" });
  await waitFor(() => expect(document.activeElement).toBe(selected));
  await userEvent.keyboard("{Enter}");
  const reopened = await screen.findByPlaceholderText("Filter themes");
  await waitFor(() => expect(document.activeElement).toBe(reopened));
  await userEvent.keyboard("{Escape}");
  await waitFor(() => {
    expect(screen.queryByPlaceholderText("Filter themes")).toBeNull();
    expect(document.activeElement).toBe(selected);
    expect(selected.getAttribute("aria-label")).toBe("Appearance: Dark");
  });
});

it("keeps a long settings label and dropdown reachable at 360px", async () => {
  await page.viewport(360, 720);
  render(<Appearance narrow />);
  const trigger = screen.getByRole("button", { name: longLabel + ": " + system });
  const visible = (el: HTMLElement) => {
    const rect = el.getBoundingClientRect();
    expect(rect.top).toBeGreaterThanOrEqual(0);
    expect(rect.height).toBeGreaterThan(0);
    expect(rect.width).toBeGreaterThan(0);
    expect(rect.left).toBeGreaterThanOrEqual(0);
    expect(rect.right).toBeLessThanOrEqual(innerWidth);
    expect(rect.bottom).toBeLessThanOrEqual(innerHeight);
  };
  expect(innerWidth).toBe(360);
  const label = screen.getByText(longLabel);
  visible(label);
  const textBox = label.getBoundingClientRect();
  const controlBox = trigger.getBoundingClientRect();
  expect(textBox.right <= controlBox.left || textBox.bottom <= controlBox.top).toBe(true);
  visible(screen.getByText("Choose how the application looks on this device."));
  visible(trigger);
  expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(innerWidth);
  await userEvent.click(trigger);
  const dark = await screen.findByText("Dark");
  visible(dark);
  await userEvent.click(dark);
  visible(await screen.findByRole("button", { name: longLabel + ": Dark" }));
});
