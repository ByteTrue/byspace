import type { TailscaleStatus } from "@/protocol/messages";
import type { TFunction } from "i18next";

export function describeTailscale(status: TailscaleStatus, t: TFunction): string {
  if (status.state === "unavailable") return t("devices.tailscale.unavailable");
  if (status.state === "waiting") return t("devices.tailscale.waiting");
  if (status.mainIsSocket) return t("devices.tailscale.socket");
  if (status.lockedBy === "launch") return t("devices.tailscale.launch");
  if (status.lockedBy === "main") return t("devices.tailscale.alwaysOn");
  return t("devices.tailscale.hint");
}
