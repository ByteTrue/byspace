import { test } from "../support/fixtures";
import { expectManagedWorkspaceRecovery } from "../support/helpers/managed-workspace-recovery";

test.use({
  e2eWorkerIsolation: "managed-workspace-recovery",
  viewport: { width: 390, height: 844 },
});

test("restore a missing No project workspace at 390px", async ({ page, e2eWorkerConnection }) => {
  await expectManagedWorkspaceRecovery(page, e2eWorkerConnection);
});
