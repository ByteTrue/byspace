import { GITEA_FAMILY_URL_GRAMMAR, type AppForgeLogicModule } from "@/git/app-forge-module";

export const forgejoForgeLogic = {
  id: "forgejo",
  urlGrammar: GITEA_FAMILY_URL_GRAMMAR,
} satisfies AppForgeLogicModule;
