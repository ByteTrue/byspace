import { codexTierTest, runCodexTierControls } from "../support/helpers/codex-tier-controls";

const test = codexTierTest("0.155.0");

test.use({ viewport: { width: 1280, height: 900 } });

test.describe("Codex 0.155.0 native Speed picker", () => {
  test("retains supported Fast, persists Normal, gates Flex and restores controls", async ({
    page,
    codexPeer,
  }, testInfo) => {
    await runCodexTierControls({ page, codexPeer, testInfo, version: "0.155.0" });
  });
});
