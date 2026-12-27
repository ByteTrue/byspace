const DANGEROUS_NON_WINDOWS_PATH_CHARS = /[`$|&>~#!^*;<]/g;

interface ContainsTarget extends EventTarget {
  contains: (other: EventTarget | null) => boolean;
}

export interface TerminalFileDrag {
  readonly types: ArrayLike<string>;
}

export interface TerminalDropSource {
  readonly files: ArrayLike<object>;
}

function getLegacyFilePath(file: object): string | null {
  const path = Reflect.get(file, "path");
  return typeof path === "string" && path.length > 0 ? path : null;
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

export function extractTerminalDropPaths(dataTransfer: TerminalDropSource | null): string[] {
  if (!dataTransfer) {
    return [];
  }

  const paths: string[] = [];
  for (const file of Array.from(dataTransfer.files)) {
    const path = getLegacyFilePath(file);
    if (path) {
      paths.push(path);
    }
  }
  return paths;
}

function escapeNonWindowsPath(path: string): string {
  let nextPath = path;
  if (nextPath.includes("\\")) {
    nextPath = nextPath.replace(/\\/g, "\\\\");
  }

  nextPath = nextPath.replace(DANGEROUS_NON_WINDOWS_PATH_CHARS, "");

  if (nextPath.includes("'") && nextPath.includes('"')) {
    return `$'${nextPath.replace(/'/g, "\\'")}'`;
  }
  if (nextPath.includes("'")) {
    return `'${nextPath.replace(/'/g, "\\'")}'`;
  }
  return `'${nextPath}'`;
}

export function prepareDroppedPathForTerminal(path: string): string {
  return escapeNonWindowsPath(path);
}

export function prepareDroppedPathsForTerminal(paths: readonly string[]): string {
  return paths.map((path) => prepareDroppedPathForTerminal(path)).join(" ");
}
