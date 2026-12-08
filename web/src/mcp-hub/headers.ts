import type { McpHubSecretIntent } from "@/protocol/mcp-hub/rpc-schemas";

// Custom request headers in an "Advanced" disclosure. Their values are write-only secrets: a
// stored header shows only its name, keeps its value until one is typed, and is dropped by
// removing its row. A new header needs a name and a value. Renaming a stored header is removing
// it and adding another.

export type McpHubHeaderError = "required" | "invalidHeaderName" | "duplicateHeader";

export interface McpHubHeaderEdit {
  // Stable across renames, for React keys and edit targeting.
  id: string;
  name: string;
  // Whether this row is a header the daemon holds; its name is fixed.
  stored: boolean;
  // What the user typed; empty keeps a stored value.
  value: string;
}

export interface McpHubHeaderRow extends McpHubHeaderEdit {
  error: McpHubHeaderError | null;
}

// An HTTP header name is a token (RFC 9110).
const HEADER_NAME = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;

let nextHeaderId = 0;

export function headerEditsFrom(stored: Record<string, { set: boolean }>): McpHubHeaderEdit[] {
  return Object.keys(stored)
    .sort((a, b) => a.localeCompare(b))
    .map((name) => ({ id: `stored:${name}`, name, stored: true, value: "" }));
}

export function newHeaderEdit(): McpHubHeaderEdit {
  nextHeaderId += 1;
  return { id: `new:${nextHeaderId}`, name: "", stored: false, value: "" };
}

export function setHeaderName(
  edits: McpHubHeaderEdit[],
  id: string,
  name: string,
): McpHubHeaderEdit[] {
  return edits.map((edit) => (edit.id === id && !edit.stored ? { ...edit, name } : edit));
}

export function setHeaderValue(
  edits: McpHubHeaderEdit[],
  id: string,
  value: string,
): McpHubHeaderEdit[] {
  return edits.map((edit) => (edit.id === id ? { ...edit, value } : edit));
}

export function removeHeader(edits: McpHubHeaderEdit[], id: string): McpHubHeaderEdit[] {
  return edits.filter((edit) => edit.id !== id);
}

export function headerRows(edits: McpHubHeaderEdit[]): McpHubHeaderRow[] {
  const counts = new Map<string, number>();
  for (const edit of edits) {
    const key = edit.name.trim().toLowerCase();
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return edits.map((edit) => {
    const name = edit.name.trim();
    let error: McpHubHeaderError | null = null;
    if (!name || (!edit.stored && edit.value === "")) {
      error = "required";
    } else if (!HEADER_NAME.test(name)) {
      error = "invalidHeaderName";
    } else if ((counts.get(name.toLowerCase()) ?? 0) > 1) {
      error = "duplicateHeader";
    }
    return { ...edit, error };
  });
}

export function headersDirty(
  stored: Record<string, { set: boolean }>,
  edits: McpHubHeaderEdit[],
): boolean {
  const storedRows = edits.filter((edit) => edit.stored);
  return (
    storedRows.length !== edits.length ||
    storedRows.length !== Object.keys(stored).length ||
    edits.some((edit) => edit.value !== "")
  );
}

// The whole header set for a save: a stored header without a typed value is kept, and a header
// whose row was removed is left out, which drops it.
export function headerIntents(edits: McpHubHeaderEdit[]): Record<string, McpHubSecretIntent> {
  const intents: Record<string, McpHubSecretIntent> = {};
  for (const edit of edits) {
    intents[edit.name.trim()] =
      edit.value === "" ? { action: "keep" } : { action: "replace", value: edit.value };
  }
  return intents;
}
