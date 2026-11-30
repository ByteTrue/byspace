export const PARENT_AGENT_ID_LABEL = "byspace.parent-agent-id";
export const AGENT_ROLE_LABEL = "byspace.agent-role";
export const AUTO_ARCHIVE_LABEL = "byspace.auto-archive";
export const SCHEDULE_LABEL_PREFIX = "byspace.schedule-";
export const CHIEF_MAIN_SESSION_LABEL = "byspace.chief-main";
export const CHIEF_SESSION_KEY_LABEL = "byspace.chief-session-key";

const OPEN_AGENT_TAB_LABEL_PREFIX = "byspace.open-agent-tab.";

export function getOpenAgentTabLabel(clientId: string): string {
  return `${OPEN_AGENT_TAB_LABEL_PREFIX}${clientId}`;
}

export function isOpenAgentTabLabel(label: string): boolean {
  return label.startsWith(OPEN_AGENT_TAB_LABEL_PREFIX);
}

export function isReservedAgentLabel(label: string): boolean {
  return (
    label === AGENT_ROLE_LABEL ||
    label === AUTO_ARCHIVE_LABEL ||
    label === CHIEF_MAIN_SESSION_LABEL ||
    label === CHIEF_SESSION_KEY_LABEL ||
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

export function isChiefMainSession(
  input: AgentLabelSource | Record<string, unknown> | null | undefined,
): boolean {
  if (!input || typeof input !== "object") {
    return false;
  }
  const labels =
    "labels" in input && input.labels && typeof input.labels === "object"
      ? (input.labels as Record<string, unknown>)
      : (input as Record<string, unknown>);
  const raw = labels[CHIEF_MAIN_SESSION_LABEL];
  return raw === "true" || raw === "1" || raw === true;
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
