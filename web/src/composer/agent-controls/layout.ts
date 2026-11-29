export type ComposerControlDensity = "full" | "condensed" | "tight";

export interface ComposerControlPresence {
  hasModel: boolean;
  hasThinking: boolean;
  hasMode: boolean;
  /** The draft role picker. Absent means the surface does not offer roles. */
  hasRole?: boolean;
  features: readonly ComposerFeatureControlPresence[];
}

export type ComposerFeatureControlPresence = { type: "toggle" } | { type: "select"; label: string };

export interface ComposerControlPresentation {
  showCarets: boolean;
  showThinkingLabel: boolean;
  showModeLabel: boolean;
  /** The role picker's value. It carries the state ("no role" is a choice), so it
   * drops only at the tightest density, after the mode label. */
  showRoleLabel: boolean;
  aggregateFeatures: boolean;
}

export const COMPOSER_TOOLBAR_GEOMETRY = {
  controlSize: 28,
  controlGap: 4,
  iconLabelGap: 4,
  labelPadding: 8,
  caretSize: 14,
} as const;

const DENSITY_HYSTERESIS = 12;

function sumControlWidths(widths: number[]): number {
  if (widths.length === 0) return 0;
  return (
    widths.reduce((total, width) => total + width, 0) +
    (widths.length - 1) * COMPOSER_TOOLBAR_GEOMETRY.controlGap
  );
}

function estimateLabelWidth(label: string): number {
  return Array.from(label).length * 7;
}

function resolveFeatureControlWidth(feature: ComposerFeatureControlPresence): number {
  if (feature.type === "toggle") return COMPOSER_TOOLBAR_GEOMETRY.controlSize;
  return (
    COMPOSER_TOOLBAR_GEOMETRY.controlSize +
    COMPOSER_TOOLBAR_GEOMETRY.iconLabelGap +
    COMPOSER_TOOLBAR_GEOMETRY.labelPadding * 2 +
    estimateLabelWidth(feature.label)
  );
}

function resolveCondensedFloor(controls: ComposerControlPresence): number {
  const widths: number[] = [];
  if (controls.hasModel) widths.push(96);
  if (controls.hasThinking) widths.push(COMPOSER_TOOLBAR_GEOMETRY.controlSize);
  if (controls.hasMode) widths.push(132);
  if (controls.hasRole) widths.push(92);
  if (controls.features.length > 0) widths.push(COMPOSER_TOOLBAR_GEOMETRY.controlSize);
  return sumControlWidths(widths);
}

function resolveFullFloor(controls: ComposerControlPresence): number {
  const widths: number[] = [];
  if (controls.hasModel) widths.push(120);
  if (controls.hasThinking) widths.push(102);
  if (controls.hasMode) widths.push(150);
  if (controls.hasRole) widths.push(114);
  for (const feature of controls.features) {
    widths.push(resolveFeatureControlWidth(feature));
  }
  return sumControlWidths(widths);
}

export function resolveComposerControlDensity(input: {
  availableWidth: number;
  currentDensity: ComposerControlDensity;
  controls: ComposerControlPresence;
}): ComposerControlDensity {
  const fullFloor = resolveFullFloor(input.controls);
  const condensedFloor = resolveCondensedFloor(input.controls);

  if (input.currentDensity === "full") {
    if (input.availableWidth >= fullFloor - DENSITY_HYSTERESIS) return "full";
    return input.availableWidth >= condensedFloor ? "condensed" : "tight";
  }

  if (input.currentDensity === "condensed") {
    if (input.availableWidth >= fullFloor + DENSITY_HYSTERESIS) return "full";
    if (input.availableWidth < condensedFloor - DENSITY_HYSTERESIS) return "tight";
    return "condensed";
  }

  if (input.availableWidth >= fullFloor + DENSITY_HYSTERESIS) return "full";
  if (input.availableWidth >= condensedFloor + DENSITY_HYSTERESIS) return "condensed";
  return "tight";
}

export function resolveComposerControlPresentation(
  density: ComposerControlDensity,
): ComposerControlPresentation {
  if (density === "full") {
    return {
      showCarets: true,
      showThinkingLabel: true,
      showModeLabel: true,
      showRoleLabel: true,
      aggregateFeatures: false,
    };
  }
  if (density === "condensed") {
    return {
      showCarets: false,
      showThinkingLabel: false,
      showModeLabel: true,
      showRoleLabel: true,
      aggregateFeatures: true,
    };
  }
  return {
    showCarets: false,
    showThinkingLabel: false,
    showModeLabel: false,
    showRoleLabel: false,
    aggregateFeatures: true,
  };
}

export const COMPOSER_TOOLBAR_GLYPH_SIZE = 16;
