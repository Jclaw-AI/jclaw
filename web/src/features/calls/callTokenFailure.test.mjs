import assert from 'node:assert/strict';
import test from 'node:test';
import {
  CALL_TOKEN_RETRY_DELAYS_MS,
  classifyCallTokenFailure,
  shouldEndSessionOnTokenFailure,
} from './callTokenFailure.ts';
test('call 服务挂了/网关不通(5xx/超时/网络错误)→ 网络异常,可自动重试', () => {
  for (const status of [0, 500, 502, 503, 504]) {
    const f = classifyCallTokenFailure(null, status, true);
    assert.equal(f?.kind, 'network', `status=${status}`);
    assert.equal(f?.autoRetry, true, `status=${status} 应自动重试`);
    assert.equal(f?.terminal, false, `status=${status} 不是终态`);
  }
});
test('临时故障 200 + {error, retryable:true} → 同网络异常处理,可自动重试', () => {
  const f = classifyCallTokenFailure({error: 'livekit unavailable', retryable: true}, 200, false);
  assert.equal(f?.kind, 'retryable');
  assert.equal(f?.autoRetry, true);
  assert.equal(f?.terminal, false);
  assert.equal(f?.serverMessage, 'livekit unavailable');
});
test('业务性拒绝 200 + {error} 无 retryable → 按 error 文案展示,★不要自动重试', () => {
  for (const msg of ['no session', '仅任务模式', 'channel 无效']) {
    const f = classifyCallTokenFailure({error: msg}, 200, false);
    assert.equal(f?.kind, 'business', msg);
    assert.equal(f?.autoRetry, false, `${msg} 不该自动重试`);
    assert.equal(f?.serverMessage, msg);
  }
});
test('忙线 200 + {ok:false, busy:true} → 终态,不重试', () => {
  const f = classifyCallTokenFailure({ok: false, busy: true}, 200, false);
  assert.equal(f?.kind, 'busy');
  assert.equal(f?.autoRetry, false);
  assert.equal(f?.terminal, true);
});
test('忙线即使以非 2xx 抛出也要判成忙线,不能落进网络异常', () => {
  const f = classifyCallTokenFailure({busy: true}, 503, true);
  assert.equal(f?.kind, 'busy', '忙线是业务终态,不该被 5xx 掩盖成「网络异常」而自动重试');
  assert.equal(f?.autoRetry, false);
});
test('4xx 抛错 → 业务拒绝,重试没意义', () => {
  const f = classifyCallTokenFailure({error: 'no session'}, 404, true);
  assert.equal(f?.kind, 'business');
  assert.equal(f?.autoRetry, false);
});
test('拿到 token(无任何失败信号)→ null,继续接入', () => {
  assert.equal(classifyCallTokenFailure({token: 'tk', signal_url: 'wss://x'}, 200, false), null);
  assert.equal(classifyCallTokenFailure({ok: true}, 200, false), null);
});
test('200 且 ok:false 但没给 error → 当业务拒绝,不静默失败', () => {
  const f = classifyCallTokenFailure({ok: false}, 200, false);
  assert.equal(f?.kind, 'business');
});
test('★铁律 2:token 失败绝不能结束会话(后端已不再误杀,通话仍在振铃)', () => {
  assert.equal(shouldEndSessionOnTokenFailure(), false);
});
test('自动重试 1~2 次,间隔 1s/3s(契约值)', () => {
  assert.deepEqual(CALL_TOKEN_RETRY_DELAYS_MS, [1000, 3000]);
});
import fs from 'node:fs';
import path from 'node:path';
const shellSrc = fs.readFileSync(
  path.join(import.meta.dirname, '..', '..', 'shell', 'DesktopShell.tsx'),
  'utf8',
);
const acceptFn = shellSrc.slice(
  shellSrc.indexOf('async function acceptIncoming'),
  shellSrc.indexOf('// 点「发起聊天」'),
);
test('★acceptIncoming 里不得出现 endCall —— token 失败不能结束会话', () => {
  assert.ok(acceptFn.length > 200, '没截到 acceptIncoming,断言会失效');
  assert.doesNotMatch(
    acceptFn,
    /endCallReliably|endCall\(/,
    '接听失败绝不能结束会话:后端已不再误杀,通话仍在振铃,重试即可接上;放弃时只上报 dismiss',
  );
  assert.doesNotMatch(acceptFn, /answer-connect-failed/, '这个 reason 正是当初误杀会话的标记');
});
test('★acceptIncoming 走分类器并按契约重试', () => {
  assert.match(acceptFn, /classifyCallTokenFailure/, '必须按判定表分类,不能一律当失败');
  assert.match(acceptFn, /CALL_TOKEN_RETRY_DELAYS_MS/, '可重试的失败要自动重试 1~2 次');
});
