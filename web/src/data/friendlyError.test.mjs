import assert from 'node:assert/strict';
import test from 'node:test';
import {friendlyError, isInternalErrorText, safeErrorText} from './friendlyError.ts';
const RETRY = '__retry__';
const t = (key) => (key === 'common.loadFailedRetry' ? RETRY : key);
test('事故原文不再上屏', () => {
  const raw = 'ERROR: column lt.name_zh_tw does not exist (SQLSTATE 42703)';
  assert.equal(isInternalErrorText(raw), true);
  assert.equal(safeErrorText(raw, t), RETRY);
  assert.equal(friendlyError(new Error(raw), t), RETRY);
});
test('内部指纹一律换成可重试文案', () => {
  for (const raw of [
    'pq: duplicate key value violates unique constraint "user_roles_pkey"',
    'sql: no rows in result set',
    'runtime error: invalid memory address or nil pointer dereference',
    'panic: interface conversion',
    'goroutine 42 [running]:',
    'dial tcp 192.0.2.3:5432: connect: connection refused',
    'context deadline exceeded',
    'unexpected EOF',
    '<!DOCTYPE html><html><head><title>502 Bad Gateway</title>',
    'JClaw API 500',
    'JClaw API 502',
    '[object Object]',
    'Logout failed (500)',
    'QR 500',
    'Network Error',
    'timeout of 10000ms exceeded',
    'Request failed with status code 502',
    'Failed to fetch',
    "TypeError: Cannot read properties of undefined (reading 'id')",
    'websocket URL missing',
    'multipart initiate response is incomplete',
    'token unavailable',
  ]) {
    assert.equal(safeErrorText(raw, t), RETRY, `应被拦下: ${raw}`);
  }
});
test('后端写给人看的中文提示原样显示', () => {
  for (const raw of [
    '未配置社长审批人，请先为社长账号设置 boss/ceo 角色',
    '请填写事由（至少 2 个字）',
    '不能申请过去的日期',
    '解析审批人需要数据库',
  ]) {
    assert.equal(safeErrorText(raw, t), raw, `不该被拦下: ${raw}`);
  }
});
test('不含 CJK 的错误串一律视为机器文案', () => {
  assert.equal(isInternalErrorText('some unexpected upstream state'), true);
  assert.equal(isInternalErrorText('未知错误'), false);
});
test('空错误与超长错误都走兜底', () => {
  assert.equal(safeErrorText('', t), RETRY);
  assert.equal(safeErrorText('   ', t), RETRY);
  assert.equal(friendlyError(null, t), RETRY);
  assert.equal(friendlyError(undefined, t), RETRY);
  assert.equal(safeErrorText('审批失败：'.repeat(40), t), RETRY);
});
test('friendlyError 吃得下 Error / 字符串 / react-query 的 error', () => {
  assert.equal(friendlyError(new Error('请填写事由'), t), '请填写事由');
  assert.equal(friendlyError('请填写事由', t), '请填写事由');
  assert.equal(friendlyError({message: '请填写事由'}, t), '请填写事由');
});
