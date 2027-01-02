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

function projectSnapshot(projectName: string, currentIconDataUri: string | null) {
  return { projectName, projectCustomName: null, hasCustomIcon: false, currentIconDataUri };
}
function renderDraft(
  projectName: string,
  supportsCustomIcon: boolean,
  onClose: () => void,
  currentIconDataUri: string | null = null,
) {
  const client = new QueryClient();
  const snapshot = projectSnapshot(projectName, currentIconDataUri);
  return render(
    <QueryClientProvider client={client}>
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
              snapshot={snapshot}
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

// Same opaque BGR gradient and zero AND mask as the Windows Go icon fixtures.
// These 16/32-pixel widths need no color row padding and four mask bytes per row.
function bitmapIcon(sides: number[], bits: 24 | 32) {
  const bytes: number[] = [0, 0, 1, 0, sides.length, 0];
  const frames: number[] = [];
  const word = (value: number) => [value & 255, value >> 8, 0, 0];
  for (const n of sides) {
    const size = n * n * (bits / 8);
    const offset = 6 + sides.length * 16 + frames.length;
    bytes.push(n, n, 0, 0, 1, 0, bits, 0, ...word(40 + size + 4 * n), ...word(offset));
    frames.push(
      ...word(40),
      ...word(n),
      ...word(2 * n),
      1,
      0,
      bits,
      0,
      ...word(0),
      ...word(size),
      ...Array(16).fill(0),
    );
    for (let y = n - 1; y >= 0; y--) {
      for (let x = 0; x < n; x++) {
        frames.push(x, y, n);
        if (bits === 32) frames.push(255);
      }
    }
    frames.push(...Array(4 * n).fill(0));
  }
  return "data:image/x-icon;base64," + btoa(String.fromCharCode(...bytes, ...frames));
}

it.each([
  { sides: [16], bits: 24 as const, size: 16 },
  { sides: [16, 32], bits: 32 as const, size: 32 },
])(
  "shows the $bits-bit bitmap ICO in the offline project preview",
  async ({ sides, bits, size }) => {
    const uri = bitmapIcon(sides, bits);
    const view = renderDraft("Team/Notes", true, vi.fn(), uri);
    const sheet = await view.findByTestId("project-edit-sheet");
    const image = sheet.querySelector<HTMLImageElement>('img[src^="data:image/x-icon"]');
    if (!image) throw new Error("No ICO image rendered");
    await image.decode();
    // React Native Web paints a background beside its transparent accessibility image.
    const painted = Array.from(sheet.querySelectorAll("div")).find((node) =>
      getComputedStyle(node).backgroundImage.includes(uri),
    );
    await expect
      .poll(() => painted?.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }))
      .toBe(true);
    expect(painted?.getBoundingClientRect().width).toBeGreaterThan(0);
    expect([image.naturalWidth, image.naturalHeight]).toEqual([size, size]);
    expect(view.queryByText("N")).toBeNull();
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = size;
    const ctx = canvas.getContext("2d")!;
    ctx.drawImage(image, 0, 0);
    expect([...ctx.getImageData(3, 5, 1, 1).data]).toEqual([size, 5, 3, 255]);
  },
);
