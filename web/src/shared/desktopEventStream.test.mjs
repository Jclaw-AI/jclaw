import assert from 'node:assert/strict';
import test from 'node:test';
class FakeEventSource {
  static instances = [];
  constructor(url) {
    this.url = url;
    this.readyState = 0;
    this.listeners = new Map();
    this.closed = false;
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
  close() {
    this.closed = true;
    this.readyState = 2;
  }
  simulateOpen() {
    this.readyState = 1;
    this.onopen?.();
  }
  simulateError() {
    this.onerror?.();
  }
  simulateEvent(name, data = '{}', lastEventId = '') {
    const event = {type: name, data, lastEventId};
    this.listeners.get(name)?.forEach((listener) => listener(event));
  }
}
function installFakeTimers() {
  const timers = [];
  let seq = 0;
  let now = 0;
  const realRandom = Math.random;
  Math.random = () => 0.5;
  const realTimeout = globalThis.setTimeout;
  const realInterval = globalThis.setInterval;
  const realClearTimeout = globalThis.clearTimeout;
  const realClearInterval = globalThis.clearInterval;
  globalThis.setTimeout = (fn, ms) => {
    const id = ++seq;
    timers.push({id, fn, at: now + (ms || 0), repeat: 0});
    return id;
  };
  globalThis.setInterval = (fn, ms) => {
    const id = ++seq;
    timers.push({id, fn, at: now + (ms || 0), repeat: ms || 1});
    return id;
  };
  globalThis.clearTimeout = (id) => {
    const i = timers.findIndex((t) => t.id === id);
    if (i >= 0) timers.splice(i, 1);
  };
  globalThis.clearInterval = globalThis.clearTimeout;
  return {
    advance(ms) {
      const target = now + ms;
      for (;;) {
        const due = timers.filter((t) => t.at <= target).sort((a, b) => a.at - b.at)[0];
        if (!due) break;
        now = due.at;
        if (due.repeat) due.at = now + due.repeat;
        else timers.splice(timers.indexOf(due), 1);
        due.fn();
      }
      now = target;
    },
    pendingCount: () => timers.length,
    restore() {
      Math.random = realRandom;
      globalThis.setTimeout = realTimeout;
      globalThis.setInterval = realInterval;
      globalThis.clearTimeout = realClearTimeout;
      globalThis.clearInterval = realClearInterval;
    },
  };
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
const {subscribeDesktopEvent, desktopEventStreamDegraded, resetDesktopEventStream} =
  await import('./desktopEventStream.ts');
function reset() {
  FakeEventSource.instances = [];
}
function failEveryAttempt(clock, totalMs, stepMs = 250) {
  let handled = 0;
  const failNew = () => {
    while (handled < FakeEventSource.instances.length) {
      FakeEventSource.instances[handled++].simulateError();
    }
  };
  failNew();
  for (let elapsed = 0; elapsed < totalMs; elapsed += stepMs) {
    clock.advance(stepMs);
    failNew();
  }
}
function withSubscription(eventName, handler, body) {
  const clock = installFakeTimers();
  const off = subscribeDesktopEvent(eventName, handler);
  try {
    body(clock);
  } finally {
    off();
    clock.restore();
  }
}
test('失败后按退避重连,不是固定间隔猛打(止风暴)', () => {
  reset();
  withSubscription(
    'open',
    () => {},
    (clock) => {
      assert.equal(FakeEventSource.instances.length, 1, '订阅即建连');
      failEveryAttempt(clock, 60000);
      const attempts = FakeEventSource.instances.length;
      assert.ok(attempts < 10, `一分钟内重连 ${attempts} 次,退避没生效(原生固定 3s 约 20 次)`);
      assert.ok(attempts >= 4, `一分钟只重连 ${attempts} 次,过于保守`);
    },
  );
});
test('★出错立刻 close 掉旧连接:不给原生那套固定间隔重试留活口', () => {
  reset();
  withSubscription(
    'open',
    () => {},
    () => {
      const first = FakeEventSource.instances[0];
      first.simulateError();
      assert.equal(first.closed, true, '必须 close(),否则原生会在后台按 ~3s 一直重试');
    },
  );
});
test('explicit auth reset closes the old credential stream immediately', () => {
  reset();
  withSubscription(
    'open',
    () => {},
    () => {
      const current = FakeEventSource.instances[0];
      resetDesktopEventStream();
      assert.equal(current.closed, true);
      assert.equal(desktopEventStreamDegraded(), false);
    },
  );
});
test('★连续失败到阈值→降级低频轮询,消费方靠合成 open 继续拿到数据(页面不再冻住)', () => {
  reset();
  let refreshes = 0;
  withSubscription(
    'open',
    () => {
      refreshes += 1;
    },
    (clock) => {
      failEveryAttempt(clock, 120000);
      assert.equal(desktopEventStreamDegraded(), true, '连续失败后应降级到兜底轮询');
      const before = refreshes;
      clock.advance(40000);
      assert.ok(
        refreshes > before,
        `降级期间必须周期性补数据,否则页面就是「卡住」(before=${before} after=${refreshes})`,
      );
    },
  );
});
test('★重连成功后自动切回实时并停掉轮询,不需要用户手动刷新页面', () => {
  reset();
  let refreshes = 0;
  withSubscription(
    'open',
    () => {
      refreshes += 1;
    },
    (clock) => {
      failEveryAttempt(clock, 120000);
      assert.equal(desktopEventStreamDegraded(), true);
      const before = FakeEventSource.instances.length;
      clock.advance(70000);
      assert.ok(FakeEventSource.instances.length > before, '降级期间必须继续在后台尝试 SSE');
      FakeEventSource.instances[FakeEventSource.instances.length - 1].simulateOpen();
      assert.equal(desktopEventStreamDegraded(), false, '连上后必须退出降级');
      const after = refreshes;
      clock.advance(60000);
      assert.equal(refreshes, after, '已回到实时,不该再合成 open(否则白白多刷)');
    },
  );
});
test('最后一个订阅者退订后彻底停手(不留定时器/连接)', () => {
  reset();
  const clock = installFakeTimers();
  try {
    const off = subscribeDesktopEvent('chat-message', () => {});
    FakeEventSource.instances[0].simulateError();
    off();
    const countAtUnsub = FakeEventSource.instances.length;
    clock.advance(300000);
    assert.equal(FakeEventSource.instances.length, countAtUnsub, '退订后不该再重连');
    assert.equal(desktopEventStreamDegraded(), false);
  } finally {
    clock.restore();
  }
});
test('manual reconnect carries the last delivered event id', () => {
  reset();
  withSubscription(
    'chat-message',
    () => {},
    (clock) => {
      const first = FakeEventSource.instances[0];
      assert.equal(first.url, '/api/desktop/events');
      first.simulateEvent('chat-message', '{}', 'event-42');
      first.simulateError();
      clock.advance(10000);
      const latest = FakeEventSource.instances.at(-1);
      assert.notEqual(latest, first);
      assert.equal(latest.url, '/api/desktop/events?last_event_id=event-42');
    },
  );
});
