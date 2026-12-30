import "../../index.css";
import { useCallback, useState } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import type { MutableDaemonConfig, MutableDaemonConfigPatch } from "@/protocol/messages";
import { Button } from "@/ui/button";
import { useShownModelsEditor } from "./use-shown-models";

function ShownModelsSettings() {
  const [config, setConfig] = useState<MutableDaemonConfig>({
    relayEndpoints: [],
    providers: { pi: { shownModels: ["model-b", "model-a"] } },
    metadataGeneration: { providers: [] },
    autoArchiveAfterMerge: false,
    idleRuntimeCleanup: true,
    resumeOnStartup: false,
    resumePrompt: "Resume working.",
    appendSystemPrompt: "",
    update: {
      autoCheck: true,
      autoDownload: true,
      idleAutoRestart: true,
      checkIntervalMinutes: 360,
    },
    keepAwake: "system",
    startAtLogin: false,
  });
  const patchConfig = useCallback(async (patch: MutableDaemonConfigPatch) => {
    setConfig((current) => ({
      ...current,
      providers: { ...current.providers, ...patch.providers },
    }));
  }, []);
  const editor = useShownModelsEditor({ provider: "pi", config, patchConfig });

  return (
    <>
      <output data-testid="shown-models">{JSON.stringify(editor.shownModels)}</output>
      <output data-testid="saved-models">{JSON.stringify(config.providers.pi.shownModels)}</output>
      <Button onClick={editor.reset}>Reset shown models</Button>
    </>
  );
}

let container: HTMLDivElement;
let root: Root;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  await page.viewport(1000, 700);
  vi.useFakeTimers();
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() =>
    root.render(
      <ToastProvider>
        <ShownModelsSettings />
      </ToastProvider>,
    ),
  );
});

afterEach(() => {
  flushSync(() => root.unmount());
  container.remove();
  vi.useRealTimers();
});

it("offers Undo for six seconds after reset and restores the previous shown models", async () => {
  await expect.element(page.getByTestId("shown-models")).toHaveTextContent('["model-b","model-a"]');
  await page.getByRole("button", { name: "Reset shown models", exact: true }).click();
  await expect.element(page.getByTestId("shown-models")).toHaveTextContent("[]");
  await expect.element(page.getByTestId("saved-models")).toHaveTextContent("[]");
  const notice = page.getByTestId("provider-shown-reset-toast");
  await expect.element(notice).toBeVisible();
  await expect.element(notice).toHaveTextContent("Showing all models");
  const undo = notice.getByTestId("provider-shown-reset-undo");
  await expect.element(undo).toHaveRole("button");
  await expect.element(undo).toHaveAccessibleName("Undo");

  flushSync(() => vi.advanceTimersByTime(5999));
  await expect.element(notice).toBeVisible();
  await undo.click();
  await expect.element(page.getByTestId("shown-models")).toHaveTextContent('["model-b","model-a"]');
  await expect.element(page.getByTestId("saved-models")).toHaveTextContent('["model-b","model-a"]');
  await expect.element(notice).not.toBeInTheDocument();
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
});

it("dismisses the reset notice after six seconds without restoring the models", async () => {
  await page.getByRole("button", { name: "Reset shown models", exact: true }).click();
  const notice = page.getByTestId("provider-shown-reset-toast");
  await expect.element(notice).toBeVisible();

  flushSync(() => vi.advanceTimersByTime(5999));
  await expect.element(notice).toBeVisible();
  flushSync(() => vi.advanceTimersByTime(1));
  await expect.element(notice).not.toBeInTheDocument();
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  await expect.element(page.getByTestId("shown-models")).toHaveTextContent("[]");
  await expect.element(page.getByTestId("saved-models")).toHaveTextContent("[]");
});
