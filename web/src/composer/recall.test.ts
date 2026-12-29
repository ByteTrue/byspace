import { expect, it } from "vitest";
import { ComposerRecall, sentPrompts } from "./recall";

function arrow(key: string, text = "", start = text.length, end = start) {
  return { key, hasModifier: false, input: { text, selection: { start, end } } };
}

it("walks sent prompts from empty to oldest and back to blank", () => {
  const recall = new ComposerRecall(() => ["new", "old"]);
  expect(recall.move(arrow("ArrowUp"))).toBe("new");
  expect(recall.move(arrow("ArrowUp", "new"))).toBe("old");
  expect(recall.move(arrow("ArrowUp", "old"))).toBeNull();
  expect(recall.move(arrow("ArrowDown", "old"))).toBe("new");
  expect(recall.move(arrow("ArrowDown", "new"))).toBe("");
});

it("keeps edits, selections, modified arrows and interior lines in the editor", () => {
  const text = "one\ntwo";
  const recall = new ComposerRecall(() => [text, "older"]);
  expect(recall.move({ ...arrow("ArrowUp"), hasModifier: true })).toBeNull();
  expect(recall.move(arrow("ArrowUp", "draft"))).toBeNull();
  expect(recall.move(arrow("ArrowUp"))).toBe(text);
  expect(recall.move(arrow("ArrowUp", text, 0, 2))).toBeNull();
  expect(recall.move(arrow("ArrowUp", text))).toBeNull();
  expect(recall.move(arrow("ArrowDown", text, 1))).toBeNull();
  expect(recall.move(arrow("ArrowUp", text, 1))).toBe("older");
  expect(recall.move(arrow("ArrowDown", "edited"))).toBeNull();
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
