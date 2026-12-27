import { z } from "zod";

export const SidebarNavPreferenceSchema = z.object({
  key: z.string(),
  visible: z.boolean(),
  compact: z.boolean().optional(),
});

export type SidebarNavPreference = z.infer<typeof SidebarNavPreferenceSchema>;
