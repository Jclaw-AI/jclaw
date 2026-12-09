import assert from 'node:assert/strict';
import test from 'node:test';
import {normalizeLooseTables, resourceIdFromLink} from './resourceLinks.ts';
const ORIGIN = 'https://jclaw.example.com';
test('resource deep links are recognised only on JClaw hosts with safe ids', () => {
  assert.equal(
    resourceIdFromLink(
      'https://jclaw.example.com/app/?open_resource=res-20260702-022730-459675967',
      ORIGIN,
    ),
    'res-20260702-022730-459675967',
  );
  assert.equal(
    resourceIdFromLink(
      'https://jclaw.example.com/workbench-next/?tab=x&open_resource=res-1',
      ORIGIN,
    ),
    'res-1',
  );
  assert.equal(
    resourceIdFromLink('https://evil.example.com/app/?open_resource=res-1', ORIGIN),
    '',
  );
  assert.equal(
    resourceIdFromLink('https://jclaw.example.com/app/?open_resource=..%2Fx', ORIGIN),
    '',
  );
  assert.equal(resourceIdFromLink('https://jclaw.example.com/api/files/x', ORIGIN), '');
});
test('pipe rows without a separator line get one; real tables and prose are untouched', () => {
  const loose =
    '资产如下：\n\n名称 | 金额 | 状态\nJclaw 服务器 | 350 | 待确认\nexample-app | 100 | 待确认\n\n小结';
  assert.equal(
    normalizeLooseTables(loose),
    '资产如下：\n\n名称 | 金额 | 状态\n--- | --- | ---\nJclaw 服务器 | 350 | 待确认\nexample-app | 100 | 待确认\n\n小结',
  );
  const gfm = '| a | b |\n|---|---|\n| 1 | 2 |';
  assert.equal(normalizeLooseTables(gfm), gfm);
  assert.equal(normalizeLooseTables('A | B 两个方案都可以'), 'A | B 两个方案都可以');
  assert.equal(normalizeLooseTables('- a | b\n- c | d'), '- a | b\n- c | d');
});
