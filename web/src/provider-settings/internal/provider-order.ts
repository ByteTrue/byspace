interface Row {
  provider: string;
  source?: string;
}

export function orderedProviders<T extends Row>(
  entries: readonly T[],
  order: readonly string[],
): T[] {
  const remaining = new Map(entries.map((entry) => [entry.provider, entry]));
  const rows: T[] = [];
  for (const id of order) {
    const row = remaining.get(id);
    if (row) {
      rows.push(row);
      remaining.delete(id);
    }
  }
  // Built-ins arrive in registry order. Custom entries originate in a Go map.
  const rest = [...remaining.values()];
  const custom = rest
    .filter((row) => row.source === "custom")
    .sort((a, b) => a.provider.localeCompare(b.provider, "en"));
  return rows.concat(
    rest.filter((row) => row.source !== "custom"),
    custom,
  );
}

// A snapshot can still be filling in. Move only the visible IDs through their existing slots.
export function moveProvider(
  entries: readonly Row[],
  order: readonly string[],
  provider: string,
  delta: number,
): string[] | null {
  const ids = entries.map((entry) => entry.provider);
  const index = ids.indexOf(provider);
  const target = index + delta;
  if (index < 0 || target < 0 || target >= ids.length) return null;
  ids.splice(index, 1);
  ids.splice(target, 0, provider);
  const visible = new Set(ids);
  let cursor = 0;
  const next = order.map((id) => (visible.has(id) ? ids[cursor++] : id));
  return next.concat(ids.slice(cursor));
}
