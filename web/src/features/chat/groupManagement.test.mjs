import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {isSameUsername} from './groupManagement.ts';
const chatScreenSource = fs.readFileSync(new URL('./ChatScreen.tsx', import.meta.url), 'utf8');
const chatDataSource = fs.readFileSync(new URL('../../data/chat.ts', import.meta.url), 'utf8');
test('matches group owners case-insensitively', () => {
  assert.equal(isSameUsername('ZhangSan', 'zhangsan'), true);
  assert.equal(isSameUsername('zhangsan', 'lisi'), false);
});
test('disband removes the dead member query and waits for channel refresh', () => {
  const body =
    chatDataSource.match(/export function useDisbandGroup\(\) \{[\s\S]*?\n\}/)?.[0] || '';
  assert.match(body, /removeQueries\(\{queryKey: \['chat-members', channelId\]\}\)/);
  assert.match(body, /return qc\.invalidateQueries\(\{queryKey: \['chat-channels'\]\}\)/);
});
test('owner controls tolerate legacy payloads that only return owner_username', () => {
  assert.match(chatScreenSource, /isSameUsername\(groupOwnerUsername, me\)/);
  assert.match(chatScreenSource, /isOwner=\{groupIsOwner\}/);
});
