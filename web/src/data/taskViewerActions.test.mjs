import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {readViewerActions, taskButtonPerms} from './taskViewerActions.ts';
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const read = async (rel) => strip(await readFile(new URL(`../${rel}`, import.meta.url), 'utf8'));
const ALL = [
  'edit',
  'delete',
  'hard_delete',
  'complete',
  'start',
  'progress',
  'attach',
  'request_cancel',
  'rate',
  'manage',
];
const flags = (on, extra = {}) => ({...Object.fromEntries(ALL.map((k) => [k, on])), ...extra});
const SERVER = {
  aki: flags(true, {rate: false}),
  tanaka: flags(true, {rate: false}),
  lena: flags(true, {rate: false}),
  dora: flags(true, {hard_delete: false, manage: false, rate: false}),
  carol: flags(false, {edit: true, delete: true, attach: true, request_cancel: true}),
  eve: flags(false),
  kimura: flags(false),
};
const ROLE = {
  aki: 'boss',
  tanaka: 'manager',
  eve: 'manager',
  lena: 'staff',
  dora: 'staff',
  carol: 'staff',
  kimura: 'staff',
};
const viewer = (user) => ({
  me: user,
  isBoss: ROLE[user] === 'boss',
  isAdmin: false,
  isManager: ROLE[user] === 'boss' || ROLE[user] === 'manager',
});
const task = (va) => ({
  id: 't1',
  status: 'open',
  created_by: 'Carol',
  assignees: ['dora'],
  ...(va ? {viewer_actions: va} : {}),
});
test('有 viewer_actions:各角色看到的编辑 / 删除 / 管理按钮与后端闸门一致', () => {
  const want = {
    aki: {edit: true, delete: true, manage: true, complete: false},
    tanaka: {edit: true, delete: true, manage: true, complete: false},
    lena: {edit: true, delete: true, manage: true, complete: false},
    dora: {edit: true, delete: true, manage: false, complete: true},
    carol: {edit: true, delete: true, manage: false, complete: false},
    eve: {edit: false, delete: false, manage: false, complete: false},
    kimura: {edit: false, delete: false, manage: false, complete: false},
  };
  for (const [user, w] of Object.entries(want)) {
    const p = taskButtonPerms(task(SERVER[user]), viewer(user));
    assert.equal(p.fromServer, true, user);
    for (const k of Object.keys(w)) assert.equal(p[k], w[k], `${user}.${k}`);
    assert.equal(p.stopRecurring, user === 'carol', `${user}.stopRecurring 只给创建人`);
  }
});
test('评分:后端 rate 已含「仅已完成」,前端照搬', () => {
  assert.equal(taskButtonPerms(task({...SERVER.carol, rate: true}), viewer('carol')).rate, true);
  assert.equal(taskButtonPerms(task(SERVER.eve), viewer('eve')).rate, false);
});
test('旧后端(没有 viewer_actions):原样退回老判断,不改口径', () => {
  const old = (user) => taskButtonPerms(task(null), viewer(user));
  assert.equal(old('eve').fromServer, false);
  assert.equal(old('eve').edit, true, '老判断把部长都当管理员——这正是新字段要纠正的');
  assert.equal(old('eve').delete, true);
  assert.equal(old('kimura').edit, false);
  assert.equal(old('dora').edit, true);
  assert.equal(old('carol').delete, true);
  assert.equal(old('lena').edit, false, '老判断不认直属上级');
  assert.equal(old('carol').rate, true);
  assert.equal(old('tanaka').rate, false);
  assert.equal(old('aki').manage, true);
});
test('字段形状不对就当没有;缺的键按 false', () => {
  assert.equal(readViewerActions(null), null);
  assert.equal(readViewerActions({}), null);
  assert.equal(readViewerActions({edit: 'yes'}), null);
  assert.deepEqual(readViewerActions({edit: true}).delete, false);
});
