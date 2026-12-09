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
    if (this.closed) return;
    const event = {type: name, data, lastEventId};
    this.listeners.get(name)?.forEach((listener) => listener(event));
  }
}
function installFakeClock() {
  const timers = [];
  let seq = 0;
  let now = 1800000000000;
  const real = {
    random: Math.random,
    now: Date.now,
    setTimeout: globalThis.setTimeout,
    setInterval: globalThis.setInterval,
    clearTimeout: globalThis.clearTimeout,
    clearInterval: globalThis.clearInterval,
  };
  Math.random = () => 0.5;
  Date.now = () => now;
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
      Math.random = real.random;
      Date.now = real.now;
      globalThis.setTimeout = real.setTimeout;
      globalThis.setInterval = real.setInterval;
      globalThis.clearTimeout = real.clearTimeout;
      globalThis.clearInterval = real.clearInterval;
    },
  };
}
const fakeWindow = new EventTarget();
const fakeDocument = Object.assign(new EventTarget(), {visibilityState: 'visible'});
globalThis.window = fakeWindow;
globalThis.document = fakeDocument;
globalThis.EventSource = FakeEventSource;
globalThis.MessageEvent =
  globalThis.MessageEvent ||
  class {
    constructor(type, init) {
      this.type = type;
      this.data = init?.data;
    }
  };
const {subscribeDesktopEvent, desktopEventStreamDegraded} = await import('./desktopEventStream.ts');
function fireOnline() {
  fakeWindow.dispatchEvent(new Event('online'));
}
function fireVisible() {
  fakeDocument.visibilityState = 'visible';
  fakeWindow.dispatchEvent(new Event('visibilitychange'));
}
function latest() {
  return FakeEventSource.instances.at(-1);
}
function scenario(body) {
  FakeEventSource.instances = [];
  const clock = installFakeClock();
  const off = subscribeDesktopEvent('chat-message', () => {});
  try {
    body(clock);
  } finally {
    off();
    clock.restore();
  }
}
function openHealthy(clock) {
  const source = latest();
  source.simulateOpen();
  source.simulateEvent('ready', '{"ok":true}');
  clock.advance(25000);
  source.simulateEvent('heartbeat', '{"at":"t"}');
  return source;
}
test('半开:连上后静默 >40s(无数据、无 error)watchdog 必须主动重建', () => {
  scenario((clock) => {
    const first = openHealthy(clock);
    assert.equal(FakeEventSource.instances.length, 1);
    clock.advance(45000);
    assert.equal(first.closed, true, '半开的旧连接必须被 close(),否则一直挂着');
    assert.equal(FakeEventSource.instances.length, 2, 'watchdog 超时后应立即重建一条新连接');
  });
});
test('健康:每 25s 一次 heartbeat 时 watchdog 永不误杀', () => {
  scenario((clock) => {
    const source = openHealthy(clock);
    for (let i = 0; i < 10; i += 1) {
      clock.advance(25000);
      source.simulateEvent('heartbeat', '{"at":"t"}');
    }
    assert.equal(FakeEventSource.instances.length, 1, '有心跳的健康连接不该被重建');
    assert.equal(source.closed, false);
  });
});
test('唤醒:回到前台时最后事件已超过 40s → 立即重建(不等 watchdog)', () => {
  scenario((clock) => {
    const first = openHealthy(clock);
    const realNow = Date.now();
    Date.now = () => realNow + 10 * 60000;
    fireVisible();
    assert.equal(first.closed, true, '唤醒回前台时旧连接已久无事件,必须掐掉');
    assert.equal(FakeEventSource.instances.length, 2, '必须立即重建,而不是 if (stream) return');
  });
});
test('前台切换:最后事件 <40s 的健康连接,visibilitychange 不打扰', () => {
  scenario((clock) => {
    const first = openHealthy(clock);
    clock.advance(5000);
    fireVisible();
    assert.equal(first.closed, false);
    assert.equal(FakeEventSource.instances.length, 1);
  });
});
test('网络切换:online 事件一律重建(旧 TCP 绑在旧网卡/旧 VPN 隧道上)', () => {
  scenario((clock) => {
    const first = openHealthy(clock);
    clock.advance(1000);
    fireOnline();
    assert.equal(first.closed, true);
    assert.equal(FakeEventSource.instances.length, 2);
  });
});
test('重建时带上最后一个事件 id,服务端可补发断档期间的事件', () => {
  scenario((clock) => {
    const first = openHealthy(clock);
    first.simulateEvent('chat-message', '{}', '77');
    clock.advance(45000);
    assert.equal(latest().url, '/api/desktop/events?last_event_id=77');
  });
});
test('旧版后端(从不发 heartbeat):watchdog 不主动掐安静连接,只靠前台/online 判断', async () => {
  const legacy = await import('./desktopEventStream.ts?legacy-backend');
  FakeEventSource.instances = [];
  const clock = installFakeClock();
  const off = legacy.subscribeDesktopEvent('chat-message', () => {});
  try {
    const source = latest();
    source.simulateOpen();
    source.simulateEvent('ready', '{"ok":true}');
    clock.advance(5 * 60000);
    assert.equal(FakeEventSource.instances.length, 1, '后端不发 heartbeat 时不能每 40s 白白重连');
    assert.equal(source.closed, false);
    fireVisible();
    assert.equal(FakeEventSource.instances.length, 2);
  } finally {
    off();
    clock.restore();
  }
});
test('连上却一个字节都收不到(代理缓冲/假 200):按失败退避,不得 40s 一次死循环', () => {
  scenario((clock) => {
    let handled = 0;
    const openNew = () => {
      while (handled < FakeEventSource.instances.length)
        FakeEventSource.instances[handled++].simulateOpen();
    };
    openHealthy(clock);
    handled = 1;
    clock.advance(45000);
    for (let t = 0; t < 10 * 60000; t += 1000) {
      openNew();
      clock.advance(1000);
    }
    const attempts = FakeEventSource.instances.length;
    assert.ok(attempts <= 12, `10 分钟内重连 ${attempts} 次:静默连接应计入失败并退避`);
    const last = latest();
    last.simulateError();
    assert.equal(
      desktopEventStreamDegraded(),
      true,
      '反复拿不到数据,再失败一次就应处于降级(兜底轮询)',
    );
  });
});
test('退订后 watchdog 不残留', () => {
  FakeEventSource.instances = [];
  const clock = installFakeClock();
  try {
    const off = subscribeDesktopEvent('chat-message', () => {});
    openHealthy(clock);
    off();
    assert.equal(clock.pendingCount(), 0, '退订后不能留任何定时器');
    clock.advance(5 * 60000);
    assert.equal(FakeEventSource.instances.length, 1);
  } finally {
    clock.restore();
  }
});
