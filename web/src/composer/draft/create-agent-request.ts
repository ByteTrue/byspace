import type { AgentSessionConfig } from "@/protocol/agent-types";
import type { AgentSnapshotPayload, CreateAgentRequestMessage } from "@/protocol/messages";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { encodeImages } from "@/attachments/encode-images";
import { enforceImageWireBudget } from "@/composer/attachments/image-wire-budget";
import type { UserMessageImageAttachment } from "@/types/stream";

export interface WorkspaceDraftAgentRequest {
  workspaceId: string;
  config: AgentSessionConfig;
  text: string;
  optimisticMessageId: string;
  images?: UserMessageImageAttachment[];
  attachments?: CreateAgentRequestMessage["attachments"];
}

/**
 * Shared by the workspace draft tab and by the new-workspace screen when it finishes creation
 * after the user has already navigated away and no draft tab will ever mount.
 */
export async function requestWorkspaceDraftAgent(
  connection: DaemonConnection,
  request: WorkspaceDraftAgentRequest,
): Promise<AgentSnapshotPayload> {
  const encoded = await encodeImages(request.images);
  const budgeted = await enforceImageWireBudget({
    connection,
    text: request.text,
    images: encoded ?? [],
    attachments: request.attachments ?? [],
    fileNames: (request.images ?? []).map((metadata) => metadata.fileName),
  });
  return await connection.createAgent({
    config: request.config,
    workspaceId: request.workspaceId,
    optimisticMessageId: request.optimisticMessageId,
    ...(request.text || budgeted.images.length > 0 || budgeted.attachments.length > 0
      ? { initialPrompt: request.text }
      : {}),
    ...(budgeted.images.length > 0 ? { images: budgeted.images } : {}),
    ...(budgeted.attachments.length > 0 ? { attachments: budgeted.attachments } : {}),
  });
}
