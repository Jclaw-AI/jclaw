import {SSE_FALLBACK_POLL_MS, SSE_WATCHDOG_MS, sseRetryPlan} from './sseRetryPlan.ts';
export type DesktopEventHandler = (event: MessageEvent) => void;
const listeners = new Map<string, Set<EventListener>>();
let stream: EventSource | null = null;
let failureCount = 0;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let fallbackTimer: ReturnType<typeof setInterval> | null = null;
let degraded = false;
let windowHooked = false;
let lastEventId = '';
let watchdogTimer: ReturnType<typeof setTimeout> | null = null;
let lastActivityAt = 0;
let streamGotEvent = false;
let heartbeatSeen = false;
let openCount = 0;
let connectStartedAt = 0;
let connectResumed = false;
const LIVENESS_EVENTS = ['heartbeat', 'ready', 'replay-complete'];
function listenerCount() {
  let count = 0;
  listeners.forEach((group) => {
    count += group.size;
  });
  return count;
}
function attachListeners(source: EventSource) {
  listeners.forEach((group, eventName) => {
    group.forEach((listener) => source.addEventListener(eventName, listener));
  });
}
function streamURL() {
  if (!lastEventId) return '/api/desktop/events';
  return `/api/desktop/events?last_event_id=${encodeURIComponent(lastEventId)}`;
}
function dispatchSyntheticOpen() {
  const group = listeners.get('open');
  if (!group || group.size === 0) return;
  const event = new MessageEvent('open', {data: JSON.stringify({synthetic: true})});
  group.forEach((listener) => {
    try {
      listener(event);
    } catch {}
  });
}
function startFallbackPolling() {
  if (fallbackTimer || typeof setInterval === 'undefined') return;
  degraded = true;
  fallbackTimer = setInterval(dispatchSyntheticOpen, SSE_FALLBACK_POLL_MS);
  dispatchSyntheticOpen();
}
function stopFallbackPolling() {
  if (fallbackTimer) {
    clearInterval(fallbackTimer);
    fallbackTimer = null;
  }
  degraded = false;
}
function clearReconnectTimer() {
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
}
function clearWatchdog() {
  if (watchdogTimer) {
    clearTimeout(watchdogTimer);
    watchdogTimer = null;
  }
}
function armWatchdog(delayMs = SSE_WATCHDOG_MS) {
  clearWatchdog();
  if (!stream || listenerCount() === 0) return;
  watchdogTimer = setTimeout(checkWatchdog, delayMs);
}
function markActivity() {
  if (!stream) return;
  lastActivityAt = Date.now();
  if (!streamGotEvent) {
    streamGotEvent = true;
    failureCount = 0;
  }
  armWatchdog();
}
function checkWatchdog() {
  watchdogTimer = null;
  if (!stream || listenerCount() === 0) return;
  const idleMs = Date.now() - lastActivityAt;
  if (idleMs < SSE_WATCHDOG_MS) {
    armWatchdog(SSE_WATCHDOG_MS - idleMs);
    return;
  }
  if (!heartbeatSeen) return;
  teardownStream();
  if (streamGotEvent) {
    clearReconnectTimer();
    failureCount = 0;
    openStream();
  } else {
    scheduleReconnect();
  }
}
function teardownStream() {
  clearWatchdog();
  if (stream) {
    stream.onopen = null;
    stream.onerror = null;
    stream.close();
    stream = null;
  }
}
function scheduleReconnect() {
  if (reconnectTimer || listenerCount() === 0) return;
  failureCount += 1;
  const plan = sseRetryPlan(failureCount);
  if (plan.degraded) startFallbackPolling();
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    openStream();
  }, plan.delayMs);
}
function hookWindowRecovery() {
  if (windowHooked || typeof window === 'undefined') return;
  windowHooked = true;
  const retryNow = (force: boolean) => {
    if (listenerCount() === 0) return;
    if (stream) {
      if (!force && Date.now() - lastActivityAt < SSE_WATCHDOG_MS) return;
      teardownStream();
    }
    clearReconnectTimer();
    failureCount = 0;
    openStream();
  };
  window.addEventListener('online', () => retryNow(true));
  window.addEventListener('visibilitychange', () => {
    if (typeof document !== 'undefined' && document.visibilityState === 'visible') retryNow(false);
  });
}
function openStream(): EventSource | null {
  if (stream || typeof EventSource === 'undefined' || listenerCount() === 0) return stream;
  let source: EventSource;
  try {
    source = new EventSource(streamURL(), {withCredentials: true});
  } catch {
    scheduleReconnect();
    return null;
  }
  stream = source;
  lastActivityAt = Date.now();
  streamGotEvent = false;
  connectStartedAt = lastActivityAt;
  connectResumed = !!lastEventId;
  source.onopen = () => {
    if (stream !== source) return;
    lastActivityAt = Date.now();
    openCount += 1;
    stopFallbackPolling();
    armWatchdog();
  };
  source.onerror = () => {
    if (stream !== source) return;
    teardownStream();
    scheduleReconnect();
  };
  LIVENESS_EVENTS.forEach((eventName) => {
    source.addEventListener(eventName, () => {
      if (stream !== source) return;
      if (eventName === 'heartbeat') heartbeatSeen = true;
      markActivity();
    });
  });
  attachListeners(source);
  return source;
}
export function subscribeDesktopEvent(eventName: string, handler: DesktopEventHandler) {
  const listener: EventListener = (event) => {
    const message = event as MessageEvent;
    if (message.lastEventId) lastEventId = message.lastEventId;
    if (eventName !== 'open') markActivity();
    handler(message);
  };
  let group = listeners.get(eventName);
  if (!group) {
    group = new Set<EventListener>();
    listeners.set(eventName, group);
  }
  group.add(listener);
  hookWindowRecovery();
  const existing = stream;
  if (existing) {
    existing.addEventListener(eventName, listener);
  } else {
    openStream();
  }
  let subscribed = true;
  return () => {
    if (!subscribed) return;
    subscribed = false;
    if (stream) stream.removeEventListener(eventName, listener);
    group?.delete(listener);
    if (group?.size === 0) listeners.delete(eventName);
    if (listenerCount() === 0) {
      clearReconnectTimer();
      stopFallbackPolling();
      teardownStream();
      failureCount = 0;
      lastEventId = '';
      openCount = 0;
    }
  };
}
export function desktopEventStreamDegraded(): boolean {
  return degraded;
}
export function resetDesktopEventStream() {
  clearReconnectTimer();
  stopFallbackPolling();
  teardownStream();
  failureCount = 0;
  lastEventId = '';
  openCount = 0;
}
export type DesktopEventStreamConnection = {
  openCount: number;
  connectStartedAt: number;
  resumed: boolean;
  degraded: boolean;
};
export function desktopEventStreamConnection(): DesktopEventStreamConnection {
  return {
    openCount,
    connectStartedAt: stream ? connectStartedAt : 0,
    resumed: connectResumed,
    degraded,
  };
}
