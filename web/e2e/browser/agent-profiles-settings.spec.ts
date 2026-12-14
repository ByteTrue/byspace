import { expect, test } from "../support/fixtures";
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
  moveAgentProfileUp,
  openAgentProfileSettings,
  removeAgentProfile,
  seedAgentProfiles,
} from "../support/helpers/agent-profiles";

const MOCK_PROVIDER_LABEL = "Mock Load Test";

test.describe("Agent profiles settings", () => {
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
