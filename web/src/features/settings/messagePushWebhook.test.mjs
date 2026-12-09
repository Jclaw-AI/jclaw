import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const card = strip(readFileSync(new URL('./MessagePushSettings.tsx', import.meta.url), 'utf8'));
test('重置密钥要二次确认，并说清「接收方验签会全部失败」', () => {
  assert.ok(/setConfirm\('secret'\)/.test(card), '重置密钥必须先二次确认');
  assert.ok(
    !/onPress=\{\(\) => issueSecret\.mutate\(\)\}\s*$/m.test(card) ||
      /hasSecret \? setConfirm\('secret'\) : issueSecret\.mutate\(\)/.test(card),
    '已有密钥时不能一点就重置',
  );
  assert.ok(card.includes('push.hookSecretResetDesc'), '缺后果说明');
});
test('没密钥不许开 webhook，且要说明原因', () => {
  assert.ok(/disabled=\{busy \|\| !hasSecret/.test(card), 'webhook 开关没有按 hasSecret 禁用');
  assert.ok(card.includes('push.hookNeedSecret'), '只把开关变灰、不说为什么');
});
test('四语言齐全', () => {
  const keys = [...card.matchAll(/t\('(push\.hook[A-Za-z.\-]*)'/g)]
    .map((m) => m[1])
    .filter((k) => !k.endsWith('.'));
  assert.ok(keys.length >= 10, '只扫到 ' + keys.length + ' 个 push.hook* key，正则可能失效了');
  for (const loc of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const dict = JSON.parse(
      readFileSync(new URL(`../../i18n/locales/${loc}.json`, import.meta.url), 'utf8'),
    );
    for (const k of new Set(keys)) assert.ok(dict[k], `${loc} 缺 ${k}`);
  }
});
