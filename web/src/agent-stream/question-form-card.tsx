// An agent's questions: shadcn's Questionnaire (one question at a time, radio or checkbox choices,
// a free-text answer) in a Card, with a Dismiss the card owns. The answer shape is the Expo app's
// (question-form-card-core).
import { useCallback, useMemo, useRef, useState, type FormEvent } from "react";
import { X } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { AgentPermissionResponse } from "@/protocol/agent-types";
import {
  buildQuestionFormAnswers,
  visibleQuestions,
  type BranchAnswers,
  parseQuestionFormQuestions,
  questionShowsTextInput,
  resolveDismissLabel,
  shouldSubmitEmptyOnDismiss,
  type QuestionFormQuestion,
  type QuestionOtherTexts,
  type QuestionSelections,
} from "@/agent-stream/question-form-card-core";
import type { PendingPermission } from "@/types/shared";
import { Button } from "@/ui/button";
import { Card, CardContent } from "@/ui/card";
import {
  Questionnaire,
  QuestionnaireActions,
  QuestionnaireChoice,
  QuestionnaireChoices,
  QuestionnaireError,
  QuestionnaireInput,
  QuestionnaireItem,
  QuestionnaireNext,
  QuestionnairePrevious,
  QuestionnaireProgress,
  QuestionnaireSkip,
  QuestionnaireSubmit,
  QuestionnaireTitle,
} from "@/ui/questionnaire";
import { Spinner } from "@/ui/spinner";

interface QuestionFormCardProps {
  permission: PendingPermission;
  onRespond: (response: AgentPermissionResponse) => void;
  isResponding: boolean;
  readOnly?: boolean;
}

function getQuestionInputPlaceholder({
  question,
  answerPlaceholder,
  otherPlaceholder,
}: {
  question: QuestionFormQuestion;
  answerPlaceholder: string;
  otherPlaceholder: string;
}): string {
  return (
    question.placeholder ?? (question.options.length === 0 ? answerPlaceholder : otherPlaceholder)
  );
}

function questionName(index: number): string {
  return `question-${index}`;
}

/** The form's answers in the shape the agent asked for: an option's label or the typed text. */
function readQuestionFormAnswers(
  questions: QuestionFormQuestion[],
  form: HTMLFormElement,
): Record<string, string> {
  const data = new FormData(form);
  const selections: QuestionSelections = {};
  const otherTexts: QuestionOtherTexts = {};
  questions.forEach((question, index) => {
    const labels = question.options.map((option) => option.label);
    const values = data
      .getAll(questionName(index))
      .filter((value): value is string => typeof value === "string");
    selections[index] = new Set(
      values.map((value) => labels.indexOf(value)).filter((optionIndex) => optionIndex >= 0),
    );
    const text = values.find((value) => value.length > 0 && !labels.includes(value));
    if (text) otherTexts[index] = text;
  });
  return buildQuestionFormAnswers(questions, selections, otherTexts);
}

