import assert from 'node:assert/strict';
import test from 'node:test';
import {splitApiError} from './apiErrorShape.ts';
test('新式：error 是机器码、message 才是人话', () => {
  const r = splitApiError({
    error: 'cross_company_forbidden',
    message: '对方不在本公司，无法继续发送。',
  });
  assert.equal(r.code, 'cross_company_forbidden');
  assert.equal(r.message, '对方不在本公司，无法继续发送。');
  assert.notEqual(r.message, 'cross_company_forbidden');
});
test('老式：error 本身就是中文，不许被当成机器码', () => {
  const r = splitApiError({error: '打卡时间还没到'});
  assert.equal(r.code, '', '中文句子被误判成机器码了');
  assert.equal(r.message, '打卡时间还没到');
});
test('老式英文句子也不该被误判（有空格/大写就不是蛇形码）', () => {
  for (const text of ['Not allowed', 'request failed', 'Forbidden']) {
    const r = splitApiError({error: text});
    assert.equal(r.code, '', `「${text}」被误判成机器码`);
    assert.equal(r.message, text);
  }
});
test('机器码但后端忘了给 message → 退回代码本身，不返回空白', () => {
  const r = splitApiError({error: 'cross_company_forbidden'});
  assert.equal(r.code, 'cross_company_forbidden');
  assert.equal(r.message, 'cross_company_forbidden', '空白提示比难看的提示更坏');
});
test('只有 message 没有 error；以及各种空值不炸', () => {
  assert.deepEqual(splitApiError({message: '稍后再试'}), {code: '', message: '稍后再试'});
  assert.deepEqual(splitApiError({}), {code: '', message: ''});
  assert.deepEqual(splitApiError(null), {code: '', message: ''});
  assert.deepEqual(splitApiError(undefined), {code: '', message: ''});
  assert.deepEqual(splitApiError('plain string body'), {code: '', message: ''});
  assert.deepEqual(splitApiError({error: 42, message: ['x']}), {code: '', message: ''});
});
