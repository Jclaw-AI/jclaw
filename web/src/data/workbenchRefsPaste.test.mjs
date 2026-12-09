import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {
  parseGithubRef,
  applyPastedLink,
  refsAfterPatch,
  adaptCandidatesFeed,
  candidatesView,
  mergeCandidates,
  validateWorkbenchRefs,
} from './workbenchTask.ts';
const SHA = 'a'.repeat(40);
const ev = (r) => (r.ok && r.type === 'evidence' ? r.value : null);
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const read = async (rel) => strip(await readFile(new URL(`../${rel}`, import.meta.url), 'utf8'));
test('W1 解析:四种 GitHub 链接', () => {
  assert.deepEqual(ev(parseGithubRef('https://github.com/example-org/web-app/pull/966')), {
    kind: 'pr',
    repository: 'web-app',
    number: 966,
  });
  assert.deepEqual(
    ev(parseGithubRef(`https://github.com/example-org/web-app/commit/${SHA}`)),
    {kind: 'commit', repository: 'web-app', sha: SHA},
  );
  assert.deepEqual(ev(parseGithubRef(`https://github.com/example-org/x/pull/12/commits/${SHA}`)), {
    kind: 'commit',
    repository: 'x',
    sha: SHA,
  });
  assert.deepEqual(
    parseGithubRef('https://github.com/example-org/api-server/issues/1771'),
    {ok: true, type: 'issue', value: {repository: 'api-server', number: 1771}},
  );
  assert.deepEqual(
    ev(parseGithubRef('https://github.com/example-org/x/actions/runs/37911578148')),
    {kind: 'deployment', repository: 'x', number: 37911578148},
  );
  assert.deepEqual(ev(parseGithubRef('https://github.com/example-org/x/deployments/42')), {
    kind: 'deployment',
    repository: 'x',
    number: 42,
  });
});
test('W1 解析:任务书点名的边界', () => {
  assert.deepEqual(ev(parseGithubRef('https://github.com/example-org/x/pull/12/files')), {
    kind: 'pr',
    repository: 'x',
    number: 12,
  });
  assert.deepEqual(ev(parseGithubRef('https://github.com/example-org/x/pull/12#discussion_r1')), {
    kind: 'pr',
    repository: 'x',
    number: 12,
  });
  assert.equal(
    ev(parseGithubRef(`https://github.com/example-org/x/commit/${'A'.repeat(40)}`)).sha,
    SHA,
  );
});
test('W1 解析反证:别的 org / http / 39 位 sha / 非数字编号 / 非链接 → 拒', () => {
  assert.deepEqual(parseGithubRef('https://github.com/other-org/x/pull/1'), {
    ok: false,
    reason: 'other_org',
  });
  assert.deepEqual(parseGithubRef('http://github.com/example-org/x/pull/1'), {
    ok: false,
    reason: 'not_https',
  });
  assert.deepEqual(parseGithubRef(`https://github.com/example-org/x/commit/${'a'.repeat(39)}`), {
    ok: false,
    reason: 'bad_github',
  });
  assert.deepEqual(parseGithubRef(`https://github.com/example-org/x/commit/${'g'.repeat(40)}`), {
    ok: false,
    reason: 'bad_github',
  });
  assert.deepEqual(parseGithubRef('https://github.com/example-org/x/pull/abc'), {
    ok: false,
    reason: 'bad_github',
  });
  assert.deepEqual(parseGithubRef('https://github.com/example-org/x/issues/0'), {
    ok: false,
    reason: 'bad_github',
  });
  assert.deepEqual(parseGithubRef('https://github.com/example-org'), {
    ok: false,
    reason: 'bad_github',
  });
  assert.deepEqual(parseGithubRef('web-app#966'), {ok: false, reason: 'not_url'});
  assert.deepEqual(parseGithubRef('javascript:alert(1)'), {ok: false, reason: 'not_url'});
});
test('W1 其他 https 链接 → 文档,标题取最后一段;解析结果都过得了后端同款校验', () => {
  const d = ev(parseGithubRef('https://docs.example.com/specs/%E9%9C%80%E6%B1%82.pdf?x=1'));
  assert.equal(d.kind, 'document');
  assert.equal(d.title, '需求.pdf');
  const blob = ev(parseGithubRef('https://github.com/example-org/x/blob/main/README.md'));
  assert.deepEqual([blob.kind, blob.title], ['document', 'README.md']);
  const host = ev(parseGithubRef('https://example.com/'));
  assert.equal(host.title, 'example.com');
  for (const u of [
    'https://github.com/example-org/x/pull/1',
    `https://github.com/example-org/x/commit/${SHA}`,
    'https://github.com/example-org/x/actions/runs/9',
    'https://docs.example.com/a',
    'https://github.com/example-org/x/blob/main/a.md',
  ]) {
    const r = parseGithubRef(u);
    const refs =
      r.type === 'issue'
        ? {issue_refs: [r.value], evidence: []}
        : {issue_refs: [], evidence: [r.value]};
    assert.deepEqual(validateWorkbenchRefs(refs), [], u);
  }
});
const empty = {issues: [], evidence: []};
test('W1 并进草稿:追加 / 去重 / 任务自带 Issue 不加 / 解析失败草稿不动', () => {
  const a = applyPastedLink(empty, 'https://github.com/example-org/x/pull/1');
  assert.equal(a.notice, 'added');
  assert.deepEqual(a.evidence, [
    {kind: 'pr', repository: 'x', number: '1', sha: '', title: '', url: ''},
  ]);
  assert.equal(applyPastedLink(a, 'https://github.com/example-org/x/pull/1/files').notice, 'dup');
  assert.equal(
    applyPastedLink(
      {
        issues: [],
        evidence: [{kind: 'pr', repository: 'X', number: '1', sha: '', title: '', url: ''}],
      },
      'https://github.com/example-org/x/pull/1',
    ).notice,
    'dup',
  );
  const task = {repository: 'x', number: 7};
  const ti = applyPastedLink(empty, 'https://github.com/example-org/x/issues/7', task);
  assert.deepEqual([ti.notice, ti.issues.length], ['task_issue', 0]);
  const other = applyPastedLink(empty, 'https://github.com/example-org/x/issues/8', task);
  assert.deepEqual([other.notice, other.issues], ['added', [{repository: 'x', number: '8'}]]);
  const bad = applyPastedLink(a, 'https://github.com/other-org/x/pull/2');
  assert.equal(bad.notice, 'bad');
  assert.equal(bad.evidence, a.evidence, '失败时必须是同一份草稿');
});
test('W2.2 保存后不关窗:只读区用回包刷新 —— 加一条后长度 +1,清空后为 0', () => {
  const before = {issue_refs: [], evidence: [{kind: 'pr', repository: 'x', number: 1}]};
  const sent = {
    issue_refs: [],
    evidence: [...before.evidence, {kind: 'pr', repository: 'x', number: 2}],
  };
  const afterAdd = refsAfterPatch({ok: true, item: {id: 'p1', workbench_refs: sent}}, sent);
  assert.equal(afterAdd.evidence.length, before.evidence.length + 1);
  const afterClear = refsAfterPatch({ok: true, item: {id: 'p1', workbench_refs: null}}, null);
  assert.equal(afterClear?.evidence.length ?? 0, 0);
  const server = {issue_refs: [], evidence: [{kind: 'pr', repository: 'x', number: 9}]};
  assert.deepEqual(refsAfterPatch({ok: true, item: {workbench_refs: server}}, sent), server);
  assert.deepEqual(refsAfterPatch({ok: true}, sent), sent);
});
test('W2.2 接线:只读区显示 shown 并在 PATCH 成功后用回包更新,不再直接用父组件的 initial', async () => {
  const s = await read('features/plan/WorkbenchRefsField.tsx');
  assert.match(s, /<WorkbenchRefsList refs=\{shown\} \/>/);
  assert.doesNotMatch(s, /<WorkbenchRefsList refs=\{initial\}/);
  assert.match(s, /setShown\(refsAfterPatch\(r, refs\)\)/);
});
test('W3 候选:白名单收、三种「没有」长得不同、接口未上线(404)整块不出现', () => {
  const feed = adaptCandidatesFeed({
    enabled: true,
    available: true,
    candidates: [
      {
        kind: 'pr',
        repository: 'x',
        number: 3,
        title: 'fix',
        url: 'https://github.com/example-org/x/pull/3',
        at: '2026-10-09T10:00:00+09:00',
      },
      {kind: 'commit', repository: 'x', sha: SHA.toUpperCase(), title: 'c'},
      {kind: 'deployment', repository: 'x', number: 5},
      {kind: 'pr', repository: 'bad/repo', number: 1},
      {kind: 'commit', repository: 'x', sha: 'abc'},
      {kind: 'test', repository: 'x', number: 1},
      {kind: 'pr', repository: 'x'},
    ],
  });
  assert.equal(feed.candidates.length, 3);
  assert.equal(feed.candidates[1].sha, SHA);
  assert.deepEqual(candidatesView(null, {status: 404, failed: true}), {kind: 'hidden'});
  assert.deepEqual(candidatesView({...feed, enabled: false}, {}), {kind: 'hidden'});
  assert.deepEqual(
    candidatesView(
      {
        ...feed,
        available: false,
        reason: 'not_configured',
        retryable: false,
        message: '工作台未提供采集记录',
      },
      {},
    ),
    {
      kind: 'unavailable',
      message: '工作台未提供采集记录',
      failure: 'not_configured',
      retryable: false,
    },
  );
  assert.deepEqual(candidatesView(null, {status: 500, failed: true}), {
    kind: 'unavailable',
    message: '',
    failure: 'retryable',
    retryable: true,
  });
  assert.deepEqual(candidatesView({...feed, candidates: []}, {}), {kind: 'empty'});
  assert.notEqual(candidatesView({...feed, available: false, candidates: []}, {}).kind, 'empty');
  const v = candidatesView(feed, {
    refs: {issue_refs: [], evidence: [{kind: 'pr', repository: 'X', number: 3}]},
  });
  assert.deepEqual(
    v.items.map((x) => x.already),
    [true, false, false],
    '已在引用里的候选打勾置灰',
  );
});
test('W3 加入引用:合进已存引用、去重、保留原有 Issue;结果过得了校验', () => {
  const refs = {
    issue_refs: [{repository: 'x', number: 7}],
    evidence: [{kind: 'pr', repository: 'x', number: 3}],
  };
  const picked = [
    {kind: 'pr', repository: 'x', number: 3, title: '', url: '', at: ''},
    {kind: 'commit', repository: 'x', sha: SHA, title: '', url: '', at: ''},
  ];
  const next = mergeCandidates(refs, picked);
  assert.deepEqual(next.issue_refs, refs.issue_refs);
  assert.deepEqual(next.evidence, [
    {kind: 'pr', repository: 'x', number: 3},
    {kind: 'commit', repository: 'x', sha: SHA},
  ]);
  assert.deepEqual(validateWorkbenchRefs(next), []);
  assert.deepEqual(mergeCandidates(null, []).evidence, []);
});
import {
  candidateFailure,
  candidateFailureRetryable,
  adaptCandidatesFeed as adaptFeed2,
} from './workbenchTask.ts';
test('读不到分清是哪种(#971 issuecomment-6163846678):只认后端 reason(不按中文文案猜);能否重试听后端', () => {
  assert.equal(candidateFailure('binding_unconfirmed'), 'identity');
  assert.equal(candidateFailure('forbidden'), 'forbidden');
  assert.equal(candidateFailure('not_found'), 'not_found');
  assert.equal(candidateFailure('not_configured'), 'not_configured');
  assert.equal(candidateFailure('unavailable'), 'retryable');
  assert.equal(candidateFailure(undefined), 'retryable');
  assert.equal(candidateFailure('something_new'), 'retryable');
  assert.equal(candidateFailureRetryable('retryable', false), false);
  assert.equal(candidateFailureRetryable('not_found', undefined), false);
  assert.equal(candidateFailureRetryable('retryable', undefined), true);
  const f = adaptFeed2({
    enabled: true,
    available: false,
    reason: 'forbidden',
    retryable: false,
    message: 'x',
  });
  assert.equal(f.reason, 'forbidden');
  assert.equal(f.retryable, false);
  assert.equal(
    candidatesView(
      {enabled: true, available: true, candidates: [], activity: [], activitySupported: true},
      {},
    ).kind,
    'empty',
  );
});
