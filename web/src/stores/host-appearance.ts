import { z } from "zod";
import type { HostAppearance } from "@/hosts/appearance";
import { IDENTITY_COLOR_NAMES } from "@/styles/identity-colors";

export const HostAppearanceSchema: z.ZodType<HostAppearance> = z.strictObject({
  color: z.enum(["none", ...IDENTITY_COLOR_NAMES]),
  badgeDisplay: z.enum(["auto", "name", "icon", "hidden"]),
  icon: z.string().optional(),
});
