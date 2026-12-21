import type { TerminalInputModeState } from "./terminal-input-mode.js";

export interface TerminalKeyInput {
  key: string;
  ctrl?: boolean;
  alt?: boolean;
  shift?: boolean;
  meta?: boolean;
}

export interface TerminalKeyInputEncodingOptions {
  inputMode?: TerminalInputModeState;
}

const WIN32_LEFT_ALT_PRESSED = 0x0002;
const WIN32_LEFT_CTRL_PRESSED = 0x0008;
const WIN32_SHIFT_PRESSED = 0x0010;

const WIN32_LETTER_SCANCODES: Readonly<Record<string, number>> = {
  A: 30,
  B: 48,
  C: 46,
  D: 32,
  E: 18,
  F: 33,
  G: 34,
  H: 35,
  I: 23,
  J: 36,
  K: 37,
  L: 38,
  M: 50,
  N: 49,
  O: 24,
  P: 25,
  Q: 16,
  R: 19,
  S: 31,
  T: 20,
  U: 22,
  V: 47,
  W: 17,
  X: 45,
  Y: 21,
  Z: 44,
};

const WIN32_DIGIT_SCANCODES: Readonly<Record<string, number>> = {
  "0": 11,
  "1": 2,
  "2": 3,
  "3": 4,
  "4": 5,
  "5": 6,
  "6": 7,
  "7": 8,
  "8": 9,
  "9": 10,
};

const WIN32_PUNCT_KEYS: Readonly<Record<string, { vk: number; sc: number }>> = {
  " ": { vk: 32, sc: 57 },
  "-": { vk: 189, sc: 12 },
  "=": { vk: 187, sc: 13 },
  "[": { vk: 219, sc: 26 },
  "]": { vk: 221, sc: 27 },
  "\\": { vk: 220, sc: 43 },
  ";": { vk: 186, sc: 39 },
  "'": { vk: 222, sc: 40 },
  "`": { vk: 192, sc: 41 },
  ",": { vk: 188, sc: 51 },
  ".": { vk: 190, sc: 52 },
  "/": { vk: 191, sc: 53 },
};

function encodeWin32KeyPressAndRelease(
  virtualKey: number,
  scanCode: number,
  unicodeChar: number,
  controlKeyState: number,
): string {
  return `\x1b[${virtualKey};${scanCode};${unicodeChar};1;${controlKeyState};1_\x1b[${virtualKey};${scanCode};${unicodeChar};0;${controlKeyState};1_`;
}

function encodeWin32PrintableKeyInput(input: TerminalKeyInput): string {
  const char = input.shift ? input.key.toUpperCase() : input.key;
  const upper = char.toUpperCase();
  let virtualKey = 0;
  let scanCode = 0;
  if (upper.length === 1 && upper >= "A" && upper <= "Z") {
    virtualKey = upper.charCodeAt(0);
    scanCode = WIN32_LETTER_SCANCODES[upper] ?? 0;
  } else if (char.length === 1 && char >= "0" && char <= "9") {
    virtualKey = char.charCodeAt(0);
    scanCode = WIN32_DIGIT_SCANCODES[char] ?? 0;
  } else {
    const punct = WIN32_PUNCT_KEYS[char];
    if (punct) {
      virtualKey = punct.vk;
      scanCode = punct.sc;
    }
  }
  const unicodeChar = input.ctrl
    ? encodeCtrlChar(char, { ...input, alt: false }).charCodeAt(0)
    : (char.codePointAt(0) ?? 0);
  return encodeWin32KeyPressAndRelease(
    virtualKey,
    scanCode,
    unicodeChar,
    win32ControlKeyState(input),
  );
}

function modifierParam(input: TerminalKeyInput): number {
  let value = 1;
  if (input.shift) value += 1;
  if (input.alt) value += 2;
  if (input.ctrl) value += 4;
  if (input.meta) value += 8;
  return value;
}

