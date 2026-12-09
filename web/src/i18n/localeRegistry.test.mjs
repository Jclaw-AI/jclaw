import test from 'node:test';
import assert from 'node:assert/strict';
import {
  BASE_LOCALE,
  parseLocaleAssets,
  localeAssetUrl,
  needsFetch,
  resolveDict,
  isDict,
} from './localeRegistry.ts';
test('注入表只收合法文件名，挡住路径穿越与协议注入', () => {
  const ok = parseLocaleAssets(JSON.stringify({'ja-JP': 'locale-ja-JP-abc123.json'}));
  assert.deepEqual(ok, {'ja-JP': 'locale-ja-JP-abc123.json'});
  for (const bad of [
    '../../secret.json',
    '/etc/passwd.json',
    'https://evil.example/x.json',
    'a.json?x=1',
    'a.js',
    '',
  ]) {
    assert.deepEqual(parseLocaleAssets(JSON.stringify({'ja-JP': bad})), {}, `应丢弃: ${bad}`);
  }
});
test('注入表缺失或坏掉时返回空表而不是抛异常', () => {
  for (const raw of [undefined, null, '', 'not json', '123', '[]', JSON.stringify(null)]) {
    assert.deepEqual(parseLocaleAssets(raw), {}, `输入: ${String(raw)}`);
  }
});
test('基址跟着 bundle 的 script src 走，不是写死的挂载点', () => {
  assert.equal(
    localeAssetUrl('locale-ja-JP-abc.json', '/workbench-next/bundle.web.js?v=9'),
    '/workbench-next/locale-ja-JP-abc.json',
  );
  assert.equal(
    localeAssetUrl('locale-ja-JP-abc.json', 'https://cdn.example/app/x/bundle.web.js'),
    'https://cdn.example/app/x/locale-ja-JP-abc.json',
  );
  assert.equal(localeAssetUrl('locale-ja-JP-abc.json', ''), 'locale-ja-JP-abc.json');
  assert.equal(localeAssetUrl('locale-ja-JP-abc.json', 'bundle.web.js'), 'locale-ja-JP-abc.json');
  assert.equal(localeAssetUrl('', '/x/bundle.web.js'), '');
});
test('兜底语言永不走网络；已在手上的不重取；没有资产名的取不了', () => {
  const assets = {'zh-CN': 'a.json', 'en-US': 'b.json'};
  assert.equal(needsFetch(BASE_LOCALE, {}, assets), false, '兜底语言在主包里');
  assert.equal(
    needsFetch(BASE_LOCALE, {}, {...assets, [BASE_LOCALE]: 'c.json'}),
    false,
    '注入表里有兜底语言也不许取',
  );
  assert.equal(needsFetch('zh-CN', {}, assets), true);
  assert.equal(needsFetch('zh-CN', {'zh-CN': {a: '1'}}, assets), false, '已加载不该重取');
  assert.equal(needsFetch('zh-TW', {}, assets), false, '注入表里没有 → 取不了，走兜底');
});
test('字典没到位时回落到兜底字典，绝不返回空字典', () => {
  const base = {'chat.send': '发送'};
  const pending = resolveDict('ja-JP', {}, base);
  assert.equal(pending['chat.send'], '发送', '未加载完必须显示兜底文案而不是 key 名');
  assert.notDeepEqual(pending, {});
  const ready = resolveDict('ja-JP', {'ja-JP': {'chat.send': '送信'}}, base);
  assert.equal(ready['chat.send'], '送信');
});
test('isDict 只认「字符串→字符串」的对象', () => {
  assert.equal(isDict({a: '1'}), true);
  for (const bad of [null, undefined, 'str', 123, [], [['a', '1']], {}, {a: 1}, {a: {}}]) {
    assert.equal(isDict(bad), false, `应拒绝: ${JSON.stringify(bad)}`);
  }
});
