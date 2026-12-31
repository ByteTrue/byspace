import React, { useState } from "react";
import { act, cleanup, render } from "@testing-library/react";
import {
  WORKSPACE_LABEL_COLORS,
  type WorkspaceLabelColor,
} from "@getpaseo/protocol/workspace-labels";
import { afterEach, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import { WorkspaceLabelSwatchRow } from "./swatch";

afterEach(cleanup);

function LabelColors({ disabled = false }: { disabled?: boolean }) {
  const [value, setValue] = useState<WorkspaceLabelColor | null>(null);
  return <WorkspaceLabelSwatchRow value={value} onChange={setValue} disabled={disabled} />;
}

it("moves the single selected label color and keeps selection when editing is disabled", async () => {
  const view = render(<LabelColors />);
  const radios = view.getAllByRole("radio");
  expect(radios).toHaveLength(WORKSPACE_LABEL_COLORS.length);
  expect(view.queryByRole("radio", { checked: true })).toBeNull();
  for (const radio of [radios[0]!, radios[radios.length - 1]!]) {
    await act(async () => {
      await userEvent.click(radio);
    });
    expect(view.getByRole("radio", { checked: true })).toBe(radio);
  }
  view.rerender(<LabelColors disabled />);
  expect(view.getByRole("radio", { checked: true })).toBe(radios[radios.length - 1]);
  for (const radio of radios) expect(radio.getAttribute("aria-disabled")).toBe("true");
});
