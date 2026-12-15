import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { i18n } from "@/i18n/i18next";
import { I18nextProvider } from "react-i18next";
import { QuestionFormCard } from "./question-form-card";
import type { PendingPermission } from "@/types/shared";

let root: Root;
afterEach(() => {
  root.unmount();
  document.body.replaceChildren();
});
function mount(questions: unknown[], name = "elicitation") {
  const el = document.createElement("div");
  document.body.append(el);
  root = createRoot(el);
  const onRespond = vi.fn();
  const permission: PendingPermission = {
    key: "agent:q1",
    agentId: "agent",
    request: { id: "q1", name, kind: "question", provider: "acp", input: { questions } },
  };
  flushSync(() =>
    root.render(
      <I18nextProvider i18n={i18n}>
        <QuestionFormCard permission={permission} onRespond={onRespond} isResponding={false} />
      </I18nextProvider>,
    ),
  );
  const click = (selector: string) => {
    const target = Array.from(el.querySelectorAll<HTMLElement>(selector)).find(
      (node) => node.getClientRects().length > 0,
    );
    if (!target) throw new Error("Missing control: " + selector);
    flushSync(() => target.click());
  };
  return { onRespond, click };
}
const optional = {
  id: "comment",
  header: "Comment",
  question: "Comment?",
  allowEmpty: true,
  options: [],
};
it.each([
  ["decline", "Declined by user"],
  ["dismiss", "Dismissed by user"],
])("does not submit an all-optional ACP form on %s", (action, message) => {
  const { click, onRespond } = mount([optional]);
  click('[data-testid="question-form-' + action + '"]');
  expect(onRespond.mock.calls).toEqual([[{ behavior: "deny", message }]]);
});
it("skips an optional choice and sends the next answer by native key", () => {
  const { click, onRespond } = mount([
    { ...optional, options: [{ label: "Blue" }] },
    {
      id: "confirm",
      header: "Confirm",
      question: "Confirm?",
      options: [{ label: "Yes" }, { label: "No" }],
    },
  ]);
  const primary = '[data-testid="question-form-primary-action"]';
  click('[data-testid="question-form-skip"]');
  click('input[value="Yes"]');
  click(primary);
  expect(onRespond).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({
      behavior: "allow",
      updatedInput: expect.objectContaining({ answers: { confirm: "Yes" } }),
    }),
  );
});
