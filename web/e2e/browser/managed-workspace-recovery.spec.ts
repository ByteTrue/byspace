import { test } from "../support/fixtures";
import { expectManagedWorkspaceRecovery } from "../support/helpers/managed-workspace-recovery";

test.use({
  e2eWorkerIsolation: "managed-workspace-recovery",
  viewport: { width: 1440, height: 900 },
});

test("restore a missing No project workspace at 1440px", async ({ page, e2eWorkerConnection }) => {
  await expectManagedWorkspaceRecovery(page, e2eWorkerConnection);
});