function win32ControlKeyState(input: TerminalKeyInput): number {
  let value = 0;
  if (input.shift) value += WIN32_SHIFT_PRESSED;
  if (input.ctrl) value += WIN32_LEFT_CTRL_PRESSED;
  if (input.alt) value += WIN32_LEFT_ALT_PRESSED;
  return value;
}

function shouldUseWin32InputMode(
  input: TerminalKeyInput,
  options: TerminalKeyInputEncodingOptions,
): boolean {
  if (!options.inputMode?.win32InputMode) {
    return false;
  }
  return Boolean(input.shift || input.ctrl || input.alt);
}

function shouldUseKittyKeyboardMode(
  input: TerminalKeyInput,
  options: TerminalKeyInputEncodingOptions,
): boolean {
  if ((options.inputMode?.kittyKeyboardFlags ?? 0) <= 0) {
    return false;
  }
  return Boolean(input.shift || input.ctrl || input.alt || input.meta);
}

function encodeWin32EnterKeyInput(input: TerminalKeyInput): string {
  const controlKeyState = win32ControlKeyState(input);
  // ConPTY Win32 input mode: CSI Vk;Sc;Uc;Kd;Cs;Rc _
  return `\x1b[13;28;13;1;${controlKeyState};1_`;
}

function applyAltLikePrefix(sequence: string, input: TerminalKeyInput): string {
  return input.alt ? `\x1b${sequence}` : sequence;
}

function ctrlSymbolCode(char: string): string | null {
  switch (char) {
    case " ":
    case "@":
    case "2":
      return "\x00";
    case "[":
    case "3":
      return "\x1b";
    case "\\":
    case "4":
      return "\x1c";
    case "]":
    case "5":
      return "\x1d";
    case "^":
    case "6":
      return "\x1e";
    case "_":
    case "/":
    case "7":
      return "\x1f";
    case "8":
    case "?":
      return "\x7f";
    default:
      return null;
  }
}

function encodeCtrlChar(char: string, input: TerminalKeyInput): string {
  const upper = char.toUpperCase();
  if (upper.length === 1 && upper >= "A" && upper <= "Z") {
    return applyAltLikePrefix(String.fromCharCode(upper.charCodeAt(0) - 64), input);
  }
  const symbol = ctrlSymbolCode(char);
  if (symbol !== null) {
    return applyAltLikePrefix(symbol, input);
  }
  if (char.length === 1) {
    const code = char.charCodeAt(0) & 0x1f;
    return applyAltLikePrefix(String.fromCharCode(code), input);
  }
  return applyAltLikePrefix(char, input);
}

function encodePrintableKey(input: TerminalKeyInput): string {
  const raw = input.key;
  const char = input.shift ? raw.toUpperCase() : raw;

  if (input.ctrl) {
    return encodeCtrlChar(char, input);
  }

  return applyAltLikePrefix(char, input);
}

function csiWithModifier(finalByte: string, input: TerminalKeyInput): string {
  const mod = modifierParam(input);
  return mod === 1 ? `\x1b[${finalByte}` : `\x1b[1;${mod}${finalByte}`;
}

function ss3WithModifier(finalByte: string, input: TerminalKeyInput): string {
  return modifierParam(input) === 1 ? `\x1bO${finalByte}` : csiWithModifier(finalByte, input);
}

function csiTilde(base: number, input: TerminalKeyInput): string {
  const mod = modifierParam(input);
  return mod === 1 ? `\x1b[${base}~` : `\x1b[${base};${mod}~`;
}

