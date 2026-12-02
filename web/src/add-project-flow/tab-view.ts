export interface TabSubmitView {
  activeIndex: number;
  submitLabel: string;
  canSubmit: boolean;
  submit: () => void;
}

export type TabView = TabSubmitView;

/**
 * Resolves the active row index from the user's picked row id. The first row is the default only
 * while the user has not picked one; when a new answer drops the picked row, nothing is active
 * (-1) so the user cannot accidentally confirm a different row.
 */
export function resolveActiveIndex(
  rows: readonly { id: string }[],
  selectedId: string | null,
): number {
  if (rows.length === 0) return -1;
  if (selectedId === null) return 0;
  return rows.findIndex((row) => row.id === selectedId);
}
