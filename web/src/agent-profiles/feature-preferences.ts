import type { AgentFeature } from "@/protocol/agent-types";

export function withLegacyUltracode(
  values: Record<string, unknown>,
  features: AgentFeature[],
  thinkingOptionId: string | null | undefined,
): Record<string, unknown> {
  const needsRetention = thinkingOptionId === "ultracode" && !Object.hasOwn(values, "ultracode");
  const isSupported = features.some(
    (feature) => feature.id === "ultracode" && feature.type === "toggle",
  );
  return needsRetention && isSupported ? { ...values, ultracode: true } : values;
}

export function withoutLostFeatureValues(
  values: Record<string, unknown>,
  drawn: ReadonlySet<string>,
  features: AgentFeature[],
): Record<string, unknown> {
  const visible = new Set(features.map((feature) => feature.id));
  return Object.fromEntries(
    Object.entries(values).filter(
      ([key, value]) => value !== null && (!drawn.has(key) || visible.has(key)),
    ),
  );
}

function resolveFeatureValue(feature: AgentFeature, value: unknown): boolean | string | undefined {
  if (feature.type === "toggle") return typeof value === "boolean" ? value : undefined;
  if (typeof value !== "string") return undefined;
  if (feature.options.some((option) => option.id === value)) return value;
  // Older Codex profiles called the priority service tier "fast". Exact native IDs win.
  const isLegacyFast = feature.id === "service_tier" && value === "fast";
  if (isLegacyFast && feature.options.some((option) => option.id === "priority")) return "priority";
  return undefined;
}

export function applyFeatureValues(
  features: AgentFeature[],
  featureValues: Record<string, unknown>,
): AgentFeature[] {
  return features.map((feature) => {
    const value = resolveFeatureValue(feature, featureValues[feature.id]);
    if (feature.type === "toggle" && typeof value === "boolean") return { ...feature, value };
    if (feature.type === "select" && typeof value === "string") return { ...feature, value };
    return feature;
  });
}

export function resolveFeatureValues(args: {
  features: AgentFeature[];
  persistedFeatureValues: Record<string, unknown>;
  localFeatureValues: Record<string, unknown>;
}): Record<string, unknown> {
  const next: Record<string, unknown> = {};
  for (const feature of args.features) {
    const hasLocal = Object.hasOwn(args.localFeatureValues, feature.id);
    const candidate = hasLocal
      ? args.localFeatureValues[feature.id]
      : args.persistedFeatureValues[feature.id];
    const value = resolveFeatureValue(feature, candidate);
    if (value !== undefined) next[feature.id] = value;
  }
  return next;
}

/** Preserve opaque options, but send canonical values for controls the provider advertises. */
export function resolveOwnedFeatureValues(
  values: Record<string, unknown>,
  features: AgentFeature[],
): Record<string, unknown> {
  const next = { ...values };
  for (const feature of features) {
    if (!Object.hasOwn(values, feature.id)) continue;
    const value = resolveFeatureValue(feature, values[feature.id]);
    if (value === undefined) delete next[feature.id];
    else next[feature.id] = value;
  }
  return next;
}
