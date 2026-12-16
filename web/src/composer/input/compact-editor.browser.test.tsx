import "@/index.css";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { i18n } from "@/i18n/i18next";
import { createRoot, type Root } from "react-dom/client";
import { flushSync } from "react-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { ToastApiProvider } from "@/contexts/toast-context";
import { TooltipProvider } from "@/ui/tooltip";
import { MessageInput } from "./input";

let root: Root;
let container: HTMLDivElement;
const submit = vi.fn();
const change = vi.fn();
const button = (name: string) => page.getByRole("button", { name, exact: true });
const sheet = page.getByTestId("compact-message-editor");
const field = () => sheet.getByRole("textbox").element() as HTMLTextAreaElement;

beforeEach(async () => {
  await page.viewport(390, 500);
  void i18n.changeLanguage("en");
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  submit.mockClear();
  change.mockClear();
  flushSync(() =>
    root.render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastApiProvider
          api={{ show: vi.fn(), error: vi.fn(), copied: vi.fn(), dismiss: vi.fn() }}
        >
          <TooltipProvider>
            <MessageInput
              value="one two"
              textReplacement={{ key: "initial", text: "one two" }}
              onChangeText={change}
              onSubmit={submit}
              attachments={[]}
              cwd="/project"
              connection={null}
              attachmentMenuItems={[]}
              defaultSendBehavior="queue"
              attachmentSlot={<span>example.png</span>}
            />
          </TooltipProvider>
        </ToastApiProvider>
      </QueryClientProvider>,
    ),
  );
  container.querySelector("textarea")!.setSelectionRange(4, 7, "backward");
  await button("Expand message").click();
  await expect.element(sheet.getByRole("textbox")).toHaveFocus();
});
afterEach(() => {
  root.unmount();
  container.remove();
});

it("restores a selection-only change on collapse and moves attachments and their controls with the editor", async () => {
  expect(field().selectionDirection).toBe("backward");
  await expect.element(sheet.getByText("example.png")).toBeVisible();
  await expect.element(sheet.getByRole("button", { name: "Add attachment" })).toBeDisabled();
  field().setSelectionRange(0, 3, "backward");
  await button("Collapse message").click();
  const inline = container.querySelector("textarea")!;
  expect([inline.selectionStart, inline.selectionEnd, inline.selectionDirection]).toEqual([
    0,
    3,
    "backward",
  ]);
  expect(change).not.toHaveBeenCalled();
});

it("undoes and redoes a selection replacement, then sends the current text", async () => {
  await userEvent.keyboard("X");
  expect(field().value).toBe("one X");
  await button("Undo").click();
  expect(field().value).toBe("one two");
  expect([field().selectionStart, field().selectionEnd]).toEqual([4, 7]);
  await button("Redo").click();
  expect(field().value).toBe("one X");
  await userEvent.keyboard("{Enter}Y");
  expect(submit).not.toHaveBeenCalled();
  await button("Send message").click();
  expect(submit).toHaveBeenCalledWith(expect.objectContaining({ text: "one X\nY" }));
});

it("keeps IME candidates out of the draft and blocks sending until committed", async () => {
  const input = field();
  input.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
  input.setRangeText("中", 4, 7, "end");
  input.dispatchEvent(new InputEvent("input", { bubbles: true, isComposing: true }));
  await expect.element(button("Send message")).toBeDisabled();
  await expect.element(button("Undo")).toBeDisabled();
  expect(change).not.toHaveBeenCalled();
  input.dispatchEvent(new CompositionEvent("compositionend", { bubbles: true }));
  await expect.element(button("Send message")).toBeEnabled();
  expect(change).toHaveBeenCalledExactlyOnceWith("one 中");
  await button("Hide keyboard").click();
  expect(document.activeElement).not.toBe(input);
  await button("Show keyboard").click();
  expect(document.activeElement).toBe(input);
});
