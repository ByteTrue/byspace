import { afterEach, describe, expect, it, vi } from "vitest";
import type { AttachmentStore } from "@/attachments/types";
import { __setAttachmentStoreForTests } from "@/attachments/store";
import { requestWorkspaceDraftAgent } from "./create-agent-request";

describe("requestWorkspaceDraftAgent", () => {
  afterEach(() => {
    __setAttachmentStoreForTests(null);
  });

  it("preserves an empty initial prompt when an image carries the content", async () => {
    const store: AttachmentStore = {
      storageType: "web-indexeddb",
      async save() {
        throw new Error("unexpected save");
      },
      async encodeBase64({ attachment }) {
        return attachment.id === "image-1" ? "aGVsbG8=" : "";
      },
      async resolvePreviewUrl() {
        return "";
      },
      async delete() {},
      async garbageCollect() {},
    };
    __setAttachmentStoreForTests(store);
    const createAgent = vi.fn().mockResolvedValue({});
    const connection = {
      agent: { createAgent },
      workspaceGit: {
        uploadFile: async () => ({ requestId: "upload", file: null, error: null }),
      },
    };

    await requestWorkspaceDraftAgent(connection, {
      workspaceId: "workspace-1",
      config: { provider: "pi", cwd: "/repo" },
      text: "",
      optimisticMessageId: "message-1",
      images: [
        {
          id: "image-1",
          mimeType: "image/png",
          storageType: "web-indexeddb",
          storageKey: "image-1",
          createdAt: 1,
        },
      ],
    });

    expect(createAgent).toHaveBeenCalledWith({
      config: { provider: "pi", cwd: "/repo" },
      workspaceId: "workspace-1",
      optimisticMessageId: "message-1",
      initialPrompt: "",
      images: [{ data: "aGVsbG8=", mimeType: "image/png" }],
    });
  });
});
