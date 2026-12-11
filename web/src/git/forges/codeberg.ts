import { GITEA_FAMILY_URL_GRAMMAR, type AppForgeLogicModule } from "@/git/app-forge-module";

export const codebergForgeLogic = {
  id: "codeberg",
  urlGrammar: GITEA_FAMILY_URL_GRAMMAR,
} satisfies AppForgeLogicModule;
