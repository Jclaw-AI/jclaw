import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {
  chatDraftStoreFor,
  clearChatDrafts,
  createChatDraftStore,
  switchChatDraft,
} from './chatDrafts.ts';
test('切会话:保存当前、恢复目标会话草稿,没有就是空', () => {
  const store = createChatDraftStore();
  let text = 'A 会话写了一半';
  text = switchChatDraft(store, 'ch-a', 'ch-b', text);
  assert.equal(text, '');
  text = switchChatDraft(store, 'ch-b', 'jclaw-assistant', text);
  assert.equal(text, '');
  text = switchChatDraft(store, 'jclaw-assistant', 'ch-a', '问助手的话');
  assert.equal(text, 'A 会话写了一半');
  text = switchChatDraft(store, 'ch-a', 'ch-b', text);
  assert.equal(text, '', 'B 不能拿到 A 或助手会话的草稿');
  text = switchChatDraft(store, 'ch-b', 'jclaw-assistant', text);
  assert.equal(text, '问助手的话');
});
test('同一会话不切换时原样保留', () => {
  const store = createChatDraftStore();
  assert.equal(switchChatDraft(store, 'ch-a', 'ch-a', 'x'), 'x');
  assert.equal(store.size(), 0);
});
test('空白草稿不占位;发送后清掉该会话草稿', () => {
  const store = createChatDraftStore();
  store.save('ch-a', '   ');
  assert.equal(store.size(), 0);
  store.save('ch-a', 'hello');
  store.save('ch-b', 'other');
  store.clear('ch-a');
  assert.equal(store.get('ch-a'), '');
  assert.equal(store.get('ch-b'), 'other');
  store.save(undefined, 'nope');
  assert.equal(store.get(undefined), '');
});
test('@ 补全的半截文字跟着会话走,不会串到别的会话', () => {
  const store = createChatDraftStore();
  let text = switchChatDraft(store, 'group-1', 'dm-1', '找一下 @li');
  assert.equal(text, '', 'DM 里不能出现群里的 @ 半截');
  text = switchChatDraft(store, 'dm-1', 'group-1', text);
  assert.equal(text, '找一下 @li');
});
test('换登录用户换桶;登出清空', () => {
  clearChatDrafts();
  chatDraftStoreFor('alice').save('ch-a', 'alice 的草稿');
  assert.equal(chatDraftStoreFor('alice').get('ch-a'), 'alice 的草稿');
  assert.equal(chatDraftStoreFor('bob').get('ch-a'), '');
  chatDraftStoreFor('bob').save('ch-a', 'bob');
  clearChatDrafts();
  assert.equal(chatDraftStoreFor('bob').get('ch-a'), '');
});
test('ChatScreen 输入框按会话接入草稿,发送清草稿,登出清空', () => {
  const screen = fs.readFileSync(new URL('./ChatScreen.tsx', import.meta.url), 'utf8');
  assert.match(screen, /draftKey=\{cur\}/);
  assert.match(screen, /drafts=\{chatDrafts\}/);
  assert.match(screen, /switchChatDraft\(store, prevKey, draftKey, textRef\.current\)/);
  const clearImpl = screen.slice(
    screen.indexOf('    clear: () => {'),
    screen.indexOf('  }), [publish]);'),
  );
  assert.match(clearImpl, /draftsRef\.current\.clear\(draftKeyRef\.current\)/);
  const provider = fs.readFileSync(new URL('../auth/AuthProvider.tsx', import.meta.url), 'utf8');
  assert.match(provider, /clearChatDrafts\(\)/);
});
