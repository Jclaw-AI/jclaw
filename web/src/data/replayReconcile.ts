export type ReplayReconcileState = {
  replayGap: boolean;
};
export function reduceReplaySignal(
  state: ReplayReconcileState,
  signal: 'ready' | 'replay-complete',
  payload?: {
    replay_gap?: boolean;
  },
): {
  state: ReplayReconcileState;
  reconcile: boolean;
  forceCurrentMessages: boolean;
} {
  if (signal === 'ready') {
    return {
      state: {replayGap: payload?.replay_gap === true},
      reconcile: false,
      forceCurrentMessages: false,
    };
  }
  return {
    state: {replayGap: false},
    reconcile: true,
    forceCurrentMessages: state.replayGap,
  };
}
