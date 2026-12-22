import "../../index.css";
import React from "react";
import { createRoot, type Root } from "react-dom/client";
import { flushSync } from "react-dom";
import { afterEach, beforeEach, expect, it } from "vitest";
import { page, userEvent } from "vitest/browser";
import { I18nextProvider } from "react-i18next";
import { i18n } from "@/i18n/i18next";
import { TooltipProvider } from "@/ui/tooltip";
import type { AgentCapabilityFlags } from "@/protocol/agent-types";
import { RewindMenu, type RewindMode } from "./rewind-menu";

let root: Root;
let container: HTMLDivElement;
const requests: RewindMode[] = [];
const baseCapabilities: AgentCapabilityFlags = {
  supportsStreaming: true,
  supportsSessionPersistence: true,
  supportsDynamicModes: false,
  supportsMcpServers: false,
  supportsReasoningStream: true,
  supportsToolInvocations: true,
  supportsRewindConversation: false,
  supportsRewindFiles: false,
  supportsRewindBoth: false,
};

function render(capabilities: AgentCapabilityFlags) {
  flushSync(() =>
    root.render(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <RewindMenu
            capabilities={capabilities}
            rewoundText="Draft to restore"
            onRewind={({ mode }) => {
              requests.push(mode);
            }}
          />
        </TooltipProvider>
      </I18nextProvider>,
    ),
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  requests.length = 0;
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
});

afterEach(() => {
  flushSync(() => root.unmount());
  container.remove();
});

it("keeps unknown and explicit ACP rewind hidden across remount", () => {
  render(baseCapabilities);
  expect(document.querySelector('[data-testid="rewind-menu-trigger"]')).toBeNull();
  flushSync(() => root.unmount());
  root = createRoot(container);
  render({ ...baseCapabilities });
  expect(document.querySelector('[data-testid="rewind-menu-trigger"]')).toBeNull();
});

it("renders only the negotiated OpenCode v1 combined action after restore", async () => {
  render({ ...baseCapabilities, supportsRewindBoth: true });
  await userEvent.click(page.getByTestId("rewind-menu-trigger"));
  expect(document.querySelector('[data-testid="rewind-menu-conversation"]')).toBeNull();
  expect(document.querySelector('[data-testid="rewind-menu-files"]')).toBeNull();
  await userEvent.click(page.getByTestId("rewind-menu-both"));
  expect(requests).toEqual(["both"]);
  flushSync(() => root.unmount());
  root = createRoot(container);
  render({ ...baseCapabilities, supportsRewindBoth: true });
  await userEvent.click(page.getByTestId("rewind-menu-trigger"));
  await expect.element(page.getByTestId("rewind-menu-both")).toBeVisible();
  expect(document.querySelector('[data-testid="rewind-menu-conversation"]')).toBeNull();
});

it("updates menu actions when the negotiated adapter changes", async () => {
  render({ ...baseCapabilities, supportsRewindConversation: true, supportsRewindBoth: true });
  await userEvent.click(page.getByTestId("rewind-menu-trigger"));
  await expect.element(page.getByTestId("rewind-menu-conversation")).toBeVisible();
  render(baseCapabilities);
  expect(document.querySelector('[data-testid="rewind-menu-trigger"]')).toBeNull();
  expect(document.querySelector('[data-testid="rewind-menu-both"]')).toBeNull();
  expect(requests).toEqual([]);
});
