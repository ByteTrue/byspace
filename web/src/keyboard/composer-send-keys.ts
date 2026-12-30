import type { SendShortcut } from "@/hooks/use-settings/storage";
import type { ShortcutKey } from "@/lib/format-shortcut";

const ENTER: ShortcutKey[][] = [["Enter"]];
const MOD_ENTER: ShortcutKey[][] = [["mod", "Enter"]];

export function getComposerSendKeys(sendShortcut: SendShortcut): ShortcutKey[][] {
  return sendShortcut === "mod-enter" ? MOD_ENTER : ENTER;
}
