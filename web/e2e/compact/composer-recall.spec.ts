import { test } from "../support/fixtures";
import { checkComposerRecall } from "../support/helpers/composer-recall";

test("recall sent prompts until the draft is edited", async ({ page }) => {
  await checkComposerRecall(page);
});
