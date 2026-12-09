import assert from 'node:assert/strict';
import test from 'node:test';
import {
  isReadOnlyChatPeer,
  assertChatPeerCanReceive,
  resolveDirectChannelPeer,
} from './chatChannelIdentity.ts';
test('cross_company 与 inactive 一样进只读，active 不进', () => {
  assert.equal(isReadOnlyChatPeer('cross_company'), true);
  assert.equal(isReadOnlyChatPeer('inactive'), true);
  assert.equal(isReadOnlyChatPeer('active'), false);
  assert.equal(isReadOnlyChatPeer('service'), false);
  assert.equal(isReadOnlyChatPeer(undefined), false);
});
test('发送前拦截：跨公司必须抛，不能让它发出去再被 403 拒', () => {
  assert.throws(() => assertChatPeerCanReceive('cross_company'), /read-only chat peer/);
  assert.throws(() => assertChatPeerCanReceive('inactive'), /read-only chat peer/);
  assert.doesNotThrow(() => assertChatPeerCanReceive('active'));
});
test('只认后端确认过的 cross_company_read_only，不猜别的字段名', async () => {
  const {resolveDirectChannelPeer} = await import('./chatChannelIdentity.ts');
  const byField = resolveDirectChannelPeer({
    peer: {username: 'h', display_name: 'H', status: 'active', cross_company_read_only: true},
  });
  assert.equal(byField?.status, 'cross_company');
  const guessA = resolveDirectChannelPeer({
    peer: {username: 'h', display_name: 'H', status: 'cross_company'},
  });
  assert.equal(guessA, undefined, 'status 里塞未知值应被拒，不该当成合法状态');
  const guessB = resolveDirectChannelPeer({
    peer: {username: 'h', display_name: 'H', status: 'active', cross_company: true},
  });
  assert.equal(guessB?.status, 'active', '不该认 cross_company 这个没人提供的字段');
  assert.equal(
    resolveDirectChannelPeer({peer: {username: 'h', display_name: 'H', status: 'active'}})?.status,
    'active',
  );
});
test('403 兜底：收到 cross_company_forbidden 就把该频道标成只读', async () => {
  const {markChannelCrossCompany} = await import('./chatChannelIdentity.ts');
  const before = {
    channels: [
      {id: 'c1', peerStatus: 'active'},
      {id: 'c2', peerStatus: 'active'},
    ],
  };
  const after = markChannelCrossCompany(before, 'c1');
  assert.equal(after.channels[0].peerStatus, 'cross_company');
  assert.equal(after.channels[1].peerStatus, 'active', '只标中招的那一个');
  assert.equal(markChannelCrossCompany(before, 'nope'), before);
  assert.equal(markChannelCrossCompany(null, 'c1'), null);
  assert.equal(markChannelCrossCompany({}, 'c1').channels, undefined);
  assert.equal(markChannelCrossCompany(after, 'c1'), after);
});
test('跨公司的人 active 为 false —— 别让「可选人」的地方还把他当候选', () => {
  const p = resolveDirectChannelPeer({
    peer: {username: 'h', display_name: 'H', status: 'active', cross_company_read_only: true},
  });
  assert.equal(p?.active, false);
});
test('字段缺失（#1752 上线前）→ 一切照旧，不误判成只读', async () => {
  const {resolveDirectChannelPeer} = await import('./chatChannelIdentity.ts');
  assert.equal(
    resolveDirectChannelPeer({peer: {username: 'h', display_name: 'H', status: 'active'}})?.status,
    'active',
  );
  assert.equal(
    resolveDirectChannelPeer({
      peer: {username: 'h', display_name: 'H', status: 'active', cross_company_read_only: false},
    })?.status,
    'active',
  );
  for (const dirty of ['true', 1, 'yes', {}, []]) {
    assert.equal(
      resolveDirectChannelPeer({
        peer: {username: 'h', display_name: 'H', status: 'active', cross_company_read_only: dirty},
      })?.status,
      'active',
      '脏值 ' + JSON.stringify(dirty) + ' 被当成了 true',
    );
  }
});
test('公司标签：只给能跨公司看的人，且字段缺失时不渲染', async () => {
  const {readFileSync} = await import('node:fs');
  const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
  const src = strip(
    readFileSync(new URL('../features/chat/ChatScreen.tsx', import.meta.url), 'utf8'),
  );
  assert.ok(
    /showCompanyTag && m\.company_name \?/.test(src),
    '标签必须同时要求 showCompanyTag 与 company_name —— 缺后者则 #1752 上线前会渲染空标签',
  );
  assert.ok(
    /showCompanyTag=\{!!user\?\.can_view_all_companies\}/.test(src),
    '公司标签的判据必须是 can_view_all_companies',
  );
  assert.ok(
    !/showCompanyTag=\{[^}]*is_boss/.test(src),
    'is_boss 不等于「能跨公司看」—— 子公司社长也是 boss，但他不该看到别家公司',
  );
});
