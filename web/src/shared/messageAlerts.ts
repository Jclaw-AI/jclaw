import {useEffect, useRef} from 'react';
import {useQueryClient} from '@tanstack/react-query';
import {playMessageChime} from './callAudio';
import {desktopEventStreamConnection, subscribeDesktopEvent} from './desktopEventStream';
import {canSkipFirstOpenRefresh, isFirstStreamConnection} from './firstOpenRefresh';
import {subscribeAppChatMessage} from './appRealtimeBus';
import {currentPageFocused, shouldOfferNotifyPrompt} from './webAttention';
type Translate = (k: string, v?: Record<string, string | number>) => string;
export type MessageAlertPayload = {
  who: string;
  text: string;
  channel: string;
  senderUsername?: string;
  at?: number;
};
const SOUND_KEY = 'jclaw_msg_sound';
const DESKTOP_KEY = 'jclaw_desktop_notify';
export function msgSoundEnabled(): boolean {
  if (typeof localStorage === 'undefined') return true;
  return localStorage.getItem(SOUND_KEY) !== 'off';
}
export function setMsgSoundEnabled(on: boolean) {
  try {
    localStorage.setItem(SOUND_KEY, on ? 'on' : 'off');
  } catch {}
}
type DesktopShellBridge = {
  isDesktopShell?: () => boolean;
  notify?: (title: string, body: string, tag: string) => void;
};
function desktopShell(): DesktopShellBridge | null {
  if (typeof window === 'undefined') return null;
  const b = (
    window as unknown as {
      jclawDesktopCallState?: DesktopShellBridge;
    }
  ).jclawDesktopCallState;
  return b && b.isDesktopShell?.() && typeof b.notify === 'function' ? b : null;
}
function notifyViaDesktopShell(title: string, body: string, tag: string): boolean {
  const b = desktopShell();
  if (!b) return false;
  try {
    b.notify!(String(title || 'JClaw'), String(body || ''), String(tag || 'notice'));
    return true;
  } catch {
    return false;
  }
}
export function desktopNotifyEnabled(): boolean {
  if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return false;
  if (typeof localStorage === 'undefined') return true;
  return localStorage.getItem(DESKTOP_KEY) !== 'off';
}
const NOTIFY_PROMPT_KEY = 'jclaw_notify_prompt';
export function notifyPromptVisible(): boolean {
  if (typeof window === 'undefined') return false;
  let flag: string | null = null;
  let dismissed = false;
  try {
    flag = localStorage.getItem(DESKTOP_KEY);
    dismissed = localStorage.getItem(NOTIFY_PROMPT_KEY) === 'dismissed';
  } catch {}
  return shouldOfferNotifyPrompt({
    inDesktopShell: !!desktopShell(),
    permission: typeof Notification === 'undefined' ? undefined : Notification.permission,
    notifyFlag: flag,
    promptDismissed: dismissed,
  });
}
export function dismissNotifyPrompt() {
  try {
    localStorage.setItem(NOTIFY_PROMPT_KEY, 'dismissed');
  } catch {}
}
export function setDesktopNotify(on: boolean) {
  try {
    localStorage.setItem(DESKTOP_KEY, on ? 'on' : 'off');
  } catch {}
}
export async function enableDesktopNotify(): Promise<boolean> {
  if (typeof Notification === 'undefined') return false;
  let perm = Notification.permission;
  if (perm === 'default') {
    try {
      perm = await Notification.requestPermission();
    } catch {
      return false;
    }
  }
  if (perm !== 'granted') return false;
  setDesktopNotify(true);
  return true;
}
function parseEvent(e: MessageEvent): MessageAlertPayload & {
  mine: boolean;
} {
  let d: any = {};
  try {
    d = JSON.parse(e.data || '{}');
  } catch {}
  const data = d?.data && typeof d.data === 'object' ? d.data : {};
  return {
    who: String(
      d?.sender_display ||
        d?.sender_name ||
        data?.sender_display ||
        data?.sender_name ||
        d?.username ||
        d?.from ||
        data?.username ||
        data?.from ||
        '',
    ).trim(),
    text: String(
      d?.message || d?.text || d?.preview || data?.message || data?.text || data?.preview || '',
    ).trim(),
    channel: String(d?.channel_id || d?.channelId || data?.channel_id || data?.channelId || ''),
    senderUsername:
      String(
        d?.sender || d?.from || d?.username || data?.sender || data?.from || data?.username || '',
      ).trim() || undefined,
    at: Number(d?.create_at || d?.createAt || data?.create_at || data?.createAt || 0) || Date.now(),
    mine: Boolean(d?.from_me || d?.mine || data?.from_me || data?.mine),
  };
}
export function useFeedUnreadChime(unreadCount: number, enabled: boolean, t: Translate) {
  const prevRef = useRef<number | null>(null);
  const lastChimeRef = useRef(0);
  useEffect(() => {
    if (!enabled) return;
    const prev = prevRef.current;
    prevRef.current = unreadCount;
    if (prev == null) return;
    if (unreadCount <= prev) return;
    const now = Date.now();
    if (msgSoundEnabled() && now - lastChimeRef.current > 2500) {
      lastChimeRef.current = now;
      try {
        playMessageChime();
      } catch {}
    }
    const focused = currentPageFocused();
    const fTitle = t('notif.desktop.feedTitle');
    const fBody = t('notif.desktop.feedBody');
    if (notifyViaDesktopShell(fTitle, fBody, 'jclaw-feed')) {
    } else if (!focused && desktopNotifyEnabled()) {
      try {
        const n = new Notification(fTitle, {
          body: fBody,
          tag: 'jclaw-feed',
          renotify: true,
        } as NotificationOptions);
        n.onclick = () => {
          try {
            window.focus();
          } catch {}
          n.close();
        };
      } catch {}
    }
  }, [unreadCount, enabled]);
}
export function useMessageAlerts(
  enabled: boolean,
  nav: string,
  t: Translate,
  onVisibleMessage?: (payload: MessageAlertPayload) => void,
) {
  const queryClient = useQueryClient();
  const navRef = useRef(nav);
  navRef.current = nav;
  const visibleMessageRef = useRef(onVisibleMessage);
  visibleMessageRef.current = onVisibleMessage;
  const lastChimeRef = useRef(0);
  useEffect(() => {
    if (!enabled) return;
    const onMsg = (e: MessageEvent) => {
      const {who, text, channel, senderUsername, at, mine} = parseEvent(e);
      if (mine) return;
      const hidden = typeof document !== 'undefined' && document.hidden;
      const focused = currentPageFocused();
      const onChat = navRef.current === 'chat';
      if (onChat && focused) return;
      const now = Date.now();
      if (msgSoundEnabled() && now - lastChimeRef.current > 2500) {
        lastChimeRef.current = now;
        try {
          playMessageChime();
        } catch {}
      }
      if (!hidden && !onChat) {
        try {
          visibleMessageRef.current?.({who, text, channel, senderUsername, at});
        } catch {}
      }
      const title = who || t('notif.desktop.msgTitle');
      const body = text ? text.slice(0, 80) : t('notif.desktop.msgBody');
      if (notifyViaDesktopShell(title, body, 'jclaw-chat')) {
      } else if (!focused && desktopNotifyEnabled()) {
        try {
          const n = new Notification(title, {
            body,
            tag: 'jclaw-chat',
            renotify: true,
          } as NotificationOptions);
          n.onclick = () => {
            try {
              window.focus();
            } catch {}
            n.close();
          };
        } catch {}
      }
    };
    const refreshNotifications = () => {
      queryClient.invalidateQueries({queryKey: ['notifications']});
      queryClient.invalidateQueries({queryKey: ['notifications-summary']});
    };
    const onStreamOpen = (event: MessageEvent) => {
      let synthetic = false;
      try {
        synthetic = JSON.parse(event?.data || '{}')?.synthetic === true;
      } catch {}
      const connection = synthetic ? null : desktopEventStreamConnection();
      if (!connection || !isFirstStreamConnection(connection)) {
        refreshNotifications();
        return;
      }
      const now = Date.now();
      const needsRefresh = (query: {state: Parameters<typeof canSkipFirstOpenRefresh>[0]}) =>
        !canSkipFirstOpenRefresh(query.state, connection, now);
      queryClient.invalidateQueries(
        {queryKey: ['notifications'], predicate: needsRefresh},
        {cancelRefetch: false},
      );
      queryClient.invalidateQueries(
        {queryKey: ['notifications-summary'], predicate: needsRefresh},
        {cancelRefetch: false},
      );
    };
    const unsubscribers = [
      subscribeDesktopEvent('open', onStreamOpen),
      subscribeAppChatMessage(onMsg),
      subscribeDesktopEvent('notification-feed-updated', refreshNotifications),
    ];
    return () => {
      unsubscribers.forEach((unsubscribe) => unsubscribe());
    };
  }, [enabled, queryClient]);
}
