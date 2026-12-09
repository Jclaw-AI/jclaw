import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {
  repoGroup,
  recentSection,
  cleanTitle,
  candidateDay,
  candidateWhen,
  filterRecent,
  groupRecent,
  pageOf,
  recentEmptyReason,
  hasCJK,
} from './recentCommits.ts';
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const read = async (rel) => strip(await readFile(new URL(`../${rel}`, import.meta.url), 'utf8'));
const it = (kind, repository, title, at, extra = {}) => ({
  c: {kind, repository, title, at, url: 'https://github.com/x', number: 1, ...extra},
  key: `${kind}|${repository}|${title}`,
  already: false,
});
const items = [
  it('pr', 'web-app', 'fix(plan): repair login error', '2026-10-10T14:30:00+09:00'),
  it('pr', 'api-server', 'feat(worker): stage tasks contract', '2026-10-10T20:40:00+09:00'),
  it('pr', 'example-gitops', 'release(dashboard): pin 3f44cbf7', '2026-10-10T21:00:00+09:00'),
  it('deployment', 'web-app', 'production · success', '2026-10-10T21:22:00+09:00'),
  it('commit', 'web-app', 'chore: tidy imports', '2026-10-10T10:00:00+09:00', {
    sha: 'a'.repeat(40),
  }),
  it('pr', 'web-app', '修复任务池排序', '2026-10-09T18:00:00+09:00'),
  it('pr', 'jclaw-mobile-rn', 'fix: crash on login', '2026-10-10T23:59:00+09:00'),
  it('pr', 'jclaw-desktop', 'fix: window size', '2026-10-11T00:01:00+09:00'),
];
test('仓库分组与三个显示区:发布仓库与部署进「发布记录」,源码 commit 进「没有 PR 的提交」', () => {
  assert.deepEqual(
    [
      'web-app',
      'api-server',
      'jclaw-mobile-rn',
      'jclaw-desktop',
      'example-gitops',
      'x',
    ].map(repoGroup),
    ['web', 'backend', 'mobile', 'desktop', 'release', 'other'],
  );
  const g = groupRecent(items);
  assert.equal(g.pr.length, 5);
  assert.deepEqual(
    g.release.map((x) => x.c.kind),
    ['pr', 'deployment'],
  );
  assert.deepEqual(
    g.commit.map((x) => x.c.kind),
    ['commit'],
  );
});
test('标题去 fix/feat/chore 前缀;中文标题不动;原标题保留在数据里', () => {
  assert.equal(cleanTitle('fix(plan): repair login error'), 'repair login error');
  assert.equal(cleanTitle('feat!: big change'), 'big change');
  assert.equal(cleanTitle('chore：整理'), '整理');
  assert.equal(cleanTitle('修复任务池排序'), '修复任务池排序');
  assert.equal(cleanTitle('fix:'), 'fix:', '去掉后是空的就保留原样');
  assert.equal(hasCJK('修复'), true);
  assert.equal(hasCJK('fix login'), false);
});
test('计划当天按东京日期字符串对照,不用浏览器 Date;跨午夜各归各天', () => {
  assert.equal(candidateDay('2026-10-10T23:59:00+09:00'), '2026-10-10');
  assert.equal(candidateDay('2026-10-11T00:01:00+09:00'), '2026-10-11');
  assert.equal(candidateDay('2026-10-10T15:00:00Z'), '', '不是 +09:00 的不猜是哪天');
  assert.equal(candidateWhen('2026-10-10T14:30:00+09:00'), '10/10 14:30');
  const day = filterRecent(items, {day: 'plan', workDate: '2026-10-10', repo: 'all', query: ''});
  assert.ok(day.every((x) => x.c.at.startsWith('2026-10-10')));
  assert.equal(day.length, 6);
  assert.equal(filterRecent(items, {day: 'plan', workDate: '', repo: 'all', query: ''}).length, 0);
  assert.equal(
    filterRecent(items, {day: 'week', workDate: '', repo: 'all', query: ''}).length,
    items.length,
  );
});
test('仓库筛选 + 网页 + 10/10 只出网页的(上轮复测对照形状)', () => {
  const web = groupRecent(
    filterRecent(items, {day: 'plan', workDate: '2026-10-10', repo: 'web', query: ''}),
  );
  assert.deepEqual(
    web.pr.map((x) => x.c.title),
    ['fix(plan): repair login error'],
  );
  assert.equal(web.release.length, 1, '网页仓库的部署仍在发布记录里,可选');
});
test('搜索覆盖原文、去前缀标题、编号和已拿到的译文', () => {
  const f = (q) =>
    filterRecent(items, {
      day: 'week',
      workDate: '',
      repo: 'all',
      query: q,
      translated: {[items[0].key]: '修复登录错误'},
    });
  assert.equal(f('登录错误').length, 1, '命中译文');
  assert.equal(f('LOGIN').length, 2, '原文大小写不敏感');
  assert.equal(f('任务池').length, 1, '中文原标题');
  assert.equal(f('不存在').length, 0);
});
test('每页 5 条;页码越界收回', () => {
  const list = Array.from({length: 12}, (_, i) => i);
  assert.deepEqual(pageOf(list, 0), {items: [0, 1, 2, 3, 4], page: 0, pages: 3});
  assert.deepEqual(pageOf(list, 2).items, [10, 11]);
  assert.equal(pageOf(list, 9).page, 2);
  assert.deepEqual(pageOf([], 0), {items: [], page: 0, pages: 1});
});
test('空状态不能把「筛不出来」说成「没有成果」', () => {
  const base = {day: 'plan', workDate: '2026-10-10', repo: 'all', query: ''};
  assert.equal(recentEmptyReason({...base, workDate: ''}, {today: '2026-10-11'}), 'no_date');
  assert.equal(
    recentEmptyReason({...base, workDate: '2026-10-13'}, {today: '2026-10-11'}),
    'future',
  );
  assert.equal(recentEmptyReason(base, {today: '2026-10-11', truncated: true}), 'truncated');
  assert.equal(recentEmptyReason(base, {today: '2026-10-11'}), 'none_today');
  assert.equal(recentEmptyReason({...base, repo: 'web'}, {today: '2026-10-11'}), 'no_match');
});
