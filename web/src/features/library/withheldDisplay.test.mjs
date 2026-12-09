import test from 'node:test';
import assert from 'node:assert/strict';
import {parseWithheld, canShowWithheld, withheldForType, withheldTotal} from './withheldDisplay.ts';
test('老服务端没有字段 → null；新服务端有字段但为 0 → {count:0}。两者必须不同', () => {
  assert.equal(parseWithheld({count: 5, resources: []}), null);
  const zero = parseWithheld({count: 5, resources: [], withheld_count: 0, withheld_by_type: {}});
  assert.deepEqual(zero, {count: 0, byType: {}});
  assert.notEqual(parseWithheld({count: 5}), zero);
  assert.equal(withheldTotal(null), 0);
  assert.equal(withheldTotal(zero), 0);
});
test('正常返回逐字解析', () => {
  const w = parseWithheld({withheld_count: 23, withheld_by_type: {article: 13, file: 10}});
  assert.deepEqual(w, {count: 23, byType: {article: 13, file: 10}});
  assert.equal(withheldTotal(w), 23);
  assert.equal(withheldForType(w, 'article'), 13);
  assert.equal(withheldForType(w, 'file'), 10);
});
test('缺键 = 0（后端约定值为 0 的类型不出键），绝不能漏出 undefined', () => {
  const w = parseWithheld({withheld_count: 13, withheld_by_type: {article: 13}});
  assert.equal(withheldForType(w, 'file'), 0);
  assert.equal(withheldForType(w, 'table'), 0);
  assert.equal(withheldForType(w, 'credential'), 0);
  assert.equal(withheldForType(w, 'article'), 13);
  assert.equal(withheldForType(null, 'article'), 0);
});
test('脏数据不炸，也不把垃圾显示出去', () => {
  for (const bad of [
    null,
    undefined,
    'str',
    42,
    [],
    {withheld_count: 'x'},
    {withheld_count: NaN},
  ]) {
    assert.equal(parseWithheld(bad), null, `应判为「没有字段」: ${JSON.stringify(bad)}`);
  }
  assert.deepEqual(parseWithheld({withheld_count: -5}), {count: 0, byType: {}});
  const w = parseWithheld({
    withheld_count: 3,
    withheld_by_type: {article: 3, file: 0, table: -1, credential: 'x', other: null},
  });
  assert.deepEqual(w.byType, {article: 3}, '0 / 负数 / 非数字都不该进 byType');
  assert.deepEqual(parseWithheld({withheld_count: 1, withheld_by_type: [1, 2]}).byType, {});
});
test('在文件夹里浏览时不许标被挡数；搜索态可以', () => {
  assert.equal(canShowWithheld({searching: true, folderId: ''}), true);
  assert.equal(canShowWithheld({searching: true, folderId: 'f1'}), true, '搜索态会绕过文件夹过滤');
  assert.equal(canShowWithheld({searching: false, folderId: 'f1'}), false);
  assert.equal(canShowWithheld({searching: false, folderId: ''}), true);
});
