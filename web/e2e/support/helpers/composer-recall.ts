import { expect, type Page } from "@playwright/test";
import { composerLocator, expectComposerVisible } from "./composer";
import { openAgentRoute, seedMockAgentWorkspace } from "./mock-agent";

export async function checkComposerRecall(page: Page) {
  const older = "/help";
  const newer = "Review the suggested change";
  const agent = await seedMockAgentWorkspace({
    repoPrefix: "composer-recall-",
    title: "Composer recall",
    featureValues: { mockAssistantResponse: "Done." },
    initialPrompt: older,
  });
  try {
    const api = agent.connection.agent;
    await api.waitForFinish(agent.agentId, 30_000);
    await api.sendAgentMessage(agent.agentId, newer);
    await api.waitForFinish(agent.agentId, 30_000);
    await openAgentRoute(page, agent);
    await expectComposerVisible(page);
    const prompts = page.getByTestId("user-message");
    await expect(prompts.filter({ hasText: newer })).toBeVisible();
    const input = composerLocator(page);
    await input.focus();
    await input.dispatchEvent("keydown", { key: "ArrowUp", isComposing: true });
    await expect(input).toHaveValue("");
    await input.press("Control+ArrowUp");
    await expect(input).toHaveValue("");
    await input.press("ArrowUp");
    await expect(input).toHaveValue(newer);
    await input.press("ArrowUp");
    await expect(input).toHaveValue(older);
    await expect(page.getByTestId("composer-autocomplete-popover")).toBeHidden();
    await input.press("ArrowDown");
    await expect(input).toHaveValue(newer);
    await input.press("ArrowDown");
    await expect(input).toHaveValue("");
    await input.press("ArrowUp");
    await input.press("ControlOrMeta+z");
    await expect(input).toHaveValue("");
    await input.press("ArrowUp");
    await input.press("End");
    await input.press("!");
    await input.press("ArrowUp");
    await expect(input).toHaveValue(newer + "!");
    await expect(prompts).toHaveCount(2);
    const other = await api.createAgent({
      provider: "mock",
      cwd: agent.cwd,
      workspaceId: agent.workspaceId,
      modeId: "load-test",
      model: "ten-second-stream",
      title: "No sent prompts",
    });
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: other.id });
    await expectComposerVisible(page);
    await input.press("ArrowUp");
    await expect(input).toHaveValue("");
  } finally {
    await agent.cleanup();
  }
}
