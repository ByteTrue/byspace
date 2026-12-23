import { beforeEach, expect, it } from "vitest";
import {
  dismissLegacyHostNotice,
  getLegacyHostNoticeSnapshot,
  setLegacyHostNames,
} from "./legacy-registry-notice";

const STORAGE_KEY = "@byspace:host-legacy-notice-v1";

beforeEach(() => {
  localStorage.removeItem(STORAGE_KEY);
  dismissLegacyHostNotice();
});

it("persists affected legacy host names until dismissed", () => {
  setLegacyHostNames(["Legacy salvaged", "Legacy salvaged", "Second host"]);
  expect(getLegacyHostNoticeSnapshot()).toEqual(["Legacy salvaged", "Second host"]);
  expect(JSON.parse(localStorage.getItem(STORAGE_KEY) ?? "[]")).toEqual([
    "Legacy salvaged",
    "Second host",
  ]);

  dismissLegacyHostNotice();
  expect(getLegacyHostNoticeSnapshot()).toEqual([]);
  expect(localStorage.getItem(STORAGE_KEY)).toBeNull();
});
