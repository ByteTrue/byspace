import { DaemonRpcError } from "@/rpc/error";

export type ArchiveAgentFailureKind =
  | "connection"
  | "chiefSession"
  | "notFound"
  | "permission"
  | "storage"
  | "unknown";

export class ArchiveAgentConnectionUnavailableError extends Error {
  constructor() {
    super("Archive agent connection unavailable");
    this.name = "ArchiveAgentConnectionUnavailableError";
  }
}

export class ArchiveAgentFailureReportedError extends Error {
  constructor(cause: unknown) {
    super("Archive agent failure already reported to the user", { cause });
    this.name = "ArchiveAgentFailureReportedError";
  }
}

export function classifyArchiveAgentFailure(error: unknown): ArchiveAgentFailureKind {
  if (error instanceof ArchiveAgentConnectionUnavailableError) {
    return "connection";
  }
  if (!(error instanceof DaemonRpcError)) {
    return "unknown";
  }
  switch (error.code) {
    case "agent_archive_storage":
      return "storage";
    case "chief_main_session":
      return "chiefSession";
    case "agent_not_found":
      return "notFound";
    case "access_denied":
    case "permission_denied":
      return "permission";
    default:
      return "unknown";
  }
}
