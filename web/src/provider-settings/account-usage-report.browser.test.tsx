import { createRoot, type Root } from "react-dom/client";
import { flushSync } from "react-dom";
import { afterEach, expect, it } from "vitest";
import { I18nextProvider } from "react-i18next";
import { i18n } from "@/i18n/i18next";
import { ProviderAccountUsageSchema } from "@/protocol/messages";
import { SettingsCard } from "@/components/settings";
import { AccountUsageReport } from "./account-usage-report";
import fixtures from "./testdata/authorized-usage.json";

let root: Root | undefined;
afterEach(() => {
  root?.unmount();
  root = undefined;
  document.body.replaceChildren();
});

// Prepared browser proof: shared fixtures are also asserted against the real Go
// RPC output. This renders the production report rows, with no remote transport.
it("renders separate money and regional quota rows, then replaces a failed report", async () => {
  await i18n.changeLanguage("en");
  const reports = fixtures.map((fixture) => ProviderAccountUsageSchema.parse(fixture.report));
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() =>
    root?.render(
      <I18nextProvider i18n={i18n}>
        {reports.map((report) => (
          <section key={report.id} data-testid={report.sourceId}>
            <h2>{report.accountLabel}</h2>
            <SettingsCard>
              <AccountUsageReport report={report} />
            </SettingsCard>
          </section>
        ))}
      </I18nextProvider>,
    ),
  );
  const key = container.querySelector('[data-testid="usage:key"]');
  const credits = container.querySelector('[data-testid="usage:credits"]');
  const quota = container.querySelector('[data-testid="usage:quota"]');
  expect(key?.textContent).toContain("$0.00");
  expect(key?.textContent).toContain("$5.50");
  expect(key?.textContent).not.toContain("%");
  expect(credits?.textContent).toContain("$74.75");
  expect(credits?.textContent).not.toContain("$5.50");
  expect(quota?.textContent).toContain("8%");
  expect(quota?.textContent).toContain("19%");
  expect(quota?.textContent).toContain("2026-12-08T12:00:15.319Z");
  expect(quota?.textContent).not.toContain("$");

  const failed = ProviderAccountUsageSchema.parse({
    ...reports[0],
    status: "error",
    error:
      "Dedicated usage key file is unavailable; provision the configured integration and retry.",
    windows: [],
    balances: [],
  });
  flushSync(() =>
    root?.render(
      <I18nextProvider i18n={i18n}>
        <SettingsCard>
          <AccountUsageReport report={failed} />
        </SettingsCard>
      </I18nextProvider>,
    ),
  );
  expect(container.textContent).toContain("Dedicated usage key file is unavailable");
  expect(container.textContent).not.toContain("$0.00");
});
