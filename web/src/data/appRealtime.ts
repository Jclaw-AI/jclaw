import {useEffect, useRef} from 'react';
import {useQueryClient} from '@tanstack/react-query';
import {
  CHAT_CHANNELS_QUERY_KEY,
  chatMessagesQueryKey,
  chatRealtimeInfo,
  fetchAndMergeChatMessages,
  mergeRealtimeChatPost,
  patchChatChannelPreview,
} from './chat';
import {type ChatMessageCache} from './chatMessageState';
import {listChannels} from '../shared/api/endpoints';
import {desktopEventStreamConnection, subscribeDesktopEvent} from '../shared/desktopEventStream';
import {canSkipFirstOpenRefresh} from '../shared/firstOpenRefresh';
import {getReadableActiveChatChannel, publishAppChatMessage} from '../shared/appRealtimeBus';
import {fetchPresenceSnapshot, patchPresenceEvent, PRESENCE_QUERY_KEY} from '../shared/presence';
import {reduceReplaySignal, type ReplayReconcileState} from './replayReconcile';
function channelId(channel: any) {
  return String(channel?.id || channel?.channel_id || '').trim();
}
function numberField(value: unknown) {
  const number = Number(value || 0);
  return Number.isFinite(number) ? number : 0;
}
export function useAppRealtime(enabled: boolean, currentUsername?: string) {
  const queryClient = useQueryClient();
  const usernameRef = useRef(currentUsername);
  const timersRef = useRef<Record<string, ReturnType<typeof setTimeout>>>({});
  const inFlightRef = useRef<Record<string, boolean>>({});
  const pendingRef = useRef<Record<string, boolean>>({});
  const realtimePostIdsRef = useRef<Record<string, Set<string>>>({});
  const latestChannelPatchRef = useRef<Record<string, ReturnType<typeof chatRealtimeInfo>>>({});
  const latestPresenceRef = useRef<Record<string, any>>({});
  const seenEventKeysRef = useRef(new Set<string>());
  usernameRef.current = currentUsername;
  useEffect(() => {
    if (!enabled) return;
    let closed = false;
    latestChannelPatchRef.current = {};
    latestPresenceRef.current = {};
    seenEventKeysRef.current.clear();
    const clearTimers = () => {
      Object.values(timersRef.current).forEach(clearTimeout);
      timersRef.current = {};
      pendingRef.current = {};
      realtimePostIdsRef.current = {};
    };
    const runFetch = (target: string) => {
      if (closed || !target) return;
      if (inFlightRef.current[target]) {
        pendingRef.current[target] = true;
        return;
      }
      inFlightRef.current[target] = true;
      const realtimePostIds = Array.from(realtimePostIdsRef.current[target] || []);
      delete realtimePostIdsRef.current[target];
      fetchAndMergeChatMessages(queryClient, target, realtimePostIds, usernameRef.current)
        .catch(() => {
          if (!closed) queryClient.invalidateQueries({queryKey: chatMessagesQueryKey(target)});
        })
        .finally(() => {
          delete inFlightRef.current[target];
          if (pendingRef.current[target] && !closed) {
            delete pendingRef.current[target];
            scheduleFetch(target);
          }
        });
    };
    const scheduleFetch = (target: string, realtimePostId?: string) => {
      if (closed || !target) return;
      if (realtimePostId) (realtimePostIdsRef.current[target] ||= new Set()).add(realtimePostId);
      if (inFlightRef.current[target]) {
        pendingRef.current[target] = true;
        return;
      }
      const existing = timersRef.current[target];
      if (existing) clearTimeout(existing);
      timersRef.current[target] = setTimeout(() => {
        delete timersRef.current[target];
        runFetch(target);
      }, 450);
    };
    let replayState: ReplayReconcileState = {replayGap: false};
    let compatibilityTimer: ReturnType<typeof setTimeout> | null = null;
    let reconcileTimer: ReturnType<typeof setTimeout> | null = null;
    const catchUp = (
      forceCurrentMessages = false,
      includePresence = true,
      allowFirstOpenSkip = false,
    ) => {
      const connection =
        allowFirstOpenSkip && !forceCurrentMessages ? desktopEventStreamConnection() : null;
      const now = Date.now();
      const skipPresence =
        !!connection &&
        canSkipFirstOpenRefresh(queryClient.getQueryState(PRESENCE_QUERY_KEY), connection, now);
      const skipChannels =
        !!connection &&
        canSkipFirstOpenRefresh(
          queryClient.getQueryState(CHAT_CHANNELS_QUERY_KEY),
          connection,
          now,
        );
      if (includePresence && !skipPresence) {
        latestPresenceRef.current = {};
        void queryClient
          .fetchQuery({queryKey: PRESENCE_QUERY_KEY, queryFn: fetchPresenceSnapshot, staleTime: 0})
          .then(() =>
            Object.values(latestPresenceRef.current).forEach((item) =>
              patchPresenceEvent(queryClient, item),
            ),
          )
          .catch(() => undefined);
      }
      const reconcileActiveChannel = (data: any) => {
        const current = getReadableActiveChatChannel(
          typeof document !== 'undefined' && document.hidden,
        );
        if (!current) return;
        const item = (Array.isArray(data?.channels) ? data.channels : []).find(
          (candidate: any) => channelId(candidate) === current,
        );
        const cached = queryClient.getQueryData<ChatMessageCache>(chatMessagesQueryKey(current));
        const latestCachedAt = (cached?.posts || []).reduce(
          (latest, post) => Math.max(latest, numberField(post?.create_at)),
          0,
        );
        if (forceCurrentMessages || numberField(item?.last_post_at) > latestCachedAt)
          scheduleFetch(current);
      };
      if (skipChannels) {
        reconcileActiveChannel(queryClient.getQueryData(CHAT_CHANNELS_QUERY_KEY));
        return;
      }
      latestChannelPatchRef.current = {};
      void queryClient
        .fetchQuery({queryKey: CHAT_CHANNELS_QUERY_KEY, queryFn: listChannels, staleTime: 0})
        .then((data: any) => {
          reconcileActiveChannel(data);
          Object.values(latestChannelPatchRef.current).forEach((info) => patchChannel(info));
        })
        .catch(() => undefined);
    };
    const patchChannel = (info: ReturnType<typeof chatRealtimeInfo>) => {
      const activeChannelId = getReadableActiveChatChannel(
        typeof document !== 'undefined' && document.hidden,
      );
      return patchChatChannelPreview(queryClient, {
        channelId: info.channelId,
        preview: info.preview || (info.hasFiles ? '附件' : ''),
        lastPostAt: info.createAt,
        senderUsername: info.sender,
        currentUsername: usernameRef.current,
        activeChannelId,
        isMine: info.isMine,
        realtimeEvent: true,
      });
    };
    const onMessage = (event: MessageEvent) => {
      let payload: Record<string, unknown> = {};
      try {
        payload = JSON.parse(event.data || '{}') || {};
      } catch {
        return;
      }
      const previewInfo = chatRealtimeInfo(payload);
      const eventKey =
        previewInfo.postId ||
        previewInfo.clientMsgId ||
        [previewInfo.channelId, previewInfo.createAt, previewInfo.sender, previewInfo.preview].join(
          ':',
        );
      if (eventKey && seenEventKeysRef.current.has(eventKey)) return;
      if (eventKey) {
        seenEventKeysRef.current.add(eventKey);
        if (seenEventKeysRef.current.size > 512) {
          const oldest = seenEventKeysRef.current.values().next().value;
          if (oldest) seenEventKeysRef.current.delete(oldest);
        }
      }
      const info = mergeRealtimeChatPost(queryClient, payload);
      if (!info.channelId) {
        queryClient.invalidateQueries({queryKey: ['chat-msgs']});
        queryClient.invalidateQueries({queryKey: CHAT_CHANNELS_QUERY_KEY});
      } else {
        latestChannelPatchRef.current[info.channelId] = info;
        const patched = patchChannel(info);
        if (!patched) {
          void queryClient
            .fetchQuery({queryKey: CHAT_CHANNELS_QUERY_KEY, queryFn: listChannels, staleTime: 0})
            .then((data: any) => {
              const authoritative = (Array.isArray(data?.channels) ? data.channels : []).find(
                (candidate: any) => channelId(candidate) === info.channelId,
              );
              if (numberField(authoritative?.last_post_at) < info.createAt) {
                patchChannel(latestChannelPatchRef.current[info.channelId] || info);
              }
            })
            .catch(() => undefined);
        }
        scheduleFetch(info.channelId, info.postId);
      }
      publishAppChatMessage(event);
    };
    const onPresence = (event: MessageEvent) => {
      try {
        const payload = JSON.parse(event.data || '{}');
        const username = String(payload?.username || '')
          .trim()
          .toLowerCase();
        if (username) latestPresenceRef.current[username] = payload;
        patchPresenceEvent(queryClient, payload);
      } catch {}
    };
    const onReady = (event: MessageEvent) => {
      try {
        const payload = JSON.parse(event.data || '{}');
        replayState = reduceReplaySignal(replayState, 'ready', payload).state;
      } catch {
        replayState = reduceReplaySignal(replayState, 'ready').state;
      }
      if (compatibilityTimer) clearTimeout(compatibilityTimer);
      compatibilityTimer = setTimeout(() => {
        compatibilityTimer = null;
        catchUp(replayState.replayGap, true, true);
      }, 2000);
    };
    const onReplayComplete = () => {
      if (compatibilityTimer) clearTimeout(compatibilityTimer);
      compatibilityTimer = null;
      const decision = reduceReplaySignal(replayState, 'replay-complete');
      replayState = decision.state;
      if (decision.reconcile) catchUp(decision.forceCurrentMessages, true, true);
    };
    const onOpen = (event: MessageEvent) => {
      try {
        if (JSON.parse(event.data || '{}')?.synthetic === true) catchUp(false);
      } catch {}
    };
    const onChatReconcile = () => {
      if (reconcileTimer) clearTimeout(reconcileTimer);
      reconcileTimer = setTimeout(() => {
        reconcileTimer = null;
        catchUp(true, false);
      }, 250);
    };
    const unsubscribers = [
      subscribeDesktopEvent('open', onOpen),
      subscribeDesktopEvent('ready', onReady),
      subscribeDesktopEvent('replay-complete', onReplayComplete),
      subscribeDesktopEvent('chat-message', onMessage),
      subscribeDesktopEvent('chat-reconcile', onChatReconcile),
      subscribeDesktopEvent('presence.changed', onPresence),
    ];
    return () => {
      closed = true;
      clearTimers();
      if (compatibilityTimer) clearTimeout(compatibilityTimer);
      if (reconcileTimer) clearTimeout(reconcileTimer);
      unsubscribers.forEach((unsubscribe) => unsubscribe());
    };
  }, [currentUsername, enabled, queryClient]);
}
