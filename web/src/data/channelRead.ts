import type {ChatChannelUI} from './chat';
type ReadableChannel = Pick<ChatChannelUI, 'id' | 'unread' | 'time'>;
export type ChannelReadTarget = {
  channelId: string;
  unread: number;
  lastPostAt: number;
  signature: string;
};
export type ChannelReadReconcileState = {
  inFlight?: string;
  succeeded?: string;
};
export function shouldStartChannelRead(
  state: ChannelReadReconcileState,
  signature: string,
): boolean {
  return !!signature && state.inFlight !== signature && state.succeeded !== signature;
}
export function beginChannelRead(
  state: ChannelReadReconcileState,
  signature: string,
): ChannelReadReconcileState {
  return {...state, inFlight: signature};
}
export function settleChannelRead(
  state: ChannelReadReconcileState,
  signature: string,
  succeeded: boolean,
): ChannelReadReconcileState {
  if (state.inFlight !== signature) return state;
  return {
    inFlight: undefined,
    succeeded: succeeded ? signature : state.succeeded,
  };
}
export function resolveChannelReadTarget(
  activeChannel?: ReadableChannel,
): ChannelReadTarget | undefined {
  const channelId = String(activeChannel?.id || '').trim();
  const unread = Math.max(0, Math.trunc(Number(activeChannel?.unread) || 0));
  if (!channelId || unread === 0) return undefined;
  const lastPostAt = Math.max(0, Math.trunc(Number(activeChannel?.time) || 0));
  return {
    channelId,
    unread,
    lastPostAt,
    signature: `${channelId}:${unread}:${lastPostAt}`,
  };
}
