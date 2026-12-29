import { test } from "../support/fixtures";
import { checkSavedHostAccount } from "../support/helpers/saved-host-account";

test("saved Host shows only its signed-in account before Connections", async ({ page }) => {
  await checkSavedHostAccount(page, page.getByRole("button", { name: "Back", exact: true }));
});
