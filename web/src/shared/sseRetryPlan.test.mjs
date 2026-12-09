import assert from 'node:assert/strict';
import test from 'node:test';
import {SSE_DEGRADE_AFTER_FAILURES, SSE_FALLBACK_POLL_MS, sseRetryPlan} from './sseRetryPlan.ts';
const mid = () => 0.5;
test('退避随连续失败次数递增,不是固定间隔', () => {
  const delays = [1, 2, 3, 4, 5, 6].map((n) => sseRetryPlan(n, mid).delayMs);
  for (let i = 1; i < delays.length; i++) {
    assert.ok(delays[i] > delays[i - 1], `第 ${i + 1} 次退避应大于上一次: ${delays}`);
  }
  assert.equal(delays[0], 1000);
  assert.ok(delays[delays.length - 1] >= 30000, '长故障时应拉到几十秒级');
});
test('退避有上限,长故障不会无限增长到永不重连', () => {
  const far = sseRetryPlan(99, mid).delayMs;
  assert.equal(far, 60000);
});
test('抖动在 ±30% 内,且同一次数不同随机值会分散(避免同步脉冲)', () => {
  const low = sseRetryPlan(3, () => 0).delayMs;
  const high = sseRetryPlan(3, () => 1).delayMs;
  const base = 4000;
  assert.equal(low, Math.round(base * 0.7));
  assert.equal(high, Math.round(base * 1.3));
  assert.ok(high > low, '不同随机值必须给出不同延迟,否则所有标签页仍会同时重连');
});
test('连续失败到阈值才降级,之前不降级', () => {
  for (let n = 1; n < SSE_DEGRADE_AFTER_FAILURES; n++) {
    assert.equal(sseRetryPlan(n, mid).degraded, false, `第 ${n} 次不该降级(可能只是瞬断)`);
  }
  assert.equal(sseRetryPlan(SSE_DEGRADE_AFTER_FAILURES, mid).degraded, true);
  assert.equal(
    sseRetryPlan(SSE_DEGRADE_AFTER_FAILURES + 3, mid).degraded,
    true,
    '降级后保持降级,直到重连成功由调用方清零',
  );
});
test('降级阈值与轮询间隔符合契约(5~10 次 / 10~15s)', () => {
  assert.ok(SSE_DEGRADE_AFTER_FAILURES >= 5 && SSE_DEGRADE_AFTER_FAILURES <= 10);
  assert.ok(SSE_FALLBACK_POLL_MS >= 10000 && SSE_FALLBACK_POLL_MS <= 15000);
});
test('延迟有下限,不会因抖动退化成忙循环', () => {
  assert.ok(sseRetryPlan(1, () => 0).delayMs >= 250);
});
