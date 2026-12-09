export type VisibleUnreadChannel = {
  type: string;
  unread: number;
  isBot?: boolean;
  peerUsername?: string;
};
export function visibleChannelUnreadTotal(channels: VisibleUnreadChannel[]): number {
  return channels.reduce((total, channel) => {
    const visible =
      channel.type === 'O' ||
      channel.type === 'P' ||
      channel.type === 'G' ||
      (channel.type === 'D' && (channel.isBot || !!channel.peerUsername));
    if (!visible) return total;
    return total + Math.max(0, Math.trunc(Number(channel.unread) || 0));
  }, 0);
}
export function nextRealtimeUnreadCount(input: {
  previousUnread: number;
  previousLastPostAt: number;
  previousLastViewedAt: number;
  incomingLastPostAt: number;
  shouldMarkRead: boolean;
  distinctRealtimeEvent: boolean;
}): number {
  if (input.shouldMarkRead) return 0;
  if (input.incomingLastPostAt <= input.previousLastViewedAt) return input.previousUnread;
  if (
    input.incomingLastPostAt > input.previousLastPostAt ||
    (input.distinctRealtimeEvent && input.incomingLastPostAt === input.previousLastPostAt)
  ) {
    return input.previousUnread + 1;
  }
  return input.previousUnread;
}
