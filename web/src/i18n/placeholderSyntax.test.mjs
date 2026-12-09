import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
test('Web 文案占位符一律单花括号 {n},不许出现移动端的 {{n}}', async () => {
  for (const loc of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const dict = JSON.parse(
      await readFile(new URL(`./locales/${loc}.json`, import.meta.url), 'utf8'),
    );
    const bad = Object.entries(dict)
      .filter(([, v]) => typeof v === 'string' && /\{\{\s*\w+\s*\}\}/.test(v))
      .map(([k]) => k);
    assert.deepEqual(
      bad,
      [],
      `${loc} 这些键用了 {{n}},Web 上会多显示一对括号:\n  ${bad.join('\n  ')}`,
    );
  }
});
test('真实替换规则下,修好的几条显示正确(不残留括号)', async () => {
  const dict = JSON.parse(await readFile(new URL('./locales/zh-CN.json', import.meta.url), 'utf8'));
  const t = (k, vars) => {
    let s = dict[k] ?? k;
    for (const kk of Object.keys(vars || {})) s = s.split(`{${kk}}`).join(String(vars[kk]));
    return s;
  };
  assert.equal(t('task.repeatNext', {date: '10/11'}), '下次 10/11');
  assert.equal(t('task.repeatRule.weekly', {days: '一三五'}), '周一三五');
  assert.ok(!/[{}]/.test(t('plan.wbRefsIssueAuto', {ref: 'web-app#961'})));
  assert.ok(!/[{}]/.test(t('meeting.admissionRequests', {count: 2})));
});
