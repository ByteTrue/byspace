import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it, vi } from "vitest";
import { i18n, loadLocale } from "@/i18n/i18next";
import { ParentAgentPill } from "./pill";

const parent = vi.hoisted(() => ({
  label: null as string | null,
  statusBucket: null,
  open: vi.fn(),
}));
vi.mock("./use-parent-agent", () => ({ useParentAgent: () => parent }));
vi.mock("@/composer/tracks", () => ({ ComposerTrackMark: () => null }));

afterEach(cleanup);

for (const locale of ["en", "zh-CN", "ja"] as const) {
  it.each([null, "", "   ", "Design notes"])(
    `renders one localized back action in ${locale} for title %j`,
    async (title) => {
      await loadLocale(locale);
      const t = i18n.getFixedT(locale);
      const localized = i18n.cloneInstance();
      await localized.changeLanguage(locale);
      parent.label = title;
      render(
        <I18nextProvider i18n={localized}>
          <ParentAgentPill serverId="sample" parentAgentId="parent" />
        </I18nextProvider>,
      );
      const button = screen.getByRole("button");
      const fallback = t("subagents.parent.backToParent");
      const named = title === "Design notes";
      const accessible = named ? t("subagents.parent.backTo", { label: title }) : fallback;
      expect(button.textContent).toBe(named ? title : fallback);
      expect(button.getAttribute("aria-label")).toBe(accessible);
      expect(screen.getByRole("button", { name: accessible })).toBe(button);
      expect(parent.open).not.toHaveBeenCalled();
    },
  );
}
