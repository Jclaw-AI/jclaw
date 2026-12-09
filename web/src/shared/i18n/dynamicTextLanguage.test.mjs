import assert from 'node:assert/strict';
import test from 'node:test';
import {dynamicTextLanguage} from './dynamicTextLanguage.ts';
// i18n-ignore-file
test('detects a Chinese paragraph even when it contains Japanese names', () => {
  const details =
    '下周一之前整理好新版产品手册。各章节分给（ゆう/りな/けん）三人负责，完成后统一交给经理审核。';
  assert.equal(dynamicTextLanguage(details), 'zh');
});
test('detects a Chinese title containing a Japanese product term', () => {
  assert.equal(dynamicTextLanguage('会议页加「すぐ参加」按钮（东京/大阪）'), 'zh');
});
test('keeps genuinely Japanese task titles as Japanese', () => {
  assert.equal(
    dynamicTextLanguage('チャットの通知設定を見直す：今週中に終わりそうですか？'),
    'ja',
  );
  assert.equal(dynamicTextLanguage('jclaw 通話文字起こしの修正（API キーの更新）'), 'ja');
});
test('still detects plain Chinese and English text', () => {
  assert.equal(dynamicTextLanguage('今天完成文件同步'), 'zh');
  assert.equal(dynamicTextLanguage('Finish the sync today'), 'en');
});
