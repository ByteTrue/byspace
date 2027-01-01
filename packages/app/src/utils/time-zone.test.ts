import { afterEach, expect, it, vi } from "vitest";

const originalZone = process.env.TZ;

afterEach(() => {
  if (originalZone === undefined) delete process.env.TZ;
  else process.env.TZ = originalZone;
});

async function loadIn(zone: string) {
  process.env.TZ = zone;
  vi.resetModules();
  return import("./time");
}

function labels(time: typeof import("./time"), old: Date, recent: Date, now: Date) {
  return [
    time.formatMessageTimestamp(recent, now),
    time.formatMessageTimestamp(old, now),
    time.formatCompactTimeAgo(old, now),
    time.formatTimeAgo(old, now),
    time.formatTimeOfDay(old),
  ];
}

const old = new Date("2026-03-31T16:30Z");
const recent = new Date("2026-04-11T16:30Z");
const now = new Date("2026-04-13T06:00Z");

it("matches a fresh load across midnight and month end, then switches back", async () => {
  const time = await loadIn("UTC");
  const utc = labels(time, old, recent, now);
  expect(utc[2]).toBe("Mar 31");
  const hk = labels(await loadIn("Asia/Hong_Kong"), old, recent, now);
  expect(hk[2]).toBe("Apr 1");
  expect(labels(time, old, recent, now)).toEqual(hk);
  process.env.TZ = "UTC";
  expect(labels(time, old, recent, now)).toEqual(utc);
});

it("uses the offset at the displayed instant even when today's offsets match", async () => {
  // Shanghai observed daylight saving in July 1991. Hong Kong did not.
  const then = new Date("1991-07-31T15:30Z");
  const time = await loadIn("Asia/Hong_Kong");
  const offset = new Date().getTimezoneOffset();
  const hk = labels(time, then, recent, now);
  expect(hk[2]).toBe("Jul 31");
  const shanghai = labels(await loadIn("Asia/Shanghai"), then, recent, now);
  expect(new Date().getTimezoneOffset()).toBe(offset);
  expect(shanghai[2]).toBe("Aug 1");
  expect(labels(time, then, recent, now)).toEqual(shanghai);
});
