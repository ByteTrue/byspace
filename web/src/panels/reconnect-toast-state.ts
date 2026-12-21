// The toast is global. Let another pane claim it during the same React commit
// before asking Sonner to remove it (removal cannot be cancelled by re-showing).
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
