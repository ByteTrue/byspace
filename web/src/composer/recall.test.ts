import { expect, it } from "vitest";
import { ComposerRecall, sentPrompts } from "./recall";

interface ArrowOptions {
  key: string;
  text?: string;
  start?: number;
  end?: number;
}

function arrow({ key, text = "", start = text.length, end = start }: ArrowOptions) {
  return { key, hasModifier: false, input: { text, selection: { start, end } } };
}

it("walks sent prompts from empty to oldest and back to blank", () => {
  const recall = new ComposerRecall(() => ["new", "old"]);
  expect(recall.move(arrow({ key: "ArrowUp" }))).toBe("new");
  expect(recall.move(arrow({ key: "ArrowUp", text: "new" }))).toBe("old");
  expect(recall.move(arrow({ key: "ArrowUp", text: "old" }))).toBeNull();
  expect(recall.move(arrow({ key: "ArrowDown", text: "old" }))).toBe("new");
  expect(recall.move(arrow({ key: "ArrowDown", text: "new" }))).toBe("");
});

it("keeps edits, selections, modified arrows and interior lines in the editor", () => {
  const text = "one\ntwo";
  const recall = new ComposerRecall(() => [text, "older"]);
  expect(recall.move({ ...arrow({ key: "ArrowUp" }), hasModifier: true })).toBeNull();
  expect(recall.move(arrow({ key: "ArrowUp", text: "draft" }))).toBeNull();
  expect(recall.move(arrow({ key: "ArrowUp" }))).toBe(text);
  expect(recall.move(arrow({ key: "ArrowUp", text, start: 0, end: 2 }))).toBeNull();
  expect(recall.move(arrow({ key: "ArrowUp", text }))).toBeNull();
  expect(recall.move(arrow({ key: "ArrowDown", text, start: 1 }))).toBeNull();
  expect(recall.move(arrow({ key: "ArrowUp", text, start: 1 }))).toBe("older");
  expect(recall.move(arrow({ key: "ArrowDown", text: "edited" }))).toBeNull();
});

it("reads only the target agent across loaded history and live rows", () => {
  const user = (text: string) => ({
    kind: "user_message" as const,
    text,
    id: text,
    timestamp: new Date(),
  });
  const session = {
    agentStreamTail: new Map([
      ["a", [user("one"), user("two")]],
      ["b", [user("other")]],
    ]),
    agentStreamHead: new Map([["a", [user("two"), user(" "), user("three")]]]),
  };
  expect(sentPrompts(session, "a")).toEqual(["three", "two", "one"]);
  expect(sentPrompts(session, "missing")).toEqual([]);
  expect(sentPrompts(undefined, "a")).toEqual([]);
});
