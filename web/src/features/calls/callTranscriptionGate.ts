export type RealtimeStartDecision = {
  isIncoming?: boolean;
  remoteCount?: number;
};
export function shouldStartRealtimeOnConnect(decision: RealtimeStartDecision): boolean {
  if (decision.isIncoming) return true;
  return (decision.remoteCount ?? 0) > 0;
}
