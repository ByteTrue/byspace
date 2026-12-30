interface ContainsTarget extends EventTarget {
  contains: (other: EventTarget | null) => boolean;
}

export interface TerminalFileDrag {
  readonly types: ArrayLike<string>;
}

export function isTerminalFileDrag(dataTransfer: TerminalFileDrag | null): boolean {
  return Boolean(dataTransfer && Array.from(dataTransfer.types).includes("Files"));
}

function isContainsTarget(value: EventTarget | null): value is ContainsTarget {
  return Boolean(value && "contains" in value && typeof value.contains === "function");
}

export function isTerminalDragLeaveOutside(input: {
  currentTarget: EventTarget | null;
  relatedTarget: EventTarget | null;
}): boolean {
  if (!isContainsTarget(input.currentTarget) || !input.relatedTarget) {
    return true;
  }
  return !input.currentTarget.contains(input.relatedTarget);
}

/** Quote a path issued by the Host. Never interpolate a browser-local path into a shell. */
export function prepareDroppedPathForTerminal(path: string): string {
  const windows = /^[A-Za-z]:[\\/]|^\\\\/.test(path);
  if ((!path.startsWith("/") && !windows) || Array.from(path).some(isTerminalControl)) {
    throw new Error("Invalid Terminal upload path");
  }
  if (windows) {
    // Use quoting shared by native Windows shells. Refuse characters that make a
    // literal depend on the active shell (e.g. environment expansion in cmd).
    if (/["“”„‟%!$`]/.test(path)) throw new Error("Unsupported Windows Terminal upload path");
    return `"${path}"`;
  }
  return `'${path.replaceAll("'", "'\\''")}'`;
}

function isTerminalControl(character: string): boolean {
  const code = character.charCodeAt(0);
  return code < 32 || (code >= 127 && code <= 159);
}

export function prepareDroppedPathsForTerminal(paths: readonly string[]): string {
  return paths.map(prepareDroppedPathForTerminal).join(" ");
}
