export type CallControlReconnectState = {
  closed: boolean;
  reconnectPending: boolean;
  fromCurrentRequest: boolean;
};
export function shouldScheduleCallControlReconnect(state: CallControlReconnectState): boolean {
  return !state.closed && !state.reconnectPending && state.fromCurrentRequest;
}
export function callControlReconnectDelayMs(attempt: number): number {
  return Math.min(30000, 1000 * 2 ** Math.min(Math.max(0, Math.floor(attempt)), 5));
}
