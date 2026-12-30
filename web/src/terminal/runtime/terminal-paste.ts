export interface TerminalPasteInput {
  text: string;
  bracketedPaste: boolean;
}

const BRACKETED_PASTE_START = "\x1b[200~";
const BRACKETED_PASTE_END = "\x1b[201~";

export function encodeTerminalPaste(input: TerminalPasteInput): string {
  if (!input.bracketedPaste) {
    return input.text;
  }

  const payload = input.text.replaceAll(BRACKETED_PASTE_END, "[201~");
  return `${BRACKETED_PASTE_START}${payload}${BRACKETED_PASTE_END}`;
}
