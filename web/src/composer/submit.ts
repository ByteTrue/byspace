import { DeliveryUnconfirmedError } from "@/daemon/delivery-error";
import { i18n } from "@/i18n/i18next";

export type AgentInputSubmitResult = "noop" | "queued" | "submitted" | "failed";

export interface AgentInputSubmitActionInput<TAttachment> {
  message: string;
  attachments: TAttachment[];
  hasExternalContent?: boolean;
  allowEmptySubmit?: boolean;
  submitBehavior?: "clear" | "preserve-and-lock" | "retry";
  captureDraft?: () => () => boolean;
  onUnconfirmed?: (restore: () => boolean) => void;
  onRetryAvailable?: (input: {
    message: string;
    attachments: TAttachment[];
    error: string;
  }) => void;
  forceSend?: boolean;
  isAgentRunning: boolean;
  canSubmit: boolean;
  queueMessage: (input: { message: string; attachments: TAttachment[] }) => void;
  submitMessage: (input: { message: string; attachments: TAttachment[] }) => Promise<void>;
  clearDraft: (lifecycle: "sent" | "abandoned") => void;
  setUserInput: (text: string) => void;
  setAttachments: (attachments: TAttachment[]) => void;
  setSendError: (message: string | null) => void;
  setIsProcessing: (isProcessing: boolean) => void;
  onSubmitError?: (error: unknown) => void;
  failedToSendMessage?: string;
}

function recoverFailedSubmit<TAttachment>(
  input: AgentInputSubmitActionInput<TAttachment>,
  error: unknown,
  trimmedMessage: string,
  draftUnchanged?: () => boolean,
): void {
  const attachments = input.attachments;
  input.onSubmitError?.(error);
  if (error instanceof DeliveryUnconfirmedError && input.submitBehavior !== "preserve-and-lock") {
    if (draftUnchanged) {
      input.onUnconfirmed?.(() => {
        if (!draftUnchanged()) return false;
        input.setUserInput(trimmedMessage);
        input.setAttachments(attachments);
        return true;
      });
    }
    return;
  }
  const errorMessage =
    error instanceof Error
      ? error.message
      : (input.failedToSendMessage ?? i18n.t("composer.errors.failedToSend"));
  if (input.submitBehavior === "retry" || draftUnchanged?.() === false) {
    if (input.onRetryAvailable) {
      input.onRetryAvailable({ message: trimmedMessage, attachments, error: errorMessage });
      return;
    }
  } else if (input.submitBehavior !== "preserve-and-lock") {
    input.setUserInput(trimmedMessage);
    input.setAttachments(attachments);
  }
  input.setSendError(errorMessage);
}

export async function submitAgentInput<TAttachment>(
  input: AgentInputSubmitActionInput<TAttachment>,
): Promise<AgentInputSubmitResult> {
  const trimmedMessage = input.message.trim();
  const attachments = input.attachments;
  const retry = input.submitBehavior === "retry";
  const shouldClearOnSubmit = !retry && input.submitBehavior !== "preserve-and-lock";

  if (
    !trimmedMessage &&
    attachments.length === 0 &&
    !input.hasExternalContent &&
    !input.allowEmptySubmit
  ) {
    return "noop";
  }

  if (!input.canSubmit) {
    return "noop";
  }

  if (input.isAgentRunning && !input.forceSend) {
    if (retry) return "noop";
    input.queueMessage({ message: trimmedMessage, attachments });
    if (shouldClearOnSubmit) {
      input.setUserInput("");
      input.setAttachments([]);
    }
    return "queued";
  }

  // Clear immediately so the submitted timeline row and composer state stay in sync.
  if (shouldClearOnSubmit) {
    input.setUserInput("");
    input.setAttachments([]);
  }
  const draftUnchanged = shouldClearOnSubmit ? input.captureDraft?.() : undefined;
  input.setSendError(null);
  input.setIsProcessing(true);

  try {
    await input.submitMessage({ message: trimmedMessage, attachments });
    if (!retry && (draftUnchanged?.() ?? true)) input.clearDraft("sent");
    input.setIsProcessing(false);
    return "submitted";
  } catch (error) {
    recoverFailedSubmit(input, error, trimmedMessage, draftUnchanged);
    input.setIsProcessing(false);
    return "failed";
  }
}
