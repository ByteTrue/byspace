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

// Read the stable RPC code structurally so archive failure policy does not depend on the
// daemon connection module.
function readArchiveAgentRpcCode(error: unknown): string | undefined {
  if (!(error instanceof Error) || error.name !== "DaemonRpcError" || !("code" in error)) {
    return undefined;
  }
  return typeof error.code === "string" ? error.code : undefined;
}

function classifyArchiveAgentRpcCode(code: string | undefined): ArchiveAgentFailureKind {
  switch (code) {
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

export function classifyArchiveAgentFailure(error: unknown): ArchiveAgentFailureKind {
  if (error instanceof ArchiveAgentConnectionUnavailableError) {
    return "connection";
  }
  return classifyArchiveAgentRpcCode(readArchiveAgentRpcCode(error));
}
