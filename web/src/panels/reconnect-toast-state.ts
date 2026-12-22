// A retained pane can claim the same reconnect notice during this React
// commit. Dismiss only once the last presenter has actually gone away.
let activePresenters = 0;

export function retainReconnectToast(dismiss: () => void): () => void {
  activePresenters++;
  return () => {
    queueMicrotask(() => {
      activePresenters--;
      if (activePresenters === 0) dismiss();
    });
  };
}

export interface ReconnectToastState {
  connectionStatusStartedAt: number;
  presented: boolean;
}

export function reconcileReconnectToastState(
  state: ReconnectToastState | undefined,
  connectionStatusStartedAt: number,
): ReconnectToastState {
  if (state?.connectionStatusStartedAt === connectionStatusStartedAt) {
    return state;
  }

  return {
    connectionStatusStartedAt,
    presented: false,
  };
}
