export type ChatDraftStore = {
  get: (channelId: string | undefined) => string;
  save: (channelId: string | undefined, text: string) => void;
  clear: (channelId: string | undefined) => void;
  size: () => number;
};
export function createChatDraftStore(): ChatDraftStore {
  const drafts = new Map<string, string>();
  return {
    get: (channelId) => (channelId ? (drafts.get(channelId) ?? '') : ''),
    save: (channelId, text) => {
      if (!channelId) return;
      if (String(text || '').trim()) drafts.set(channelId, text);
      else drafts.delete(channelId);
    },
    clear: (channelId) => {
      if (channelId) drafts.delete(channelId);
    },
    size: () => drafts.size,
  };
}
export function switchChatDraft(
  store: ChatDraftStore,
  fromId: string | undefined,
  toId: string | undefined,
  currentText: string,
): string {
  if (fromId === toId) return currentText;
  store.save(fromId, currentText);
  return store.get(toId);
}
let scopedUser = '';
let scopedStore: ChatDraftStore = createChatDraftStore();
export function chatDraftStoreFor(username: string | undefined): ChatDraftStore {
  const key = String(username || '');
  if (key !== scopedUser) {
    scopedUser = key;
    scopedStore = createChatDraftStore();
  }
  return scopedStore;
}
export function clearChatDrafts() {
  scopedUser = '';
  scopedStore = createChatDraftStore();
}
