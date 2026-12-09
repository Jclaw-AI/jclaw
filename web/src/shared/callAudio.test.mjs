import assert from 'node:assert/strict';
import test from 'node:test';
function fakeWindow() {
  const listeners = new Map();
  const log = [];
  class FakeCtx {
    constructor() {
      this.state = 'suspended';
      this.sampleRate = 48000;
      this.destination = {};
      log.push('new');
    }
    resume() {
      log.push('resume');
      this.state = 'running';
      return Promise.resolve();
    }
    createBuffer(ch, len) {
      log.push(`buffer:${ch}x${len}`);
      return {};
    }
    createBufferSource() {
      return {
        connect() {},
        start() {
          log.push('start');
        },
      };
    }
  }
  return {
    log,
    listeners,
    AudioContext: FakeCtx,
    addEventListener(name, fn) {
      listeners.set(name, fn);
    },
    removeEventListener(name, fn) {
      if (listeners.get(name) === fn) listeners.delete(name);
    },
  };
}
test('★首个手势里创建并 resume 共享 context、播 1 样本静音，监听随即卸载；重复安装只装一次', async () => {
  const w = fakeWindow();
  globalThis.window = w;
  const {installAudioUnlockOnFirstGesture} = await import('./callAudio.ts');
  const uninstall = installAudioUnlockOnFirstGesture();
  assert.deepEqual([...w.listeners.keys()].sort(), ['keydown', 'pointerdown', 'touchend']);
  installAudioUnlockOnFirstGesture();
  assert.equal(w.log.length, 0, '装监听时不应创建 context（不在手势里）');
  w.listeners.get('pointerdown')();
  assert.deepEqual(w.log, ['new', 'resume', 'buffer:1x1', 'start']);
  assert.equal(w.listeners.size, 0, '解锁后监听要卸载');
  uninstall();
  delete globalThis.window;
});
