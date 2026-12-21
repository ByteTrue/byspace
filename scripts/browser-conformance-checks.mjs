const thinkingLabels = {
  off: "Off",
  minimal: "Minimal",
  low: "Low",
  medium: "Medium",
  high: "High",
  xhigh: "Extra high",
  max: "Max",
  ultracode: "Ultra code",
};

export function checkThinkingOptions(model, rendered) {
  const declared = model?.thinkingOptions?.map((option) => thinkingLabels[option.id]);
  const expected = declared?.toSorted();
  const actual = rendered.toSorted();
  return {
    ok:
      Boolean(expected?.length) &&
      expected.every((label) => typeof label === "string") &&
      JSON.stringify(expected) === JSON.stringify(actual),
    detail: `model=${model?.id ?? "(unresolved)"} declared=${JSON.stringify(declared)} rendered=${JSON.stringify(rendered)}`,
  };
}

export function checkProviderRows(definitions, rows) {
  const expected = ["claude", "codex", "opencode", "pi"];
  // Development builds additionally register scripted test providers; they are not shipped defaults.
  const scripted = new Set(["mock", "mock-slow"]);
  const providers = definitions.filter((entry) => !scripted.has(entry.provider));
  const ids = providers.map((entry) => entry.provider).toSorted();
  const rendered = rows
    .map((row) => row.replace(/^provider-row-/, ""))
    .filter((id) => !scripted.has(id))
    .toSorted();
  return {
    ok:
      providers.every((entry) => entry.source === "builtin") &&
      JSON.stringify(ids) === JSON.stringify(expected) &&
      JSON.stringify(rendered) === JSON.stringify(expected),
    detail: `definitions=${JSON.stringify(ids)} rows=${JSON.stringify(rendered)}`,
  };
}
