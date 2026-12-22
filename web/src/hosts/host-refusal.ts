import type { TFunction } from "i18next";
import type { DaemonHelloRejection } from "@/daemon/daemon-connection";

export interface HostRefusalPresentation {
  readonly title: string;
  readonly description: string | null;
  readonly hostMessage: string | null;
  readonly shortStatus: string;
  readonly canEnterPassword: boolean;
}

const KNOWN_REASONS = new Set([
  "password_required",
  "incorrect_password",
  "incompatible_protocol",
  "auth_required",
  "invalid_credential",
  "invalid_invite",
  "invite_expired",
  "account_revoked",
]);

export function canRecoverWithPassword(rejection: DaemonHelloRejection): boolean {
  if (rejection.reason === "incompatible_protocol") return false;
  return (
    rejection.reason === "password_required" ||
    rejection.reason === "incorrect_password" ||
    rejection.accepts.includes("password")
  );
}

function passwordLead(
  rejection: DaemonHelloRejection,
  passwordRequested: boolean | undefined,
): boolean {
  if (rejection.reason === "password_required" || rejection.reason === "incorrect_password") {
    return true;
  }
  if (rejection.accepts.includes("password")) {
    return !KNOWN_REASONS.has(rejection.reason) || passwordRequested === true;
  }
  return false;
}

function nonPasswordCopy(
  rejection: DaemonHelloRejection,
  hostName: string,
  t: TFunction,
): { title: string; description: string; shortStatus: string } {
  if (rejection.reason === "incompatible_protocol") {
    return {
      title: t("hostRefusal.updateRequired.title"),
      description: t("hostRefusal.updateRequired.incompatibleDescription"),
      shortStatus: t("hostRefusal.shortStatus.updateRequired"),
    };
  }
  switch (rejection.reason) {
    case "invalid_credential":
      return {
        title: t("hostRefusal.deviceNotRecognized.title"),
        description: t("hostRefusal.deviceNotRecognized.description", { hostName }),
        shortStatus: t("hostRefusal.shortStatus.inviteRequired"),
      };
    case "invite_expired":
      return {
        title: t("hostRefusal.inviteExpired.title"),
        description: t("hostRefusal.inviteExpired.description"),
        shortStatus: t("hostRefusal.shortStatus.inviteRequired"),
      };
    case "invalid_invite":
      return {
        title: t("hostRefusal.invalidInvite.title"),
        description: t("hostRefusal.invalidInvite.description"),
        shortStatus: t("hostRefusal.shortStatus.inviteRequired"),
      };
    case "account_revoked":
      return {
        title: t("hostRefusal.accessRevoked.title"),
        description: t("hostRefusal.accessRevoked.description"),
        shortStatus: t("hostRefusal.shortStatus.accessRevoked"),
      };
    case "auth_required":
      return {
        title: t("hostRefusal.inviteRequired.title"),
        description: t("hostRefusal.inviteRequired.description", { hostName }),
        shortStatus: t("hostRefusal.shortStatus.inviteRequired"),
      };
    default:
      return {
        title: t("hostRefusal.refusedByHost.title", { hostName }),
        description: t("hostRefusal.refusedByHost.description", { hostName }),
        shortStatus: t("hostRefusal.shortStatus.refused"),
      };
  }
}

export function resolveHostRefusal(options: {
  rejection: DaemonHelloRejection;
  hostName: string;
  t: TFunction;
  passwordRequested?: boolean;
}): HostRefusalPresentation {
  const { rejection, hostName, t } = options;
  const hostMessage =
    !KNOWN_REASONS.has(rejection.reason) && rejection.message
      ? t("hostRefusal.messageFromHost", { hostName, message: rejection.message })
      : null;

  if (passwordLead(rejection, options.passwordRequested)) {
    const incorrect = rejection.reason === "incorrect_password";
    return {
      title: incorrect
        ? t("hostRefusal.incorrectPassword.title")
        : t("hostRefusal.passwordRequired.title"),
      description: incorrect
        ? t("hostRefusal.incorrectPassword.description")
        : t("hostRefusal.passwordRequired.description"),
      hostMessage,
      shortStatus: t("hostRefusal.shortStatus.passwordRequired"),
      canEnterPassword: true,
    };
  }

  return {
    ...nonPasswordCopy(rejection, hostName, t),
    hostMessage,
    canEnterPassword: canRecoverWithPassword(rejection),
  };
}
