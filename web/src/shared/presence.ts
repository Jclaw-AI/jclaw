import {useEffect, useRef} from 'react';
import {useQuery, useQueryClient, type QueryClient} from '@tanstack/react-query';
import {apiJson} from './api/http';
import {presenceStateForActivity} from './appRealtimeBus';
export type PresenceState = 'online' | 'away' | 'offline';
export type PresenceItem = {
  username: string;
  state: PresenceState;
  last_seen_at?: string;
  updated_at?: string;
  version?: number;
  devices?: number;
};
export type PresenceResponse = {
  presence?: PresenceItem[];
  now?: string;
};
export const PRESENCE_QUERY_KEY = ['presence'] as const;
export const PRESENCE_AWAY_AFTER_MS = 5 * 60000;
const latestPresenceEvents = new Map<string, PresenceItem>();
const PRESENCE_DEVICE_ID = (() => {
  if (typeof sessionStorage === 'undefined') return `web-${Date.now().toString(36)}`;
  const key = 'jclaw_presence_device_id';
  const existing = sessionStorage.getItem(key);
  if (existing) return existing;
  const created = `web-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
  sessionStorage.setItem(key, created);
  return created;
})();
export function usePresenceSnapshot(enabled: boolean) {
  return useQuery({
    queryKey: PRESENCE_QUERY_KEY,
    queryFn: fetchPresenceSnapshot,
    enabled,
    retry: 1,
    staleTime: 20000,
    refetchInterval: enabled ? 30000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: 'always',
  });
}
export function fetchPresenceSnapshot() {
  return apiJson<PresenceResponse>('/api/presence').then((snapshot) => {
    if (!latestPresenceEvents.size) return snapshot;
    const items = [...(snapshot.presence || [])];
    latestPresenceEvents.forEach((event, username) => {
      const index = items.findIndex((item) => item.username.toLowerCase() === username);
      const snapshotVersion = Number(index >= 0 ? items[index].version || 0 : 0);
      const eventVersion = Number(event.version || 0);
      const snapshotAt =
        Date.parse(index >= 0 ? items[index].updated_at || items[index].last_seen_at || '' : '') ||
        0;
      const eventAt = Date.parse(event.updated_at || event.last_seen_at || '') || 0;
      const snapshotIsCurrent =
        snapshotVersion > eventVersion ||
        (snapshotVersion === 0 && eventVersion === 0 && snapshotAt > 0 && snapshotAt >= eventAt);
      if (index >= 0 && snapshotIsCurrent) {
        latestPresenceEvents.delete(username);
        return;
      }
      if (index >= 0) items[index] = {...items[index], ...event};
      else items.push(event);
    });
    return {...snapshot, presence: items};
  });
}
function sendPresence(state: 'online' | 'away' | 'background') {
  return apiJson<any>('/api/presence/state', {
    method: 'POST',
    body: JSON.stringify({state, platform: 'web', device_id: PRESENCE_DEVICE_ID}),
    keepalive: state === 'background',
  });
}
export function endPresenceSession() {
  return apiJson<any>(
    '/api/presence/state',
    {
      method: 'POST',
      body: JSON.stringify({state: 'background', platform: 'web', device_id: PRESENCE_DEVICE_ID}),
      keepalive: true,
    },
    1000,
  );
}
export function usePresenceHeartbeat(enabled: boolean, username?: string) {
  const queryClient = useQueryClient();
  const usernameRef = useRef(username);
  usernameRef.current = username;
  useEffect(() => {
    if (!enabled || typeof document === 'undefined') return;
    let lastActivityAt = Date.now();
    let lastSentState: PresenceState | '' = '';
    const heartbeat = async (forceOnline = false) => {
      const now = Date.now();
      const state = forceOnline
        ? 'online'
        : presenceStateForActivity(lastActivityAt, now, PRESENCE_AWAY_AFTER_MS);
      try {
        const response = await sendPresence(state);
        lastSentState = state;
        const returned = response?.presence || response?.state;
        if (returned && typeof returned === 'object') {
          patchPresenceEvent(queryClient, returned as PresenceItem);
        } else if (usernameRef.current) {
          patchPresenceEvent(
            queryClient,
            {
              username: usernameRef.current,
              state,
              last_seen_at: new Date(now).toISOString(),
            },
            true,
          );
        }
      } catch {}
    };
    const recordActivity = () => {
      lastActivityAt = Date.now();
      if (lastSentState === 'away') void heartbeat(true);
    };
    const onFocus = () => {
      recordActivity();
      void heartbeat(true);
    };
    const onVisibility = () => {
      if (document.visibilityState === 'visible') onFocus();
    };
    const activityEvents: (keyof WindowEventMap)[] = [
      'pointerdown',
      'keydown',
      'touchstart',
      'scroll',
    ];
    void heartbeat(true);
    const timer = setInterval(() => void heartbeat(), 25000);
    activityEvents.forEach((event) =>
      window.addEventListener(event, recordActivity, {passive: true}),
    );
    document.addEventListener('visibilitychange', onVisibility);
    window.addEventListener('focus', onFocus);
    return () => {
      clearInterval(timer);
      activityEvents.forEach((event) => window.removeEventListener(event, recordActivity));
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('focus', onFocus);
      void sendPresence('background').catch(() => undefined);
    };
  }, [enabled, queryClient, username]);
}
export function patchPresenceEvent(queryClient: QueryClient, payload: PresenceItem, force = false) {
  const username = String(payload?.username || '')
    .trim()
    .toLowerCase();
  if (!username) return;
  if (!force) {
    const latest = latestPresenceEvents.get(username);
    if (!latest || Number(latest.version || 0) <= Number(payload.version || 0)) {
      latestPresenceEvents.set(username, {...payload, username});
    }
  }
  queryClient.setQueryData<PresenceResponse | undefined>(PRESENCE_QUERY_KEY, (current) => {
    const items = current?.presence || [];
    const previous = items.find((item) => item.username.toLowerCase() === username);
    if (!force && previous && Number(previous.version || 0) > Number(payload.version || 0))
      return current;
    return {
      ...(current || {}),
      presence: [
        ...items.filter((item) => item.username.toLowerCase() !== username),
        {...(previous || {}), ...payload, username},
      ],
    };
  });
}
