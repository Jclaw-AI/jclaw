import assert from 'node:assert/strict';
import test from 'node:test';
import {cleanVisibleChatMessage} from './messageText.ts';
test('preserves line breaks and blank lines in chat message bodies', () => {
  assert.equal(cleanVisibleChatMessage('第一行\r\n第二行\n\n第四行'), '第一行\n第二行\n\n第四行');
});
test('removes transport-only invisible characters without flattening text', () => {
  assert.equal(cleanVisibleChatMessage('  计划\u200B一\n计划&nbsp;二  '), '计划一\n计划 二');
});
