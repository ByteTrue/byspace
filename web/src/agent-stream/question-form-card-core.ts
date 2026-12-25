export interface QuestionOption {
  label: string;
  description?: string;
}

interface QuestionCondition {
  key: string;
  op: "eq" | "neq";
  value: string | boolean | number;
}

export interface QuestionFormQuestion {
  when?: QuestionCondition[];
  externalUrl?: string;
  id?: string;
  question: string;
  header: string;
  options: QuestionOption[];
  multiSelect: boolean;
  allowOther: boolean;
  allowEmpty: boolean;
  submitOnDismiss: boolean;
  placeholder?: string;
  dismissLabel?: string;
}

export type QuestionSelections = Record<number, ReadonlySet<number>>;
export type QuestionOtherTexts = Record<number, string>;

function readOptionalString(record: Record<string, unknown>, key: string): string | undefined {
  const value = record[key];
  return typeof value === "string" ? value : undefined;
}

function isCondition(value: unknown): value is QuestionCondition {
  return (
    typeof value === "object" &&
    value !== null &&
    "key" in value &&
    typeof value.key === "string" &&
    "op" in value &&
    (value.op === "eq" || value.op === "neq") &&
    "value" in value &&
    (typeof value.value === "string" ||
      typeof value.value === "number" ||
      typeof value.value === "boolean")
  );
}

// An empty URL keeps unsafe steps dismissible without rendering a link or an answer.
function safeExternalUrl(value: unknown): string {
  if (
    typeof value !== "string" ||
    !/^https?:\/\//i.test(value) ||
    /[\s\\]/.test(value) ||
    !URL.canParse(value)
  )
    return "";
  const url = new URL(value);
  if (
    url.username ||
    url.password ||
    (url.protocol !== "https:" && !["localhost", "127.0.0.1", "[::1]"].includes(url.hostname))
  )
    return "";
  return url.href;
}

function isWhen(value: unknown): value is QuestionCondition[] | undefined {
  return value === undefined || (Array.isArray(value) && value.every(isCondition));
}

function parseOptions(raw: unknown): QuestionOption[] | null {
  if (!Array.isArray(raw)) return null;
  const options: QuestionOption[] = [];
  for (const opt of raw as unknown[]) {
    if (typeof opt !== "object" || opt === null) return null;
    const o = opt as Record<string, unknown>;
    if (typeof o.label !== "string") return null;
    options.push({
      label: o.label,
      description: typeof o.description === "string" ? o.description : undefined,
    });
  }
  return options;
}

export function parseQuestionFormQuestions(input: unknown): QuestionFormQuestion[] | null {
  if (
    typeof input !== "object" ||
    input === null ||
    !("questions" in input) ||
    !Array.isArray((input as Record<string, unknown>).questions)
  ) {
    return null;
  }
  const raw = (input as Record<string, unknown>).questions as unknown[];
  const questions: QuestionFormQuestion[] = [];
  for (const item of raw) {
    if (typeof item !== "object" || item === null) return null;
    const q = item as Record<string, unknown>;
    if (typeof q.question !== "string" || typeof q.header !== "string") return null;
    const options = parseOptions(q.options);
    if (!options) return null;
    const when: unknown = q.when;
    if (!isWhen(when)) return null;
    const externalUrl = "externalUrl" in q ? safeExternalUrl(q.externalUrl) : undefined;
    const externalOptions = externalUrl ? [{ label: "true" }] : [];
    questions.push({
      when,
      externalUrl,
      id: readOptionalString(q, "id"),
      question: q.question,
      header: q.header,
      options: externalUrl === undefined ? options : externalOptions,
      multiSelect: externalUrl === undefined && q.multiSelect === true,
      allowOther: externalUrl === undefined && (q.allowOther === true || q.isOther === true),
      allowEmpty: externalUrl === undefined && q.allowEmpty === true,
      submitOnDismiss: q.submitOnDismiss === true,
      placeholder: readOptionalString(q, "placeholder"),
      dismissLabel: readOptionalString(q, "dismissLabel"),
    });
  }
  return questions.length > 0 ? questions : null;
}

export function questionShowsTextInput(question: QuestionFormQuestion): boolean {
  return (
    question.externalUrl === undefined && (question.options.length === 0 || question.allowOther)
  );
}

export type BranchAnswers = ReadonlyMap<string, readonly string[]>;

// Evaluate in form order. Hidden controls never supply an answer to a later
// condition, even when a user goes back and changes an earlier selection.
export function visibleQuestions(
  questions: QuestionFormQuestion[],
  answers: BranchAnswers,
): QuestionFormQuestion[] {
  const active = new Map<string, readonly string[]>();
  return questions.filter((question) => {
    const visible =
      question.when?.every(({ key, op, value }) => {
        const values = active.get(key);
        if (!values?.length) return false;
        const matches =
          typeof value === "number" ? Number(values[0]) === value : values.includes(String(value));
        return op === "eq" ? matches : !matches;
      }) ?? true;
    if (visible && question.id) {
      const selected = answers.get(question.id);
      if (selected) active.set(question.id, selected);
    }
    return visible;
  });
}

export function isQuestionAnswered(
  question: QuestionFormQuestion,
  qIndex: number,
  selections: QuestionSelections,
  otherTexts: QuestionOtherTexts,
): boolean {
  const selected = selections[qIndex];
  if (selected && selected.size > 0) {
    return true;
  }

  if (!questionShowsTextInput(question)) {
    return question.allowEmpty;
  }

  const otherText = otherTexts[qIndex]?.trim();
  if (otherText && otherText.length > 0) {
    return true;
  }

  return question.allowEmpty;
}

export function areQuestionsAnswered(
  questions: QuestionFormQuestion[] | null,
  selections: QuestionSelections,
  otherTexts: QuestionOtherTexts,
): boolean {
  return (
    questions?.every((question, qIndex) =>
      isQuestionAnswered(question, qIndex, selections, otherTexts),
    ) ?? false
  );
}

export function buildQuestionFormAnswers(
  questions: QuestionFormQuestion[],
  selections: QuestionSelections,
  otherTexts: QuestionOtherTexts,
): Record<string, string> {
  // Codex correlates answers by native id. For header-only forms keep the original
  // key unless the header is shared, in which case use the full question.
  const answers: Record<string, string> = Object.create(null);
  const headers = new Set<string>();
  const repeated = new Set<string>();
  for (const { header } of questions) {
    if (headers.has(header)) repeated.add(header);
    headers.add(header);
  }
  for (let i = 0; i < questions.length; i++) {
    const q = questions[i];
    const key = q.id || (repeated.has(q.header) ? q.question : q.header);
    const selected = selections[i];
    const otherText = otherTexts[i]?.trim();

    if (questionShowsTextInput(q)) {
      if (otherText && otherText.length > 0) {
        answers[key] = otherText;
        continue;
      }
      if (q.allowEmpty && q.options.length === 0) {
        answers[key] = "";
        continue;
      }
    }

    if (selected && selected.size > 0) {
      const labels = Array.from(selected).map((idx) => q.options[idx].label);
      answers[key] = labels.join(", ");
    }
  }
  return answers;
}

export function shouldSubmitEmptyOnDismiss(questions: QuestionFormQuestion[]): boolean {
  return (
    questions.length > 0 &&
    questions.every((q) => q.submitOnDismiss && q.allowEmpty && q.options.length === 0)
  );
}

export function resolveDismissLabel(
  questions: QuestionFormQuestion[],
  fallbackLabel = "Dismiss",
): string {
  return questions.find((question) => question.dismissLabel)?.dismissLabel ?? fallbackLabel;
}
