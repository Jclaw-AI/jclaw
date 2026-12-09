import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
import {dirname, join} from 'node:path';
import {fileURLToPath} from 'node:url';
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '..');
const model = readFileSync(join(here, 'model.ts'), 'utf8');
const locales = Object.fromEntries(
  ['zh-CN', 'zh-TW', 'ja-JP', 'en-US'].map((l) => [
    l,
    JSON.parse(readFileSync(join(src, 'i18n/locales', `${l}.json`), 'utf8')),
  ]),
);
function fnBody(name) {
  const start = model.indexOf(`export function ${name}(`);
  assert.ok(start >= 0, `model.ts 缺 ${name}`);
  const next = model.indexOf('\nexport ', start + 10);
  return model.slice(start, next < 0 ? undefined : next);
}
function registry() {
  const start = model.indexOf('export const TASK_TAG_LABEL_KEYS');
  const body = model.slice(start, model.indexOf('};', start));
  const map = {};
  for (const m of body.matchAll(/'([^']+)':\s*'([^']+)'/g)) map[m[1]] = m[2];
  return map;
}
function producedLabels() {
  const labels = new Set();
  for (const name of ['workflowTag', 'taskStatusTag']) {
    const body = fnBody(name);
    for (const m of body.matchAll(/label:\s*'([^']+)'/g)) labels.add(m[1]);
    for (const m of body.matchAll(/^\s*[a-z_]+:\s*'([^']+)',?$/gm)) labels.add(m[1]);
    for (const m of body.matchAll(/\|\|\s*'([^']+)'/g)) labels.add(m[1]);
  }
  for (const l of [...labels]) if (l.startsWith('进行中·')) labels.add(l.replace('进行中', '逾期'));
  return labels;
}
test('登记的 key 四语言齐全,ja/en 不是原样中文', () => {
  for (const [label, key] of Object.entries(registry())) {
    for (const [loc, dict] of Object.entries(locales)) {
      assert.equal(typeof dict[key], 'string', `${loc} 缺 ${key}`);
      assert.ok(dict[key].trim(), `${loc} ${key} 为空`);
    }
    assert.equal(locales['zh-CN'][key], label, `zh-CN ${key} 应与规范 label 一致`);
    assert.doesNotMatch(locales['en-US'][key], /[一-鿿]/, `en-US ${key} 含中文`);
    assert.doesNotMatch(
      locales['ja-JP'][key],
      /[审进务卡]|待接受|已/,
      `ja-JP ${key} 仍是中文: ${locales['ja-JP'][key]}`,
    );
  }
  assert.equal(locales['ja-JP']['task.tag.pendingCancel'], '承認待ち·取消');
  assert.equal(locales['ja-JP']['task.tag.toAccept'], '受付待ち');
  assert.equal(locales['ja-JP']['task.prCancel'], '取消');
});
test('显示任务状态 chip 的组件都经 taskTagText 渲染,不直接输出 label', () => {
  const sites = {
    'shell/MiddleColumn.tsx': 'taskTagText(tag.label, t)',
    'features/tasks/TaskDetailModal.tsx': 'taskTagText(wf.label, t)',
    'components/MiniTaskEditor.tsx': 'taskTagText(target.tag.label, t)',
  };
  for (const [file, call] of Object.entries(sites)) {
    const text = readFileSync(join(src, file), 'utf8');
    assert.ok(text.includes(call), `${file} 没走 ${call}`);
    assert.doesNotMatch(text, /\{(tag|wf|target\.tag)\.label\}/, `${file} 仍直接渲染中文 label`);
  }
  const detail = readFileSync(join(src, 'features/tasks/TaskDetailModal.tsx'), 'utf8');
  assert.match(
    detail,
    /cancel: t\('task\.prCancel'\)/,
    '申请取消的类型名要翻译(原来显示裸 cancel)',
  );
});
