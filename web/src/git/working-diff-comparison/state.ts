import type { CheckoutDiffCompare } from "@/protocol/generated/domains/checkout-messages.gen";
import { normalizeCwd } from "@/lib/path";

export type WorkingDiffComparison = CheckoutDiffCompare["mode"];

export interface WorkingDiffComparisonState {
  overrides: Record<string, WorkingDiffComparison>;
}

export interface WorkingDiffCheckoutIdentity {
  serverId: string;
  workspaceId?: string | null;
  cwd: string;
}

export function workingDiffComparisonKey(input: WorkingDiffCheckoutIdentity): string {
  const workspaceId = input.workspaceId?.trim();
  const checkout = workspaceId
    ? `workspace=${encodeURIComponent(workspaceId)}`
    : `cwd=${encodeURIComponent(normalizeCwd(input.cwd))}`;
  return `working-diff:server=${encodeURIComponent(input.serverId.trim())}:${checkout}`;
}

export function selectWorkingDiffComparisonInState(
  state: WorkingDiffComparisonState,
  input: WorkingDiffCheckoutIdentity & { comparison: WorkingDiffComparison },
): WorkingDiffComparisonState {
  return {
    overrides: {
      ...state.overrides,
      [workingDiffComparisonKey(input)]: input.comparison,
    },
  };
}

export function resolveWorkingDiffComparisonFromState(
  state: WorkingDiffComparisonState,
  input: WorkingDiffCheckoutIdentity,
): WorkingDiffComparison {
  return state.overrides[workingDiffComparisonKey(input)] ?? "all";
}
