import assert from 'node:assert/strict';
import test from 'node:test';
import {
  companyScopeOf,
  shouldResetPeopleCaches,
  serializeScope,
  parseScope,
  PEOPLE_CACHE_QUERY_HEADS,
  PEOPLE_CACHE_LOCAL_KEYS,
} from './companyScope.ts';
test('同一个人换了公司 → 必须清（这条就是本任务的全部意义）', () => {
  const prev = {username: 'aki', companyId: 'hq'};
  assert.equal(shouldResetPeopleCaches(prev, {username: 'aki', companyId: 'sub-x'}), true);
});
test('换人 → 清；完全相同 → 不清（普通刷新不该丢整屏缓存）', () => {
  assert.equal(
    shouldResetPeopleCaches(
      {username: 'aki', companyId: 'hq'},
      {username: 'tanaka', companyId: 'hq'},
    ),
    true,
  );
  assert.equal(
    shouldResetPeopleCaches({username: 'aki', companyId: 'hq'}, {username: 'aki', companyId: 'hq'}),
    false,
  );
});
test('没有上一次记录 → 清。宁可多清一次：这正是上个账号可能留了东西的时刻', () => {
  assert.equal(shouldResetPeopleCaches(null, {username: 'aki', companyId: 'hq'}), true);
  assert.equal(
    shouldResetPeopleCaches({username: '', companyId: ''}, {username: 'aki', companyId: ''}),
    true,
  );
});
test('未登录/登出中（next 无 username）→ 不清，避免与 clearLocalSession 抖动', () => {
  assert.equal(
    shouldResetPeopleCaches({username: 'aki', companyId: 'hq'}, {username: '', companyId: ''}),
    false,
  );
});
test('后端未上线（没有 company 字段）→ companyId 为空串，行为与改动前一致', () => {
  const s = companyScopeOf({username: 'aki'});
  assert.deepEqual(s, {username: 'aki', companyId: ''});
  assert.equal(shouldResetPeopleCaches(s, companyScopeOf({username: 'aki'})), false);
});
test('序列化往返；用户名里有分隔符也不串味', () => {
  for (const s of [
    {username: 'aki', companyId: 'hq'},
    {username: 'a.b-c', companyId: ''},
  ]) {
    assert.deepEqual(parseScope(serializeScope(s)), s);
  }
  assert.equal(parseScope(''), null);
  assert.equal(parseScope(null), null);
  assert.equal(parseScope('\u0000hq'), null, '没有用户名的记录应视作无记录');
});
test('要清的键逐个列出（任务书第 3 条要求），不许用通配符', () => {
  assert.ok(PEOPLE_CACHE_QUERY_HEADS.includes('colleagues'), '漏了 colleagues');
  for (const k of [
    'chat-members',
    'member-names',
    'avatar-versions',
    'chat-channels',
    'chat-msgs',
  ]) {
    assert.ok(PEOPLE_CACHE_QUERY_HEADS.includes(k), '漏了 ' + k);
  }
  assert.ok(
    PEOPLE_CACHE_LOCAL_KEYS.includes('jclaw.chat.recent-searches'),
    '最近搜索里是人名，换公司后仍能从历史里看到旧同事',
  );
  for (const k of [...PEOPLE_CACHE_QUERY_HEADS, ...PEOPLE_CACHE_LOCAL_KEYS]) {
    assert.ok(!k.includes('*'), '不许用通配符：将来有人加了别的 jclaw.* 键会被悄悄多清：' + k);
  }
});