/** An agent's questions: shadcn's Questionnaire in a Card, with a host-owned Dismiss. */
export function QuestionFormCard({
  permission,
  onRespond,
  isResponding,
  readOnly,
}: QuestionFormCardProps) {
  const { t } = useTranslation();
  const allQuestions = useMemo(
    () => parseQuestionFormQuestions(permission.request.input),
    [permission.request.input],
  );
  const [branchAnswers, setBranchAnswers] = useState<BranchAnswers>(() => new Map());
  const questions = useMemo(
    () => allQuestions && visibleQuestions(allQuestions, branchAnswers),
    [allQuestions, branchAnswers],
  );
  const updateBranch = useCallback(
    (id: string | undefined, values: string[]) => {
      if (!id || !allQuestions?.some((q) => q.when?.some((condition) => condition.key === id)))
        return;
      setBranchAnswers((previous) => {
        const next = new Map(previous).set(id, values);
        const active = new Set(visibleQuestions(allQuestions, next).map((q) => q.id));
        for (const key of next.keys()) if (!active.has(key)) next.delete(key);
        return next;
      });
    },
    [allQuestions],
  );
  const isElicitation = permission.request.name === "elicitation";
  const [respondingAction, setRespondingAction] = useState<"submit" | "dismiss" | "decline" | null>(
    null,
  );
  const formRef = useRef<HTMLFormElement>(null);
  const items = useMemo(
    () =>
      (questions ?? []).map((question, index) => ({
        name: questionName(index),
        onStatusChange: (status: string) => {
          if (status === "skipped") updateBranch(question.id, []);
        },
        onChange: (event: FormEvent<HTMLFieldSetElement>) => {
          const input = event.target;
          if (!(input instanceof HTMLInputElement)) return;
          const values =
            question.multiSelect && input.type === "checkbox"
              ? Array.from(
                  event.currentTarget.querySelectorAll<HTMLInputElement>("input:checked"),
                  (control) => control.value,
                )
              : [input.value.trim()].filter(Boolean);
          updateBranch(question.id, values);
        },
        required: !question.allowEmpty,
        choices: question.options.map((option) => ({ value: option.label })),
      })),
    [questions, updateBranch],
  );

  const handleSubmit = useCallback(
    (event: FormEvent<HTMLFormElement>) => {
      event.preventDefault();
      if (!questions || isResponding) return;
      setRespondingAction("submit");
      onRespond({
        behavior: "allow",
        updatedInput: {
          ...permission.request.input,
          answers: readQuestionFormAnswers(questions, event.currentTarget),
        },
      });
    },
    [isResponding, onRespond, permission.request.input, questions],
  );
  const handleDecline = useCallback(() => {
    setRespondingAction("decline");
    onRespond({ behavior: "deny", message: "Declined by user" });
  }, [onRespond]);
  const handleDismiss = useCallback(() => {
    if (!questions) return;
    setRespondingAction("dismiss");
    if (shouldSubmitEmptyOnDismiss(questions) && formRef.current) {
      onRespond({
        behavior: "allow",
        updatedInput: {
          ...permission.request.input,
          answers: readQuestionFormAnswers(questions, formRef.current),
        },
      });
      return;
    }
    onRespond({ behavior: "deny", message: "Dismissed by user" });
  }, [onRespond, permission.request.input, questions]);

  if (!questions) return null;
  if (readOnly) {
    return (
      <Card size="sm">
        <CardContent className="space-y-3">
          {questions.map((question, index) => (
            <div key={question.id || questionName(index)}>
              <p>{question.question}</p>
              <ul className="text-muted-foreground">
                {question.options.map((option) => (
                  <li key={option.label}>
                    {option.label} {option.description}
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </CardContent>
      </Card>
    );
  }
  const dismissLabel = resolveDismissLabel(questions, t("common.actions.dismiss"));
  return (
    <Card size="sm" data-testid="question-form-card">
      <CardContent>
        <Questionnaire ref={formRef} items={items} onSubmit={handleSubmit}>
          {questions.length > 1 ? <QuestionnaireProgress /> : null}
          {questions.map((question, index) => (
            <QuestionnaireItem
              key={question.id || questionName(index)}
              onStatusChange={items[index]?.onStatusChange}
              onChange={items[index]?.onChange}
              name={questionName(index)}
              required={items[index]?.required}
              multiple={question.multiSelect}
              disabled={isResponding}
            >
              <QuestionnaireTitle data-testid="question-form-current-question">
                {question.question}
                {question.allowEmpty ? (
                  <span className="ml-1 text-muted-foreground">
                    ({t("message.question.optional")})
                  </span>
                ) : null}
              </QuestionnaireTitle>
              {question.externalUrl ? (
                <a
                  href={question.externalUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="text-sm break-all underline underline-offset-4"
                  dir="ltr"
                >
                  {question.externalUrl}
                </a>
              ) : null}
              {question.externalUrl === "" ? (
                <p role="alert" className="text-sm text-destructive">
                  {t("message.question.externalBlocked")}
                </p>
              ) : null}
              <QuestionnaireChoices>
                {question.options.map((option) => (
                  <QuestionnaireChoice key={option.label} value={option.label}>
                    <span className="font-medium">
                      {question.externalUrl
                        ? t("message.question.externalConfirmed")
                        : option.label}
                    </span>
                    {option.description ? (
                      <span className="text-muted-foreground">{option.description}</span>
                    ) : null}
                  </QuestionnaireChoice>
                ))}
                {questionShowsTextInput(question) ? (
                  <QuestionnaireInput
                    aria-label={question.question}
                    placeholder={getQuestionInputPlaceholder({
                      question,
                      answerPlaceholder: t("message.question.answerPlaceholder"),
                      otherPlaceholder: t("message.question.otherPlaceholder"),
                    })}
                  />
                ) : null}
              </QuestionnaireChoices>
              <QuestionnaireError />
            </QuestionnaireItem>
          ))}
          <QuestionnaireActions className="flex w-full flex-wrap items-center justify-end gap-2 sm:min-h-8">
            <Button
              type="button"
              variant="outline"
              className="mr-auto"
              onClick={handleDismiss}
              disabled={isResponding}
              data-testid="question-form-dismiss"
            >
              {isResponding && respondingAction === "dismiss" ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <X data-icon="inline-start" />
              )}
              {dismissLabel}
            </Button>
            <QuestionnaireSkip disabled={isResponding} data-testid="question-form-skip">
              {t("message.question.skip")}
            </QuestionnaireSkip>
            <QuestionnairePrevious />
            {isElicitation ? (
              <Button
                type="button"
                variant="ghost"
                disabled={isResponding}
                data-testid="question-form-decline"
                onClick={handleDecline}
              >
                {isResponding && respondingAction === "decline" ? (
                  <Spinner data-icon="inline-start" />
                ) : null}
                {t("message.question.decline")}
              </Button>
            ) : null}
            <QuestionnaireNext data-testid="question-form-primary-action">
              {t("message.question.next")}
            </QuestionnaireNext>
            <QuestionnaireSubmit data-testid="question-form-primary-action" disabled={isResponding}>
              {isResponding && respondingAction === "submit" ? (
                <Spinner data-icon="inline-start" />
              ) : null}
              {t("message.question.submit")}
            </QuestionnaireSubmit>
          </QuestionnaireActions>
        </Questionnaire>
      </CardContent>
    </Card>
  );
}
