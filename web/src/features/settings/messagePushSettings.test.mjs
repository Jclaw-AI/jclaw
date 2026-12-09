import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
const strip = (src) => src.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const card = strip(readFileSync(new URL('./MessagePushSettings.tsx', import.meta.url), 'utf8'));
const mine = strip(readFileSync(new URL('./MineScreen.tsx', import.meta.url), 'utf8'));
test("入口只对社长渲染，判据是 task_role === 'ceo'", () => {
  assert.ok(
    /task_role === 'ceo'[^\n]*MessagePushSettings|MessagePushSettings[^\n]*task_role === 'ceo'/.test(
      mine,
    ) || /user\?\.task_role === 'ceo' \? <MessagePushSettings/.test(mine),
    "挂载处必须以 task_role==='ceo' 为条件",
  );
  const mount = mine.split('\n').find((line) => line.includes('<MessagePushSettings')) || '';
  assert.ok(mount, '找不到挂载行');
  assert.ok(
    !mount.includes('scope_mode'),
    '挂载条件里出现了 scope_mode —— 那不是社长的判据：' + mount.trim(),
  );
  assert.ok(!card.includes("'ceo'"), '角色判定应只在挂载处一处');
});
test('破坏性动作有二次确认，并说清后果', () => {
  assert.ok(
    /setConfirm\('reset'\)/.test(card) && /setConfirm\('revoke'\)/.test(card),
    '重置/吊销必须先二次确认',
  );
  assert.ok(
    !/onPress=\{\(\) => revoke\.mutate\(\)\}/.test(card),
    '吊销被直接绑到了按钮上，没有确认',
  );
  for (const key of ['push.resetDesc', 'push.revokeDesc'])
    assert.ok(card.includes(key), '缺 ' + key);
});
test('没配 MM 令牌时开关禁用，并说明原因', () => {
  assert.ok(/disabled=\{!mmReady \|\| busy\}/.test(card), '开关没有按 mm_token_ready 禁用');
  assert.ok(card.includes('push.needMmToken'), '只把开关变灰、不说为什么，社长看到的是一个坏按钮');
});
test('四语言齐全（i18n guard 只保证键数相等，这里保证这一批真的都在）', () => {
  const keys = [...card.matchAll(/t\('(push\.[a-zA-Z]+)'/g)].map((m) => m[1]);
  assert.ok(keys.length >= 15, '只扫到 ' + keys.length + ' 个 push.* key，正则可能失效了');
  for (const loc of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const dict = JSON.parse(
      readFileSync(new URL(`../../i18n/locales/${loc}.json`, import.meta.url), 'utf8'),
    );
    for (const k of new Set(keys)) assert.ok(dict[k], `${loc} 缺 ${k}`);
  }
});
