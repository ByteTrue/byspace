import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { expect, it, onTestFinished } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import { CadenceEditor } from "./cadence-editor";

it.each([
  ["en", "Invalid minute step: use * or a range before /"],
  ["zh-CN", "Cron 步长必须写在 * 或范围后面，例如 */10 或 5-25/10。"],
])("shows the cron step correction and restores the preview in %s", async (language, message) => {
  const previousLanguage = i18n.language;
  await i18n.changeLanguage(language);
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  onTestFinished(async () => {
    root.unmount();
    node.remove();
    await i18n.changeLanguage(previousLanguage);
  });

  flushSync(() =>
    root.render(
      <I18nextProvider i18n={i18n}>
        <CadenceEditor
          value={{ type: "cron", expression: "0 9 * * *", timezone: "UTC" }}
          onChange={() => {}}
        />
      </I18nextProvider>,
    ),
  );

  const expression = page.getByTestId("cadence-cron-expression");
  await expression.fill("5/10 * * * *");
  await expect.element(page.getByRole("alert")).toHaveTextContent(message);
  await expect.element(page.getByText("5/10 * * * *", { exact: true })).not.toBeInTheDocument();

  await expression.fill("5-25/10 * * * *");
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  await expect.element(page.getByText("5-25/10 * * * *", { exact: true })).toBeVisible();
});
