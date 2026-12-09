import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {
  classifySessionProbe,
  createReloginGuard,
  createSessionRecheckGate,
} from './sessionRecheck.ts';
function fakeSessionEndpoint(respond) {
  const calls = {count: 0};
  const probe = async () => {
    calls.count += 1;
    const r = await respond(calls.count);
    if (r === 'network') return classifySessionProbe(null, null);
    return classifySessionProbe(r.status, r.payload ?? null);
  };
  return {probe, calls};
}
function harness(respond, opts = {}) {
  const endpoint = fakeSessionEndpoint(respond);
  const gate = createSessionRecheckGate({probe: endpoint.probe, ...opts});
  const logouts = [];
  const on401 = createReloginGuard({
    gate,
    onConfirmedInvalid: (input) => logouts.push(input),
    now: opts.now,
  });
  return {gate, on401, logouts, calls: endpoint.calls};
}
test('401 + /api/session 仍有效 → 不登出', async () => {
  const h = harness(() => ({status: 200, payload: {authenticated: true, user: {username: 'a'}}}));
  const result = await h.on401({status: 401, message: 'x'});
  assert.equal(result, 'valid');
  assert.equal(h.logouts.length, 0);
  assert.equal(h.calls.count, 1);
});
test('401 + /api/session 也 401 → 登出', async () => {
  const h = harness(() => ({status: 401, payload: {error: 'unauthorized'}}));
  const result = await h.on401({status: 401, message: 'expired'});
  assert.equal(result, 'invalid');
  assert.deepEqual(h.logouts, [{status: 401, message: 'expired'}]);
});
test('/api/session 明确回无会话(authenticated:false)→ 登出', async () => {
  const h = harness(() => ({status: 200, payload: {authenticated: false}}));
  await h.on401({status: 200, message: 'need relogin'});
  assert.equal(h.logouts.length, 1);
});
test('网络错误 / 5xx / 非 JSON 都不算失效,不登出', async () => {
  for (const r of [
    'network',
    {status: 502, payload: 'Bad Gateway'},
    {status: 503},
    {status: 200, payload: '<html>'},
  ]) {
    const h = harness(() => r);
    const result = await h.on401({status: 401, message: 'x'});
    assert.equal(result, 'unknown', JSON.stringify(r));
    assert.equal(h.logouts.length, 0, JSON.stringify(r));
  }
  const throwing = createSessionRecheckGate({
    probe: async () => {
      throw new Error('boom');
    },
  });
  assert.equal(await throwing.check(), 'unknown');
});
test('并发 5 个 401 只请求一次 /api/session', async () => {
  let release;
  const gateOpen = new Promise((resolve) => {
    release = resolve;
  });
  const h = harness(async () => {
    await gateOpen;
    return {status: 200, payload: {authenticated: true}};
  });
  const all = Promise.all([1, 2, 3, 4, 5].map((i) => h.on401({status: 401, message: String(i)})));
  release();
  const results = await all;
  assert.deepEqual(results, ['valid', 'valid', 'valid', 'valid', 'valid']);
  assert.equal(h.calls.count, 1);
  assert.equal(h.logouts.length, 0);
});
test('并发 5 个 401 且会话真失效:只请求一次,每个都拿到 invalid', async () => {
  const h = harness(() => ({status: 401}));
  await Promise.all([1, 2, 3, 4, 5].map((i) => h.on401({status: 401, message: String(i)})));
  assert.equal(h.calls.count, 1);
  assert.equal(h.logouts.length, 5);
});
test('30 秒内复用「仍有效」结论,过期后重新复核', async () => {
  let clock = 1000;
  const h = harness(() => ({status: 200, payload: {authenticated: true}}), {
    now: () => clock,
    validTtlMs: 30000,
  });
  await h.on401({});
  clock += 29000;
  await h.on401({});
  assert.equal(h.calls.count, 1);
  clock += 2000;
  await h.on401({});
  assert.equal(h.calls.count, 2);
});
test('「不确定」不缓存:下一次 401 会重新复核', async () => {
  const h = harness((n) => (n === 1 ? {status: 502} : {status: 401}));
  await h.on401({});
  assert.equal(h.logouts.length, 0);
  await h.on401({});
  assert.equal(h.calls.count, 2);
  assert.equal(h.logouts.length, 1);
});
test('reset 后不再复用旧的「有效」结论', async () => {
  const h = harness(() => ({status: 200, payload: {authenticated: true}}));
  await h.on401({});
  h.gate.reset();
  await h.on401({});
  assert.equal(h.calls.count, 2);
});
test('AuthProvider 的 401 处理器先复核,确认失效才写登出标记', () => {
  const provider = fs.readFileSync(new URL('./AuthProvider.tsx', import.meta.url), 'utf8');
  const start = provider.indexOf('setApiReloginHandler(({message})');
  assert.ok(start > 0, '必须注册 401 处理器');
  const handlerBlock = provider.slice(
    provider.lastIndexOf('useEffect(() => {', start),
    provider.indexOf('return () => setApiReloginHandler(null)', start),
  );
  assert.match(handlerBlock, /createReloginGuard/);
  assert.match(handlerBlock, /onConfirmedInvalid/);
  const direct = handlerBlock.slice(handlerBlock.indexOf('setApiReloginHandler('));
  assert.doesNotMatch(direct, /markExplicitLogout\(\)/);
  assert.match(handlerBlock, /epoch !== authEpochRef\.current/);
  const auth = fs.readFileSync(new URL('../../shared/api/auth.ts', import.meta.url), 'utf8');
  const probe = auth.slice(auth.indexOf('export async function probeSessionStatus('));
  assert.match(probe, /apiUrl\('\/api\/session'\)/);
  assert.match(probe, /classifySessionProbe\(response\.status, payload\)/);
});
function pollingHarness() {
  const clock = {t: 1000000};
  const h = harness(() => ({status: 200, payload: {authenticated: true}}), {now: () => clock.t});
  const pollFor = async (ms, every = 30000) => {
    for (let elapsed = 0; elapsed < ms; elapsed += every) {
      await h.on401({status: 401, message: 'chat 401'});
      clock.t += every;
    }
  };
  return {h, clock, pollFor};
}
test('持续 401 + session 有效:7 分钟内不登出', async () => {
  const {h, clock} = pollingHarness();
  const start = clock.t;
  while (clock.t - start <= 7 * 60000) {
    await h.on401({status: 401, message: 'x'});
    clock.t += 30000;
  }
  assert.equal(h.logouts.length, 0);
});
test('持续 401 + session 有效:满 8 分钟登出(含 30 秒复用的那些次)', async () => {
  const {h, clock} = pollingHarness();
  const start = clock.t;
  while (h.logouts.length === 0 && clock.t - start <= 9 * 60000) {
    await h.on401({status: 401, message: 'x'});
    clock.t += 30000;
  }
  assert.equal(h.logouts.length, 1);
  assert.equal(clock.t - 30000 - start, 8 * 60000);
  assert.ok(h.calls.count <= 17, `复核次数 ${h.calls.count}`);
});
test('断档超过 2 分钟重新计时', async () => {
  const {h, clock, pollFor} = pollingHarness();
  await pollFor(5 * 60000);
  clock.t += 2 * 60000 + 1;
  await pollFor(5 * 60000);
  assert.equal(h.logouts.length, 0);
  await pollFor(3 * 60000 + 30000);
  assert.equal(h.logouts.length, 1);
});
test('间隔不超过 2 分钟不算断档', async () => {
  const {h, clock} = pollingHarness();
  const start = clock.t;
  while (clock.t - start <= 8 * 60000) {
    await h.on401({});
    clock.t += 2 * 60000;
  }
  assert.equal(h.logouts.length, 1);
});
test('reset(登录/登出)清空持续 401 计时', async () => {
  const {h, clock, pollFor} = pollingHarness();
  await pollFor(7 * 60000);
  h.gate.reset();
  await pollFor(7 * 60000);
  assert.equal(h.logouts.length, 0);
});
