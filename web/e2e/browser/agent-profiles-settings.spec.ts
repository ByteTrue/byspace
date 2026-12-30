import { expect, test } from "../support/fixtures";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { waitForConfirm } from "../support/helpers/confirm-dialog";
import {
  agentProfileRow,
  createAgentProfile,
  createAgentProfileFromEmptyState,
  editAgentProfile,
  expectAgentProfile,
  expectAgentProfileForm,
  expectAgentProfileOrder,
  expectAgentProfileTagsGone,
  expectNoAgentProfiles,
  expectHostAgentProfiles,
  moveAgentProfileUp,
  openAgentProfileSettings,
  removeAgentProfile,
  seedAgentProfiles,
} from "../support/helpers/agent-profiles";

const MOCK_PROVIDER_LABEL = "Mock Load Test";

test.describe("Agent profiles settings", () => {
  test("resizing keeps an opened profile draft", async ({ page }, testInfo) => {
    const seed = await seedAgentProfiles([
      { id: "agent_profile_resize", name: "Resize profile", provider: "mock" },
    ]);
    try {
      await page.setViewportSize({ width: 1440, height: 900 });
      await openAgentProfileSettings(page);
      await agentProfileRow(page, "Resize profile").click();
      const name = page.getByTestId("agent-profile-name-input");
      await name.fill("Draft across widths");
      const selectedHostRoute = page.url();
      await page.screenshot({ path: testInfo.outputPath("profile-desktop.png") });
      await page.setViewportSize({ width: 1239, height: 900 });
      await expect(name).toHaveValue("Draft across widths");
      await page.setViewportSize({ width: 1240, height: 900 });
      await expect(name).toHaveValue("Draft across widths");
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(page.getByTestId("agent-profile-edit-modal")).toBeVisible();
      await expect(name).toHaveValue("Draft across widths");
      await expect(page).toHaveURL(selectedHostRoute);
      await page.screenshot({ path: testInfo.outputPath("profile-compact.png") });
      await page.setViewportSize({ width: 1440, height: 900 });
      await expect(page.getByTestId("agent-profile-drawer")).toBeVisible();
      await expect(name).toHaveValue("Draft across widths");
    } finally {
      await seed.restore();
    }
  });

  test("a second client can remove the source without closing the draft", async ({ page }) => {
    const source = { id: "agent_profile_removed", name: "Removed profile", provider: "mock" };
    const sibling = { id: "agent_profile_survivor", name: "Surviving profile", provider: "mock" };
    const seed = await seedAgentProfiles([source, sibling]);
    try {
      await page.setViewportSize({ width: 1440, height: 900 });
      await openAgentProfileSettings(page);
      await agentProfileRow(page, source.name).click();
      const editor = page.getByTestId("agent-profile-drawer");
      const name = editor.getByTestId("agent-profile-name-input");
      await name.fill("Orphaned draft");

      const otherClient = await seedAgentProfiles([sibling]);
      try {
        await expect(agentProfileRow(page, source.name)).toHaveCount(0);
        await expect(name).toHaveValue("Orphaned draft");
        await expect(editor.getByRole("status")).toContainText("removed");
        await expect(editor.getByTestId("agent-profile-save-button")).toBeDisabled();
        await page.keyboard.press("Escape");
        await (await waitForConfirm(page)).dismiss();
        await expect(name).toHaveValue("Orphaned draft");
        await expectHostAgentProfiles([sibling]);
      } finally {
        await otherClient.restore();
      }
    } finally {
      await seed.restore();
    }
  });

  test("save rechecks a source changed before the browser receives the update", async ({
    page,
  }) => {
    const gate = await installDaemonWebSocketGate(page);
    const source = { id: "agent_profile_stale", name: "Original profile", provider: "mock" };
    const sibling = { id: "agent_profile_sibling", name: "Sibling profile", provider: "mock" };
    const seed = await seedAgentProfiles([source, sibling]);
    try {
      await page.setViewportSize({ width: 1440, height: 900 });
      await openAgentProfileSettings(page);
      await agentProfileRow(page, source.name).click();
      const editor = page.getByTestId("agent-profile-drawer");
      const name = editor.getByTestId("agent-profile-name-input");
      await name.fill("Local edit");
      const save = editor.getByTestId("agent-profile-save-button");
      await expect(save).toBeEnabled();

      gate.setServerMessageSuppressed("status", true);
      const remote = [
        { ...sibling, notes: "Remote sibling note" },
        { ...source, name: "Remote edit" },
      ];
      const otherClient = await seedAgentProfiles(remote);
      try {
        await save.click();
        await expect(editor.getByTestId("agent-profile-submit-error")).toContainText("changed");
        await expect(name).toHaveValue("Local edit");
        await expectHostAgentProfiles(remote);
        await expect(save).toBeDisabled();
      } finally {
        gate.setServerMessageSuppressed("status", false);
        await otherClient.restore();
      }
    } finally {
      await seed.restore();
    }
  });

  test("an interrupted save keeps the draft for an explicit retry after reconnect", async ({
    page,
  }) => {
    const gate = await installDaemonWebSocketGate(page);
    const source = {
      id: "agent_profile_retry",
      name: "Retry profile",
      provider: "mock",
      model: "one-minute-stream",
      modeId: "approval-test",
      tier: "standard" as const,
      notes: "Synthetic note",
      systemPrompt: "Synthetic launch prompt",
      featureValues: { opaque: { mode: "fixture" } },
    };
    const sibling = { id: "agent_profile_retry_sibling", name: "Retry sibling", provider: "mock" };
    const seed = await seedAgentProfiles([source, sibling]);
    try {
      await page.setViewportSize({ width: 1440, height: 900 });
      await openAgentProfileSettings(page);
      await agentProfileRow(page, source.name).click();
      const editor = page.getByTestId("agent-profile-drawer");
      const name = editor.getByTestId("agent-profile-name-input");
      const save = editor.getByTestId("agent-profile-save-button");
      await name.fill("Retried edit");
      gate.holdNextServerMessage("daemon.config.get.response");
      await save.click();
      await gate.waitForHeldServerMessage("daemon.config.get.response");
      await expect(save).toBeDisabled();
      await page.keyboard.press("Escape");
      await expect(page.getByRole("alertdialog")).toHaveCount(0);

      await gate.drop();
      await expect(editor.getByRole("status")).toContainText("Connect to this host");
      await expect(name).toHaveValue("Retried edit");
      await expect(save).toBeDisabled();

      const remoteSibling = { ...sibling, notes: "Retained sibling edit" };
      const otherClient = await seedAgentProfiles([remoteSibling, source]);
      try {
        gate.restore();
        await expect(save).toBeEnabled({ timeout: 30_000 });
        await expect(name).toHaveValue("Retried edit");
        await expectHostAgentProfiles([remoteSibling, source]);
        await save.click();
        await expect(editor).toHaveCount(0);
        await expect(agentProfileRow(page, "Retried edit")).toBeFocused();
        await expectHostAgentProfiles([remoteSibling, { ...source, name: "Retried edit" }]);
        await page.reload();
        await expectAgentProfileOrder(page, [remoteSibling.name, "Retried edit"]);
      } finally {
        await otherClient.restore();
      }
    } finally {
      gate.restore();
      await seed.restore();
    }
  });

  test("compact Duplicate copies the saved profile and discard returns focus to its row", async ({
    page,
  }) => {
    const source = {
      id: "agent_profile_copy_source",
      name: "Compact source",
      provider: "mock",
      notes: "A saved note",
      systemPrompt: "A saved launch prompt",
    };
    const seed = await seedAgentProfiles([source]);
    try {
      await page.setViewportSize({ width: 1440, height: 900 });
      await openAgentProfileSettings(page);
      await page.setViewportSize({ width: 390, height: 844 });
      const selectedHostRoute = page.url();
      await agentProfileRow(page, source.name).click();
      const editor = page.getByTestId("agent-profile-edit-modal");
      const name = editor.getByTestId("agent-profile-name-input");
      await name.fill("Local draft of the source");
      const duplicate = editor.getByTestId("agent-profile-modal-duplicate");

      await duplicate.click();
      await (await waitForConfirm(page)).dismiss();
      await expect(name).toHaveValue("Local draft of the source");
      await expectHostAgentProfiles([source]);
      await duplicate.click();
      await (await waitForConfirm(page)).accept();
      const copyName = "Compact source copy";
      await expect(name).toHaveValue(copyName);
      const copyRow = agentProfileRow(page, copyName);
      // The modal keeps the roster in its place while the new copy is the active editor.
      const copyTestId = await copyRow.getAttribute("data-testid");
      expect(copyTestId).toMatch(/^agent-profile-row-agent_profile_/);
      const copyId = copyTestId!.replace("agent-profile-row-", "");
      expect(copyId).not.toBe(source.id);
      await expectHostAgentProfiles([source, { ...source, id: copyId, name: copyName }]);

      await name.fill("A draft of the copy");
      await page.keyboard.press("Escape");
      await (await waitForConfirm(page)).accept();
      await expect(editor).toHaveCount(0);
      await expect(copyRow).toBeFocused();
      await expect(page).toHaveURL(selectedHostRoute);
    } finally {
      await seed.restore();
    }
  });

  test("mobile profile cancel preserves a dirty draft and discard closes it", async ({ page }) => {
    const seed = await seedAgentProfiles([]);
    try {
      await openAgentProfileSettings(page);
      await page.setViewportSize({ width: 390, height: 844 });
      await page.getByTestId("agent-profiles-add-button").click();
      const modal = page.getByTestId("agent-profile-edit-modal");
      const input = modal.getByTestId("agent-profile-name-input");
      await input.fill("Draft on mobile");
      await modal.getByTestId("agent-profile-cancel-button").click();
      await (await waitForConfirm(page)).dismiss();
      await expect(input).toHaveValue("Draft on mobile");
      await modal.getByTestId("agent-profile-cancel-button").click();
      await (await waitForConfirm(page)).accept();
      await expect(modal).toHaveCount(0);
    } finally {
      await seed.restore();
    }
  });

  test("leaving a dirty editor confirms once and cancel preserves the draft", async ({ page }) => {
    const seed = await seedAgentProfiles([
      {
        id: "agent_profile_e2e_guard",
        name: "Guarded profile",
        icon: "🎨",
        provider: "mock",
        model: "one-minute-stream",
        notes: "Original notes",
      },
      {
        id: "agent_profile_e2e_other",
        name: "Other profile",
        icon: "🔎",
        provider: "mock",
        model: "one-minute-stream",
      },
    ]);
    try {
      await page.setViewportSize({ width: 1440, height: 960 });
      await openAgentProfileSettings(page);
      await agentProfileRow(page, "Guarded profile").click();
      const editor = page.getByTestId("agent-profile-drawer");
      const name = editor.getByTestId("agent-profile-name-input");
      await name.fill("Unsaved draft");

      await editor.getByTestId("agent-profile-drawer-next").click();
      const next = await waitForConfirm(page);
      expect(next.message()).toContain("Unsaved draft");
      await next.dismiss();
      await expect(name).toHaveValue("Unsaved draft");

      await page.keyboard.press("Alt+ArrowDown");
      await (await waitForConfirm(page)).accept();
      await expect(name).toHaveValue("Other profile");
      await name.fill("Another draft");
      await page.keyboard.press("Alt+ArrowUp");
      await (await waitForConfirm(page)).dismiss();
      await expect(name).toHaveValue("Another draft");

      await agentProfileRow(page, "Guarded profile").click();
      await (await waitForConfirm(page)).accept();
      await expect(name).toHaveValue("Guarded profile");
      await name.fill("Unsaved draft");
      await editor.getByTestId("agent-profile-drawer-more").click();
      await page.getByTestId("agent-profile-drawer-duplicate").click();
      await (await waitForConfirm(page)).dismiss();
      await expect(name).toHaveValue("Unsaved draft");
      await expect(agentProfileRow(page, "Guarded profile copy")).toHaveCount(0);

      await editor.getByTestId("agent-profile-drawer-more").click();
      await page.getByTestId("agent-profile-drawer-remove").click();
      const removal = await waitForConfirm(page);
      expect(removal.message()).toContain('Remove "Guarded profile"?');
      await removal.dismiss();
      await expect(name).toHaveValue("Unsaved draft");

      // The exiting alert still owns Escape until Radix unmounts it.
      await expect(page.getByRole("alertdialog", { includeHidden: true })).toHaveCount(0);
      await name.focus();
      await page.keyboard.press("Escape");
      await (await waitForConfirm(page)).dismiss();
      await expect(name).toHaveValue("Unsaved draft");
      await expect(name).toBeFocused();
      await page.getByTestId("agent-profiles-add-button").click();
      await (await waitForConfirm(page)).accept();
      await expect(name).toHaveValue("");
      await name.fill("Incomplete draft");
      await page.getByTestId("settings-section-general").click();
      await (await waitForConfirm(page)).dismiss();
      await expect(name).toHaveValue("Incomplete draft");
      await page.goBack();
      await (await waitForConfirm(page)).accept();
      await expect(editor).toHaveCount(0);
    } finally {
      await seed.restore();
    }
  });

  test("host owner creates, edits, reorders and removes agent profiles", async ({ page }) => {
    // The journey owns the list, so it starts from an empty one whatever the
    // worker ran before, and hands it back untouched.
    const seed = await seedAgentProfiles([]);

    try {
      await test.step("the section starts empty", async () => {
        await openAgentProfileSettings(page);
        await expectNoAgentProfiles(page);
      });

      await test.step("create a profile from the modal", async () => {
        await createAgentProfileFromEmptyState(page, {
          name: "UI work",
          provider: MOCK_PROVIDER_LABEL,
          model: "Ten second stream",
          thinking: "High",
          mode: "Approval test",
          notes: "Use for UI work — components, layout and design tokens.",
        });
        await expectAgentProfile(page, {
          name: "UI work",
          tags: [MOCK_PROVIDER_LABEL, "Ten second stream", "Approval test", "High"],
          notes: "Use for UI work — components, layout and design tokens.",
        });
      });

      await test.step("editing to a model without thinking levels drops the level", async () => {
        await editAgentProfile(page, "UI work", {
          model: "One minute stream",
          notes: "Now for quick checks.",
        });
        await expectAgentProfile(page, {
          name: "UI work",
          tags: [MOCK_PROVIDER_LABEL, "One minute stream", "Approval test"],
          notes: "Now for quick checks.",
        });
        await expectAgentProfileTagsGone(page, {
          name: "UI work",
          tags: ["Ten second stream", "High"],
        });
      });

      await test.step("the edit form reopens on what was stored", async () => {
        await expectAgentProfileForm(page, "UI work", {
          provider: MOCK_PROVIDER_LABEL,
          model: "One minute stream",
          mode: "Approval test",
          notes: "Now for quick checks.",
        });
      });

      await test.step("a second profile lands below the first", async () => {
        await createAgentProfile(page, {
          name: "Deep review",
          provider: MOCK_PROVIDER_LABEL,
          model: "Five minute stream",
        });
        await expectAgentProfileOrder(page, ["UI work", "Deep review"]);
      });

      await test.step("reorder puts the second profile on top", async () => {
        await moveAgentProfileUp(page, "Deep review");
        await expectAgentProfileOrder(page, ["Deep review", "UI work"]);
      });

      await test.step("removing a profile confirms by name", async () => {
        await removeAgentProfile(page, "UI work");
        await expectAgentProfileOrder(page, ["Deep review"]);
      });

      await test.step("removing the last profile returns the empty state", async () => {
        await removeAgentProfile(page, "Deep review");
        await expectNoAgentProfiles(page);
      });
    } finally {
      await seed.restore();
    }
  });
});
