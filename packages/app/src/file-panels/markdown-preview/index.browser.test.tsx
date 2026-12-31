import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { preloadMarkdownParser } from "react-native-enriched-markdown";
import { afterEach, expect, it } from "vitest";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import { FileMarkdownPreview } from "./index";

afterEach(cleanup);

it("renders front matter separately and replaces the preview when the source changes", async () => {
  await preloadMarkdownParser();
  const client = new QueryClient();
  const preview = (source: string) => (
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <ToastProvider>
          <FileMarkdownPreview filePath="sample.md" source={source} />
        </ToastProvider>
      </I18nextProvider>
    </QueryClientProvider>
  );
  const view = render(preview("---\nname: sample-title\n---\n# First\n\n**Important**"));
  const frame = view.getByTestId("markdown-preview-frame");
  expect(view.getByTestId("markdown-front-matter").textContent).toContain("sample-title");
  await expect.poll(() => frame.querySelector("strong")?.textContent).toBe("Important");
  expect(frame.textContent?.split("sample-title")).toHaveLength(2);
  view.rerender(preview("Second with `inline`"));
  await expect.poll(() => frame.querySelector("code")?.textContent).toBe("inline");
  expect(view.queryByTestId("markdown-front-matter")).toBeNull();
  expect(frame.textContent).not.toContain("Important");
});
