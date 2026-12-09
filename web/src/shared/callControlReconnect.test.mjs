import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
import {
  callControlReconnectDelayMs,
  shouldScheduleCallControlReconnect,
} from './callControlReconnect.ts';
test('当前连接断开（error/load/心跳 abort）且未退订、未排重连 → 排重连', () => {
  assert.equal(
    shouldScheduleCallControlReconnect({
      closed: false,
      reconnectPending: false,
      fromCurrentRequest: true,
    }),
    true,
  );
});
test('退订后自己 abort 触发的 onabort 不得重连', () => {
  assert.equal(
    shouldScheduleCallControlReconnect({
      closed: true,
      reconnectPending: false,
      fromCurrentRequest: true,
    }),
    false,
  );
});
test('已排过重连（abort 后 onabort 与看门狗都来）不重复排', () => {
  assert.equal(
    shouldScheduleCallControlReconnect({
      closed: false,
      reconnectPending: true,
      fromCurrentRequest: true,
    }),
    false,
  );
});
test('被替换掉的旧连接晚到的回调不触发重连', () => {
  assert.equal(
    shouldScheduleCallControlReconnect({
      closed: false,
      reconnectPending: false,
      fromCurrentRequest: false,
    }),
    false,
  );
});
test('退避：1s 起翻倍，封顶 30s', () => {
  assert.deepEqual(
    [0, 1, 2, 3, 4, 5, 9].map(callControlReconnectDelayMs),
    [1000, 2000, 4000, 8000, 16000, 30000, 30000],
  );
});
test('★subscribeCallControlEvents：onabort 挂上重连，看门狗 abort 后也主动排重连', () => {
  const src = readFileSync(new URL('./api/endpoints.ts', import.meta.url), 'utf8');
  const start = src.indexOf('export function subscribeCallControlEvents(');
  assert.ok(start > 0);
  const body = src.slice(start, src.indexOf('\n}\n', start));
  assert.match(body, /\.onabort\s*=\s*\(\)\s*=>\s*scheduleReconnect\(/, 'abort 没接重连');
  const heartbeat = body.slice(
    body.indexOf('function armHeartbeat'),
    body.indexOf('function parseBlock'),
  );
  assert.match(heartbeat, /abort\(\)/);
  assert.match(heartbeat, /scheduleReconnect\(/, '心跳超时 abort 后没有排重连');
  assert.match(
    body,
    /shouldScheduleCallControlReconnect\(/,
    '重连判定要走纯函数（防重复/防退订后重连）',
  );
});
