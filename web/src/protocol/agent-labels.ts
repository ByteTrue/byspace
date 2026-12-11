export const PARENT_AGENT_ID_LABEL = "byspace.parent-agent-id";
export const AUTO_ARCHIVE_LABEL = "byspace.auto-archive";
export const SCHEDULE_LABEL_PREFIX = "byspace.schedule-";
export const CHIEF_MAIN_SESSION_LABEL = "byspace.chief-main";
export const CHIEF_SESSION_KEY_LABEL = "byspace.chief-session-key";
export const CHIEF_EPHEMERAL_SESSION_LABEL = "byspace.chief-ephemeral";

const OPEN_AGENT_TAB_LABEL_PREFIX = "byspace.open-agent-tab.";

export function getOpenAgentTabLabel(connectionId: string): string {
  return `${OPEN_AGENT_TAB_LABEL_PREFIX}${connectionId}`;
}

export function isOpenAgentTabLabel(label: string): boolean {
  return label.startsWith(OPEN_AGENT_TAB_LABEL_PREFIX);
}

export function isReservedAgentLabel(label: string): boolean {
  return (
    label === AUTO_ARCHIVE_LABEL ||
    label === CHIEF_MAIN_SESSION_LABEL ||
    label === CHIEF_SESSION_KEY_LABEL ||
    label === CHIEF_EPHEMERAL_SESSION_LABEL ||
    label.startsWith(SCHEDULE_LABEL_PREFIX)
  );
}

export interface AgentLabelSource {
  labels?: Record<string, unknown> | null;
}

function readTrimmedStringLabel(
  labels: Record<string, unknown> | null | undefined,
  key: string,
): string | null {
  const value = labels?.[key];
  return typeof value === "string" && value.trim().length > 0 ? value.trim() : null;
}

export function getParentAgentIdFromLabels(labels: Record<string, unknown> | null | undefined) {
  return readTrimmedStringLabel(labels, PARENT_AGENT_ID_LABEL);
}

function readLabelRecord(
  input: AgentLabelSource | Record<string, unknown> | null | undefined,
): Record<string, unknown> | null {
  if (!input || typeof input !== "object") {
    return null;
  }
  if ("labels" in input && input.labels && typeof input.labels === "object") {
    return input.labels as Record<string, unknown>;
  }
  return input as Record<string, unknown>;
}

function isTruthyLabelValue(raw: unknown): boolean {
  return raw === "true" || raw === "1" || raw === true;
}

export function isChiefMainSession(
  input: AgentLabelSource | Record<string, unknown> | null | undefined,
): boolean {
  const labels = readLabelRecord(input);
  return labels !== null && isTruthyLabelValue(labels[CHIEF_MAIN_SESSION_LABEL]);
}

/**
 * A throwaway Chief turn — the archiver, a Dream run, a temporary task — runs as a real agent so
 * the provider can enforce its tool policy, but it is deleted after its turn. It is not a
 * conversation, so it must never earn a tab or a sidebar row.
 */
export function isChiefEphemeralSession(
  input: AgentLabelSource | Record<string, unknown> | null | undefined,
): boolean {
  const labels = readLabelRecord(input);
  return labels !== null && isTruthyLabelValue(labels[CHIEF_EPHEMERAL_SESSION_LABEL]);
}

export function getChiefSessionKeyFromLabels(labels: Record<string, unknown> | null | undefined) {
  return readTrimmedStringLabel(labels, CHIEF_SESSION_KEY_LABEL);
}

export function isDelegatedAgent(agent: AgentLabelSource): boolean {
  return getParentAgentIdFromLabels(agent.labels) !== null;
}

export function hasOpenAgentTab(labels: Record<string, unknown> | null | undefined): boolean {
  return Object.entries(labels ?? {}).some(
    ([label, value]) => isOpenAgentTabLabel(label) && value === "true",
  );
}
