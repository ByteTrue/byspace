import { expect, test } from "../support/fixtures";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";

test("assistant paragraphs, headings and tables share a single block gap", async ({ page }) => {
  const agent = await seedMockAgentWorkspace({
    repoPrefix: "assistant-spacing-",
    title: "Assistant spacing",
    initialPrompt: "Check the build.",
    featureValues: {
      mockAssistantResponse:
        "检查 **配置**。\n\n构建完成。\n\n## 验证结果\n\n| 项目 | 状态 |\n| --- | --- |\n| 构建 | 通过 |",
    },
  });
  try {
    await agent.connection.agent.waitForFinish(agent.agentId, 30_000);
    await openAgentRoute(page, agent);
    const response = page.getByTestId("assistant-message");
    await expect(response.getByRole("table")).toBeVisible();
    await expect(response.getByRole("heading", { name: "验证结果" })).toHaveCSS(
      "border-bottom-width",
      "0px",
    );
    const gaps = await response.locator(".md-p, h2, table").evaluateAll((elements) => {
      const boxes = elements.map((element) => element.getBoundingClientRect());
      return boxes.slice(1).map((box, i) => box.top - boxes[i].bottom);
    });
    expect(gaps).toEqual([12, 12, 12]);
  } finally {
    await agent.cleanup();
  }
});
