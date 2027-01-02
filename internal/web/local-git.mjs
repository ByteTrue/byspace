import { expect } from "@playwright/test";
import path from "node:path";
import { writeFileSync } from "node:fs";

export async function reviewLocalGit({ page, ui, root, tab, git, shots }) {
  const shot = async (name) => {
    if (shots) await page.screenshot({ path: path.join(shots, "local-" + name + ".png") });
  };
  try {
    await tab("changes_tree");
    const primary = ui("changes-primary-cta");
    await expect(primary).toHaveAttribute("aria-label", "Commit");
    await primary.click();
    await expect
      .poll(() => git("log", "-1", "--format=%s"), { timeout: 15000 })
      .toBe("Update files");
    expect(git("status", "--porcelain")).toBe("");
    const sha = git("rev-parse", "--short", "HEAD");
    console.log("PASS standalone Commit, repository-only identity and offline message fallback");
    await ui("commits-section-header").click();
    const row = ui("commit-row-" + sha);
    await expect(row).toContainText("Update files", { timeout: 12000 });
    await expect(row.getByTestId("commit-dot-local")).toBeVisible();
    await shot("history");
    await row.click();
    await expect(
      ui("commit-diff-panel").locator('[data-diff-header-path="audit.ts"]'),
    ).toBeInViewport({ timeout: 12000 });
    await shot("commit");
    console.log("PASS local-only history row and open commit diff");
    await ui("changes-diff-status-trigger").click();
    await ui("changes-diff-mode-uncommitted").click();
    writeFileSync(path.join(root, "staged.txt"), "staged\n");
    git("add", "staged.txt");
    const staged = ui("changes-tree-panel").getByText("staged.txt", { exact: true });
    await expect(staged).toBeVisible({ timeout: 12000 });
    for (const choice of ["Cancel", "Discard"]) {
      await staged.click({ button: "right" });
      if (choice === "Discard") await shot("discard");
      const reply = page.waitForEvent("dialog").then(async (dialog) => {
        const message = dialog.message();
        if (
          choice === "Discard" &&
          dialog.type() === "confirm" &&
          message === 'Discard changes?\n\nChanges to "staged.txt" will be permanently discarded.'
        )
          await dialog.accept();
        else await dialog.dismiss();
        expect(message).toBe(
          'Discard changes?\n\nChanges to "staged.txt" will be permanently discarded.',
        );
        return message;
      });
      await Promise.all([reply, ui("diff-tree-file-0-revert").click()]);
      if (choice === "Cancel") expect(git("diff", "--cached", "--name-only")).toBe("staged.txt");
    }
    await expect.poll(() => git("status", "--porcelain")).toBe("");
    await expect(staged).toHaveCount(0);
    console.log("PASS staged addition, cancel then confirm discard");
    for (let i = 0; i < 301; i++)
      writeFileSync(path.join(root, "note-" + String(i).padStart(3, "0") + ".txt"), "line\n");
    writeFileSync(path.join(root, "a.svg"), "<svg/>\n");
    writeFileSync(path.join(root, "b.txt"), "form\ffeed\n");
    writeFileSync(path.join(root, "c.txt"), ("x".repeat(1023) + "\n").repeat(600));
    const tree = ui("changes-tree-panel");
    await expect(tree.getByTestId("changes-selected-diff-stat")).toContainText("903", {
      timeout: 18000,
    });
    await expect(tree).toContainText("a.svg");
    await tree.getByText("a.svg", { exact: true }).click();
    await expect(
      ui("working-diff-panel").locator('[data-diff-header-path="a.svg"]'),
    ).toBeInViewport();
    await shot("list");
    for (const name of ["b.txt", "c.txt"]) {
      await tree.getByText(name, { exact: true }).click();
      await expect(
        ui("working-diff-panel").locator('[data-diff-header-path="' + name + '"]'),
      ).toBeInViewport();
    }
    await shot("large");
    console.log("PASS 301 small files plus SVG, control and 600 KiB text, 903 additions");
  } catch (e) {
    await shot("failure");
    console.log(
      (
        await ui("changes-tree-panel")
          .innerText({ timeout: 2000 })
          .catch(() => "")
      ).slice(0, 220),
    );
    throw e;
  }
}
