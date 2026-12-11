export interface FocusClaimState {
  claimedKey: string | null;
  requestedKey: string | null;
}

export interface FocusClaimStep {
  state: FocusClaimState;
  shouldRequest: boolean;
}

export interface FocusClaimReadiness {
  isWorkspaceFocused: boolean;
  isPaneFocused: boolean;
  isAppActivelyVisible: boolean;
  isConnectionReady: boolean;
  isConnected: boolean;
  isRendererReady: boolean;
}

interface TerminalSize {
  rows: number;
  cols: number;
}

export function resolveTerminalResizeClaim(input: {
  size: TerminalSize;
  previousSentSize: TerminalSize | null;
  shouldClaim: boolean;
  hasClaimedSize: boolean;
  readiness: FocusClaimReadiness;
}): { shouldSend: boolean; intent: "claim" | "update" } {
  const intent = input.shouldClaim ? "claim" : "update";
  if (intent === "claim") {
    if (!canRequestFocusClaim(input.readiness)) {
      return { shouldSend: false, intent };
    }
    return { shouldSend: true, intent };
  }

  if (!input.hasClaimedSize || !canRequestOwnedSizeUpdate(input.readiness)) {
    return { shouldSend: false, intent };
  }

  return {
    shouldSend:
      input.previousSentSize === null ||
      input.previousSentSize.rows !== input.size.rows ||
      input.previousSentSize.cols !== input.size.cols,
    intent,
  };
}

function canRequestOwnedSizeUpdate(input: FocusClaimReadiness): boolean {
  return (
    input.isWorkspaceFocused &&
    input.isAppActivelyVisible &&
    input.isConnectionReady &&
    input.isConnected &&
    input.isRendererReady
  );
}

export const EMPTY_FOCUS_CLAIM_STATE: FocusClaimState = {
  claimedKey: null,
  requestedKey: null,
};

export function canRequestFocusClaim(input: FocusClaimReadiness): boolean {
  return (
    input.isWorkspaceFocused &&
    input.isPaneFocused &&
    input.isAppActivelyVisible &&
    input.isConnectionReady &&
    input.isConnected &&
    input.isRendererReady
  );
}

export function reconcileFocusClaim(
  state: FocusClaimState,
  input: { key: string | null; canRequest: boolean },
): FocusClaimStep {
  if (input.key === null) {
    return { state: EMPTY_FOCUS_CLAIM_STATE, shouldRequest: false };
  }
  const claimedKey = state.claimedKey === input.key ? input.key : null;
  const requestedKey = state.requestedKey === input.key ? input.key : null;
  if (!input.canRequest) {
    return {
      state: { claimedKey, requestedKey: null },
      shouldRequest: false,
    };
  }
  if (requestedKey) {
    return { state: { claimedKey, requestedKey }, shouldRequest: false };
  }
  return {
    state: { claimedKey, requestedKey: input.key },
    shouldRequest: true,
  };
}

export function settleFocusClaim(
  state: FocusClaimState,
  input: { key: string; sent: boolean },
): FocusClaimState {
  if (state.requestedKey !== input.key) {
    return state;
  }
  return {
    claimedKey: input.sent ? input.key : state.claimedKey,
    requestedKey: input.sent ? input.key : null,
  };
}
