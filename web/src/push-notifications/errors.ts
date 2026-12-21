export type NotificationOperation =
  | "worker-lookup"
  | "worker-register"
  | "worker-update"
  | "worker-unavailable"
  | "worker-activation"
  | "worker-activation-timeout"
  | "worker-acknowledgement-timeout"
  | "worker-response"
  | "worker-message"
  | "subscription-read"
  | "subscription-create"
  | "subscription-remove"
  | "subscription-invalid"
  | "application-key-invalid"
  | "daemon-register"
  | "daemon-unregister"
  | "settings-load"
  | "settings-save"
  | "permission-request"
  | "push-connection"
  | "terminal-connection"
  | "terminal-lookup";

/** Structured diagnostics; callers render their own localized recovery copy. */
export class NotificationOperationError extends Error {
  constructor(
    readonly operation: NotificationOperation,
    cause?: unknown,
  ) {
    const detail = cause instanceof Error ? `: ${cause.message}` : "";
    super(`Notification operation failed (${operation})${detail}`, { cause });
    this.name = "NotificationOperationError";
  }
}

export async function notificationOperation<T>(
  operation: NotificationOperation,
  run: () => Promise<T>,
): Promise<T> {
  try {
    return await run();
  } catch (cause) {
    throw new NotificationOperationError(operation, cause);
  }
}
