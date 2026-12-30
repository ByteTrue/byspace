import type { SubscribeTerminalRequest } from "@/protocol/messages";

export const TERMINAL_VISIBLE_RESTORE_SCROLLBACK_LINES = 1_000;

export interface ResolveTerminalRestoreOptionsInput {
  canClaimSize: boolean;
  defaultColors?: NonNullable<SubscribeTerminalRequest["restore"]>["defaultColors"];
  canResume: boolean;
  size: { rows: number; cols: number } | null;
}

export function resolveTerminalRestoreOptions(
  input: ResolveTerminalRestoreOptionsInput,
): SubscribeTerminalRequest["restore"] | undefined {
  return {
    mode: "visible-snapshot",
    resume: input.canResume,
    scrollbackLines: TERMINAL_VISIBLE_RESTORE_SCROLLBACK_LINES,
    ...(input.canClaimSize && input.defaultColors ? { defaultColors: input.defaultColors } : {}),
    ...(input.canClaimSize && input.size ? { size: input.size } : {}),
  };
}