function encodeFunctionKey(key: string, input: TerminalKeyInput): string | null {
  switch (key) {
    case "F1":
      return modifierParam(input) === 1 ? "\x1bOP" : csiWithModifier("P", input);
    case "F2":
      return modifierParam(input) === 1 ? "\x1bOQ" : csiWithModifier("Q", input);
    case "F3":
      return modifierParam(input) === 1 ? "\x1bOR" : csiWithModifier("R", input);
    case "F4":
      return modifierParam(input) === 1 ? "\x1bOS" : csiWithModifier("S", input);
    case "F5":
      return csiTilde(15, input);
    case "F6":
      return csiTilde(17, input);
    case "F7":
      return csiTilde(18, input);
    case "F8":
      return csiTilde(19, input);
    case "F9":
      return csiTilde(20, input);
    case "F10":
      return csiTilde(21, input);
    case "F11":
      return csiTilde(23, input);
    case "F12":
      return csiTilde(24, input);
    default:
      return null;
  }
}

function encodeArrowKey(
  finalByte: string,
  input: TerminalKeyInput,
  options: TerminalKeyInputEncodingOptions,
): string {
  if (options.inputMode?.applicationCursorKeys) {
    return ss3WithModifier(finalByte, input);
  }
  return csiWithModifier(finalByte, input);
}

function encodeNavigationKey(
  key: string,
  input: TerminalKeyInput,
  options: TerminalKeyInputEncodingOptions,
): string | null {
  switch (key) {
    case "ArrowUp":
      return encodeArrowKey("A", input, options);
    case "ArrowDown":
      return encodeArrowKey("B", input, options);
    case "ArrowRight":
      return encodeArrowKey("C", input, options);
    case "ArrowLeft":
      return encodeArrowKey("D", input, options);
    case "Home":
      return csiWithModifier("H", input);
    case "End":
      return csiWithModifier("F", input);
    case "Insert":
      return csiTilde(2, input);
    case "Delete":
      return csiTilde(3, input);
    case "PageUp":
      return csiTilde(5, input);
    case "PageDown":
      return csiTilde(6, input);
    default:
      return null;
  }
}

function encodeEscapeKey(
  input: TerminalKeyInput,
  options: TerminalKeyInputEncodingOptions,
): string {
  // OpenConsole stops flushing bare ESC (and ESC+char) once any win32-input-mode
  // sequence has been seen on the pipe, so Escape must use Win32 records too.
  if (options.inputMode?.win32InputMode) {
    return encodeWin32KeyPressAndRelease(27, 1, 27, win32ControlKeyState(input));
  }
  if ((options.inputMode?.kittyKeyboardFlags ?? 0) > 0) {
    const mod = modifierParam(input);
    return mod === 1 ? "\x1b[27u" : `\x1b[27;${mod}u`;
  }
  return "\x1b";
}

function encodeEnterKey(input: TerminalKeyInput, options: TerminalKeyInputEncodingOptions): string {
  const mod = modifierParam(input);
  if (mod > 1 && shouldUseWin32InputMode(input, options)) {
    return encodeWin32EnterKeyInput(input);
  }
  if (mod > 1 && shouldUseKittyKeyboardMode(input, options)) {
    return `\x1b[13;${mod}u`;
  }
  return "\r";
}

export function encodeTerminalKeyInput(
  input: TerminalKeyInput,
  options: TerminalKeyInputEncodingOptions = {},
): string {
  const key = input.key;
  if (!key) {
    return "";
  }

  if (key.length === 1) {
    if (input.alt && options.inputMode?.win32InputMode) {
      return encodeWin32PrintableKeyInput(input);
    }
    return encodePrintableKey(input);
  }

  switch (key) {
    case "Enter":
      return encodeEnterKey(input, options);
    case "Tab":
      if (input.shift && !input.ctrl && !input.alt && !input.meta) {
        return "\x1b[Z";
      }
      return applyAltLikePrefix("\t", input);
    case "Backspace":
      return applyAltLikePrefix("\x7f", input);
    case "Escape":
      return encodeEscapeKey(input, options);
    default:
      break;
  }

  const nav = encodeNavigationKey(key, input, options);
  if (nav !== null) return nav;
  const fn = encodeFunctionKey(key, input);
  if (fn !== null) return fn;
  return "";
}
