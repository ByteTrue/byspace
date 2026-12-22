import { expect, test } from "../support/fixtures";
import { parseConnectionOfferFromUrl } from "@/protocol/connection-offer";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { preparePairingHost } from "../support/helpers/pair-device";

test("creates a single-use invite from the pair-or-invite flow and revokes it from shared access", async ({
  page,
}) => {
  const daemon = await startIsolatedHostDaemon("pair-or-invite", {
    // A relay endpoint lets the host mint a relay pairing offer; the link is never dialed here.
    mutableRelay: { enabled: true, endpoint: "127.0.0.1:9" },
  });
  try {
    await preparePairingHost(page, daemon);
    const pairButton = page.getByTestId("devices-pair-button");
    await expect(pairButton).toBeVisible({ timeout: 20_000 });
    await pairButton.click();

    const sheet = page.getByTestId("pair-or-invite-sheet");
    await expect(sheet).toBeVisible();
    const otherButton = page.getByTestId("pair-or-invite-audience-other");
    await expect(otherButton).toBeEnabled({ timeout: 15_000 });
    await otherButton.click();

    const nameInput = page.getByTestId("pair-or-invite-name");
    await nameInput.fill("Alice");
    await expect(page.getByTestId("pair-or-invite-role-collaborator")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    const createButton = page.getByTestId("pair-or-invite-create");
    await expect(createButton).toBeEnabled();
    await createButton.click();

    await expect(page.getByTestId("pair-or-invite-link")).toBeVisible({ timeout: 15_000 });
    const linkValue = await page.getByTestId("pair-or-invite-link").inputValue();
    const offer = parseConnectionOfferFromUrl(linkValue);
    expect(offer).not.toBeNull();
    expect(offer?.serverId).toBe(daemon.serverId);
    expect(offer?.invite).toMatch(/^byspace_inv_/);
    expect(linkValue).toContain("#offer=");
    await expect(page.getByTestId("pair-or-invite-expiry")).toContainText("Single-use");
    await expect(page.getByRole("img", { name: /QR code/i })).toBeVisible();

    await page.getByTestId("pair-or-invite-done").click();
    await expect(sheet).toHaveCount(0);

    const invitationRow = page.locator('[data-testid^="devices-invitation-"]');
    await expect(invitationRow).toHaveCount(1, { timeout: 15_000 });
    await expect(invitationRow).toContainText("Alice");
    const invitationId = await invitationRow.getAttribute("data-testid");
    expect(invitationId).toBeTruthy();
    await page
      .locator(
        `[data-testid="devices-revoke-invitation-${invitationId!.replace("devices-invitation-", "")}"]`,
      )
      .click();
    await page.getByTestId("confirm-dialog-confirm").click();
    await expect(invitationRow).toHaveCount(0, { timeout: 15_000 });
  } finally {
    await daemon.close();
  }
});
