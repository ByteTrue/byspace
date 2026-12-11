import { GiteaIcon } from "@/components/icons/gitea-icon";
import type { AppForgeViewModule } from "@/git/app-forge-module";

export const giteaForgeView = {
  id: "gitea",
  icon: GiteaIcon,
  brandColor: {
    light: "#609926",
    dark: "#609926",
  },
} satisfies AppForgeViewModule;
