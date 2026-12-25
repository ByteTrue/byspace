import { describe, expect, test } from "vitest";
import {
  visibleQuestions,
  areQuestionsAnswered,
  buildQuestionFormAnswers,
  parseQuestionFormQuestions,
  questionShowsTextInput,
  resolveDismissLabel,
  shouldSubmitEmptyOnDismiss,
} from "./question-form-card-core";

describe("question form card core", () => {
  test("requires every condition, including a present answer for neq", () => {
    const base = { header: "Field", question: "Field?", options: [] };
    const questions = parseQuestionFormQuestions({
      questions: [
        { ...base, id: "n" },
        { ...base, id: "ok" },
        { ...base, id: "tools", multiSelect: true },
        {
          ...base,
          id: "more",
          when: [
            { key: "n", op: "eq", value: 2 },
            { key: "ok", op: "eq", value: false },
            { key: "tools", op: "neq", value: "Other" },
            { key: "tools", op: "eq", value: "A, B" },
          ],
        },
      ],
    });
    if (!questions) throw new Error("invalid questions");
    const answers = new Map([
      ["n", ["2.0"]],
      ["ok", ["false"]],
      ["tools", ["A, B", "Git"]],
    ]);
    expect(visibleQuestions(questions, answers)).toHaveLength(4);
    answers.set("tools", ["A, B", "Other"]);
    expect(visibleQuestions(questions, answers)).toHaveLength(3);
    answers.delete("tools");
    expect(visibleQuestions(questions, answers)).toHaveLength(3);
  });
  test("lets an ACP form omit an optional choice without inventing an answer", () => {
    const questions = parseQuestionFormQuestions({
      questions: [
        {
          id: "color",
          header: "Color",
          question: "Choose a color",
          allowEmpty: true,
          options: [{ label: "Blue" }],
        },
        { id: "name", header: "Name", question: "Enter your name", options: [] },
      ],
    });
    if (!questions) throw new Error("questions did not parse");
    expect(areQuestionsAnswered(questions, {}, {})).toBe(false);
    expect(areQuestionsAnswered(questions, {}, { 1: "Alex" })).toBe(true);
    expect(buildQuestionFormAnswers(questions, {}, { 1: "Alex" })).toEqual({ name: "Alex" });
  });

  test("preserves native ids when two questions share a header", () => {
    const questions = parseQuestionFormQuestions({
      questions: [
        { id: "color", header: "Choice", question: "Color?", options: [{ label: "Blue" }] },
        { id: "size", header: "Choice", question: "Size?", options: [] },
      ],
    });
    if (!questions) throw new Error("questions did not parse");
    expect(buildQuestionFormAnswers(questions, { 0: new Set([0]) }, { 1: "Large" })).toEqual({
      color: "Blue",
      size: "Large",
    });
  });

  test("uses the prompt for repeated headers without native ids", () => {
    const questions = parseQuestionFormQuestions({
      questions: [
        { header: "Choice", question: "Color?", options: [], allowEmpty: true },
        { header: "Choice", question: "Size?", options: [] },
      ],
    });
    if (!questions) throw new Error("questions did not parse");
    expect(buildQuestionFormAnswers(questions, {}, { 1: "Large" })).toEqual({
      "Color?": "",
      "Size?": "Large",
    });
  });

  test("treats optional input prompts as skippable empty answers", () => {
    const questions = parseQuestionFormQuestions({
      questions: [
        {
          question: "Optional comment?",
          header: "Response",
          options: [],
          multiSelect: false,
          placeholder: "Optional comment (press Enter to skip)...",
          allowEmpty: true,
          dismissLabel: "Skip",
          submitOnDismiss: true,
        },
      ],
    });

    if (!questions) throw new Error("questions did not parse");
    expect(areQuestionsAnswered(questions, {}, {})).toBe(true);
    expect(buildQuestionFormAnswers(questions, {}, {})).toEqual({ Response: "" });
    expect(shouldSubmitEmptyOnDismiss(questions)).toBe(true);
    expect(resolveDismissLabel(questions)).toBe("Skip");
  });

  test("does not interpret optional text as permission to submit on dismiss", () => {
    const questions = parseQuestionFormQuestions({
      questions: [
        { header: "Name", question: "Optional", options: [], allowEmpty: true },
        {
          header: "Note",
          question: "Skippable",
          options: [],
          allowEmpty: true,
          submitOnDismiss: true,
        },
      ],
    });
    if (!questions) throw new Error("questions did not parse");
    expect(shouldSubmitEmptyOnDismiss(questions)).toBe(false);
    expect(shouldSubmitEmptyOnDismiss(questions.slice(1))).toBe(true);
  });

  test("requires a selection for option-only questions", () => {
    const questions = parseQuestionFormQuestions({
      questions: [
        {
          question: "Pick one",
          header: "Response",
          options: [{ label: "A" }, { label: "B" }],
          multiSelect: false,
        },
      ],
    });

    if (!questions) throw new Error("questions did not parse");
    const [question] = questions;
    if (!question) throw new Error("question missing");
    expect(questionShowsTextInput(question)).toBe(false);
    expect(areQuestionsAnswered(questions, {}, { 0: "freeform" })).toBe(false);
    expect(areQuestionsAnswered(questions, { 0: new Set([1]) }, {})).toBe(true);
    expect(buildQuestionFormAnswers(questions, { 0: new Set([1]) }, {})).toEqual({
      Response: "B",
    });
  });

  test("shows text input for explicit other questions", () => {
    const questions = parseQuestionFormQuestions({
      questions: [
        {
          question: "Pick or type",
          header: "Response",
          options: [{ label: "A" }],
          isOther: true,
          multiSelect: false,
        },
      ],
    });

    if (!questions) throw new Error("questions did not parse");
    const [question] = questions;
    if (!question) throw new Error("question missing");
    expect(questionShowsTextInput(question)).toBe(true);
    expect(areQuestionsAnswered(questions, {}, { 0: "custom" })).toBe(true);
    expect(buildQuestionFormAnswers(questions, {}, { 0: "custom" })).toEqual({
      Response: "custom",
    });
  });

  test("shows text input for questions that allow other answers", () => {
    const questions = parseQuestionFormQuestions({
      questions: [
        {
          question: "Pick or type",
          header: "Response",
          options: [{ label: "A" }],
          allowOther: true,
          multiSelect: false,
        },
      ],
    });

    if (!questions) throw new Error("questions did not parse");
    const [question] = questions;
    if (!question) throw new Error("question missing");
    expect(questionShowsTextInput(question)).toBe(true);
    expect(areQuestionsAnswered(questions, {}, { 0: "custom" })).toBe(true);
    expect(buildQuestionFormAnswers(questions, {}, { 0: "custom" })).toEqual({
      Response: "custom",
    });
  });
});
