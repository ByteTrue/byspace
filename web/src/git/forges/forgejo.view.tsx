import { ForgejoIcon } from "@/components/icons/forgejo-icon";
import type { AppForgeViewModule } from "@/git/app-forge-module";

export const forgejoForgeView = {
  id: "forgejo",
  icon: ForgejoIcon,
  brandColor: {
    light: "#FB923C",
    dark: "#FB923C",
  },
} satisfies AppForgeViewModule;
