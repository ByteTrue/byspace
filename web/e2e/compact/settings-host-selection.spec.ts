import { test } from "../support/fixtures";
import { checkSettingsVisit } from "../support/helpers/settings-visit";

test("Devices follows the picker through General and Back on a phone", async ({ page }) => {
  test.setTimeout(180000);
  await checkSettingsVisit(page, "compact");
});
