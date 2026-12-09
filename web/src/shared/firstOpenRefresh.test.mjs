import assert from 'node:assert/strict';
import test from 'node:test';
class FakeEventSource {
  static instances = [];
  constructor(url) {
    this.url = url;
    this.listeners = new Map();
    this.onopen = null;
    this.onerror = null;
    FakeEventSource.instances.push(this);
  }
  addEventListener(name, fn) {
    if (!this.listeners.has(name)) this.listeners.set(name, new Set());
    this.listeners.get(name).add(fn);
  }
  removeEventListener(name, fn) {
    this.listeners.get(name)?.delete(fn);
  }
  close() {}
  simulateOpen() {
    this.onopen?.();
  }
  simulateError() {
    this.onerror?.();
  }
  simulateEvent(name, data = '{}', lastEventId = '') {
    this.listeners.get(name)?.forEach((listener) => listener({type: name, data, lastEventId}));
  }
}
globalThis.EventSource = FakeEventSource;
globalThis.MessageEvent =
  globalThis.MessageEvent ||
  class {
    constructor(type, init) {
      this.type = type;
      this.data = init?.data;
    }
  };
const {canSkipFirstOpenRefresh, isFirstStreamConnection, FIRST_OPEN_FRESH_MS} =
  await import('./firstOpenRefresh.ts');
const {subscribeDesktopEvent, desktopEventStreamConnection} =
  await import('./desktopEventStream.ts');
const first = {openCount: 1, connectStartedAt: 1000, resumed: false, degraded: false};
const ok = (dataUpdatedAt, extra = {}) => ({
  status: 'success',
  dataUpdatedAt,
  isInvalidated: false,
  ...extra,
});
test('首连 + 建连后刚拿到的缓存:跳过', () => {
  assert.equal(isFirstStreamConnection(first), true);
  assert.equal(canSkipFirstOpenRefresh(ok(1200), first, 1500), true);
  assert.equal(canSkipFirstOpenRefresh(ok(1000), first, 1000 + FIRST_OPEN_FRESH_MS), true);
});
test('缓存早于建连 / 超过新鲜窗口 / 非成功态 / 已失效 / 没有缓存:照旧刷新', () => {
  assert.equal(
    canSkipFirstOpenRefresh(ok(999), first, 1500),
    false,
    '建连前拿到的快照可能漏掉中间事件',
  );
  assert.equal(canSkipFirstOpenRefresh(ok(1200), first, 1200 + FIRST_OPEN_FRESH_MS + 1), false);
  assert.equal(canSkipFirstOpenRefresh(ok(1200, {status: 'error'}), first, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(ok(1200, {status: 'pending'}), first, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(ok(1200, {isInvalidated: true}), first, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(ok(0), first, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(undefined, first, 1500), false);
});
test('重连 / 续传 / 降级 / 无连接:一律照旧刷新', () => {
  const fresh = ok(1200);
  assert.equal(canSkipFirstOpenRefresh(fresh, {...first, openCount: 2}, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(fresh, {...first, openCount: 0}, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(fresh, {...first, resumed: true}, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(fresh, {...first, degraded: true}, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(fresh, {...first, connectStartedAt: 0}, 1500), false);
  assert.equal(canSkipFirstOpenRefresh(fresh, null, 1500), false);
});
test('desktopEventStream 如实报告首连与重连', () => {
  FakeEventSource.instances = [];
  const realTimeout = globalThis.setTimeout;
  const timers = [];
  globalThis.setTimeout = (fn) => {
    timers.push(fn);
    return timers.length;
  };
  const off = subscribeDesktopEvent('chat-message', () => {});
  try {
    const before = Date.now();
    const s1 = FakeEventSource.instances[0];
    assert.equal(desktopEventStreamConnection().openCount, 0, '还没 open');
    s1.simulateOpen();
    let conn = desktopEventStreamConnection();
    assert.equal(conn.openCount, 1);
    assert.equal(conn.resumed, false);
    assert.ok(conn.connectStartedAt >= before);
    assert.equal(isFirstStreamConnection(conn), true);
    s1.simulateEvent('chat-message', '{}', '42');
    s1.simulateError();
    timers.splice(0).forEach((fn) => fn());
    const s2 = FakeEventSource.instances[1];
    assert.match(s2.url, /last_event_id=42/);
    s2.simulateOpen();
    conn = desktopEventStreamConnection();
    assert.equal(conn.openCount, 2);
    assert.equal(conn.resumed, true);
    assert.equal(isFirstStreamConnection(conn), false);
  } finally {
    off();
    globalThis.setTimeout = realTimeout;
  }
  assert.equal(desktopEventStreamConnection().openCount, 0);
});
