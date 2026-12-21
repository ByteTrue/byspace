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
  return { onRespond, click, el };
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
const external = {
  id: "visit",
  header: "Visit",
  question: "Continue in your browser",
  externalUrl: "https://example.test/start",
  options: [{ label: "true" }],
};
const primaryAction = '[data-testid="question-form-primary-action"]';

it("keeps Dismiss beside the primary action in the questionnaire footer", () => {
  const { el } = mount([external]);
  const actions = el.querySelector('[data-slot="questionnaire-actions"]');
  const dismiss = el.querySelector('[data-testid="question-form-dismiss"]');
  const submit = el.querySelector('[data-slot="questionnaire-submit"]');
  expect(actions?.contains(dismiss)).toBe(true);
  expect(actions?.contains(submit)).toBe(true);
  if (!dismiss || !submit) throw new Error("Expected Dismiss and Submit controls");
  const dismissRect = dismiss.getBoundingClientRect();
  const submitRect = submit.getBoundingClientRect();
  const verticalOverlap =
    Math.min(dismissRect.bottom, submitRect.bottom) - Math.max(dismissRect.top, submitRect.top);
  expect(verticalOverlap).toBeGreaterThan(0);
});

it("leaves navigation to a safe link and requires a separate acknowledgment", () => {
  const { el, onRespond, click } = mount([external]);
  const link = el.querySelector("a");
  expect(link?.href).toBe(external.externalUrl);
  expect(link?.textContent).toContain("example.test");
  expect(link?.target).toBe("_blank");
  expect(link?.relList.contains("noopener")).toBe(true);
  expect(link?.relList.contains("noreferrer")).toBe(true);
  expect(el.querySelector('input[type="text"]')).toBeNull();
  link?.addEventListener("click", (e) => e.preventDefault());
  click("a");
  click(primaryAction);
  expect(onRespond).not.toHaveBeenCalled();
  click('input[value="true"]');
  click(primaryAction);
  expect(onRespond).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({
      behavior: "allow",
      updatedInput: expect.objectContaining({ answers: { visit: "true" } }),
    }),
  );
});
it.each([
  "javascript:alert(1)",
  "//example.test",
  "https://user@example.test",
  "data:text/plain,hi",
])("blocks %s but allows dismissal", (externalUrl) => {
  const { el, onRespond, click } = mount([{ ...external, externalUrl }]);
  expect(el.querySelector("a,input")).toBeNull();
  click('[data-testid="question-form-dismiss"]');
  expect(onRespond).toHaveBeenCalledExactlyOnceWith({
    behavior: "deny",
    message: "Dismissed by user",
  });
});
it("drops a required branch after going back and changing its controlling answer", () => {
  const { el, onRespond, click } = mount(
    [
      {
        id: "plan",
        header: "Plan",
        question: "Pick",
        options: [{ label: "Group" }, { label: "Solo" }],
      },
      {
        id: "team",
        header: "Team",
        question: "Team?",
        options: [{ label: "Red" }],
        when: [{ key: "plan", op: "eq", value: "Group" }],
      },
      {
        id: "reason",
        header: "Reason",
        question: "Reason?",
        options: [],
        when: [{ key: "team", op: "neq", value: "Blue" }],
      },
      external,
    ],
    "question",
  );
  expect(el.querySelectorAll("fieldset")).toHaveLength(2);
  click('input[value="Group"]');
  click(primaryAction);
  click('input[value="Red"]');
  expect(el.querySelectorAll("fieldset")).toHaveLength(4);
  click('[data-slot="questionnaire-previous"]');
  click('input[value="Solo"]');
  expect(el.querySelectorAll("fieldset")).toHaveLength(2);
  click(primaryAction);
  click('input[value="true"]');
  click(primaryAction);
  expect(onRespond).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({
      behavior: "allow",
      updatedInput: expect.objectContaining({ answers: { plan: "Solo", visit: "true" } }),
    }),
  );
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
