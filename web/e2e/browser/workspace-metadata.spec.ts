import type { DaemonConnection } from "@/daemon/daemon-connection";
import { daemonTest, expect } from "../support/fixtures";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { seedWorkspace } from "../support/helpers/seed-connection";

daemonTest("metadata patches return committed keys to the caller and another client", async () => {
  const seeded = await seedWorkspace({ repoPrefix: "metadata-" });
  const { workspaceId } = seeded;
  try {
    const writer = await connectToDaemon<DaemonConnection>({ connectionIdPrefix: "metadata" });
    try {
      const client = writer.workspaceGit;
      await client.patchWorkspaceMetadata(workspaceId, { keep: true, remove: 1 });
      const saved = await client.patchWorkspaceMetadata(workspaceId, { remove: null });
      expect(saved).toEqual({ keep: true });
      const snapshot = await seeded.connection.workspaceGit.fetchWorkspaces();
      expect(snapshot.entries.find((entry) => entry.id === workspaceId)).toMatchObject({
        metadata: saved,
      });
      expect(await client.patchWorkspaceMetadata(workspaceId, { keep: null })).toEqual({});
      await expect(client.patchWorkspaceMetadata("missing", { a: 1 })).rejects.toThrow(
        /not found/i,
      );
    } finally {
      await writer.close();
    }
  } finally {
    await seeded.cleanup();
  }
});
