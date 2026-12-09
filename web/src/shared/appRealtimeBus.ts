export type AppRealtimeHandler = (event: MessageEvent) => void;
const chatMessageListeners = new Set<AppRealtimeHandler>();
let activeChatChannel = '';
export function subscribeAppChatMessage(handler: AppRealtimeHandler) {
  chatMessageListeners.add(handler);
  return () => {
    chatMessageListeners.delete(handler);
  };
}
export function publishAppChatMessage(event: MessageEvent) {
  chatMessageListeners.forEach((handler) => {
    try {
      handler(event);
    } catch {}
  });
}
export function setActiveAppChatChannel(channelId?: string) {
  activeChatChannel = String(channelId || '').trim();
}
export function getReadableActiveChatChannel(documentHidden = false) {
  return documentHidden ? '' : activeChatChannel;
}
export function presenceStateForActivity(lastActivityAt: number, now: number, awayAfterMs: number) {
  return now - lastActivityAt >= awayAfterMs ? ('away' as const) : ('online' as const);
}
