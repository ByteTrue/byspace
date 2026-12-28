import type { Page } from "@playwright/test";

interface NewHostOfferInput {
  password: string;
  serverId: string;
  relayEndpoint: string;
}

// The deployment smoke and the fresh-browser E2E must follow the same trust prompt.
export async function submitNewHostOffer(page: Page, input: NewHostOfferInput): Promise<void> {
  await page.getByTestId("pair-link-daemon-password-input").fill(input.password);
  await page.getByTestId("pair-link-submit").click();

  // Key replacement also has a Connect button. Only accept the expected new Host.
  const confirmation = page
    .getByTestId("host-confirmation")
    .filter({ has: page.getByTestId("host-confirmation-cancel") })
    .filter({ has: page.getByText(input.serverId, { exact: true }) })
    .filter({ has: page.getByText(input.relayEndpoint, { exact: true }) });
  await confirmation.getByTestId("host-confirmation-connect").click({ timeout: 30_000 });
}
