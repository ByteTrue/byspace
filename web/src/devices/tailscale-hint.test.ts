import { describe, expect, it } from "vitest";
import type { TailscaleStatus } from "@/protocol/messages";
import { i18n } from "@/i18n/i18next";
import { describeTailscale } from "./tailscale-hint";

const off: TailscaleStatus = { ip: "100.101.102.103", address: null, state: "off" };

describe("describeTailscale", () => {
  it("prioritizes socket, unavailable and waiting states", () => {
    expect(describeTailscale({ ...off, lockedBy: "main", mainIsSocket: true }, i18n.t)).toBe(
      "Off, because this host listens on a local socket",
    );
    expect(describeTailscale({ ip: null, address: null, state: "unavailable" }, i18n.t)).toBe(
      "Tailscale is not running on this host",
    );
    expect(describeTailscale({ ...off, state: "waiting" }, i18n.t)).toBe(
      "Waiting for Tailscale to start on this host",
    );
  });
  it("explains lock and always-on states", () => {
    expect(describeTailscale({ ...off, lockedBy: "main" }, i18n.t)).toBe(
      "Always on, because this host already accepts Tailscale connections",
    );
    expect(describeTailscale({ ...off, lockedBy: "launch" }, i18n.t)).toBe(
      "Controlled by the command that starts this host",
    );
    expect(describeTailscale(off, i18n.t)).toBe("Direct over your tailnet, enter an address");
  });
});
