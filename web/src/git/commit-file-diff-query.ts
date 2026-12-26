import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import { checkoutCommitFileDiffQueryKey, COMMIT_FILE_DIFF_STALE_TIME } from "./query-keys";
import { shareCommitFileDiff } from "./diff-sharing";

export function commitFileDiffQueryOptions(input: {
  serverId: string;
  cwd: string;
  sha: string;
  path: string;
  connection: Pick<WorkspaceGitClient, "getCommitFileDiff"> | null;
  enabled: boolean;
}) {
  return {
    queryKey: checkoutCommitFileDiffQueryKey(input.serverId, input.cwd, input.sha, input.path),
    queryFn: () => {
      if (!input.connection) throw new Error("Host disconnected");
      return input.connection.getCommitFileDiff(input.cwd, input.sha, input.path);
    },
    enabled: input.enabled,
    gcTime: COMMIT_FILE_DIFF_STALE_TIME,
    // Only successful file bodies are immutable. Null/error results can recover.
    immutableWhen: (data: Awaited<ReturnType<WorkspaceGitClient["getCommitFileDiff"]>>) =>
      data.file !== null,
    dataShape: "value" as const,
    refetchOnWindowFocus: false,
    structuralSharing: shareCommitFileDiff,
  };
}
