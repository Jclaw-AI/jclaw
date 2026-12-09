import assert from 'node:assert/strict';
import test from 'node:test';
import {
  assertChatPeerCanReceive,
  isActiveChatContact,
  resolveDirectChannelPeer,
} from './chatChannelIdentity.ts';
test('filters inactive colleagues across supported directory fields', () => {
  assert.equal(isActiveChatContact({username: 'active', active: true}), true);
  assert.equal(isActiveChatContact({username: 'inactive', active: false}), false);
  assert.equal(isActiveChatContact({username: 'disabled', status: 'disabled'}), false);
  assert.equal(isActiveChatContact({username: 'departed', employment_status: 'departed'}), false);
});
test('send guard rejects inactive direct-message peers', () => {
  assert.doesNotThrow(() => assertChatPeerCanReceive('active'));
  assert.doesNotThrow(() => assertChatPeerCanReceive(undefined));
  assert.throws(() => assertChatPeerCanReceive('inactive'), /read-only chat peer: inactive/);
});
test('uses resolved inactive peer without requiring active directory membership', () => {
  assert.deepEqual(
    resolveDirectChannelPeer({
      name: 'opaque-a__opaque-b',
      peer: {
        username: 'former',
        display_name: 'Former Employee',
        status: 'inactive',
        active: false,
      },
    }),
    {
      username: 'former',
      displayName: 'Former Employee',
      status: 'inactive',
      active: false,
    },
  );
});
test('fails closed for unresolved opaque direct channels', () => {
  assert.equal(resolveDirectChannelPeer({name: 'opaque-a__opaque-b'}), undefined);
});
test('does not let a stale directory cache rescue a direct channel without peer metadata', () => {
  assert.equal(
    resolveDirectChannelPeer({
      name: 'mm-alice__mm-canary',
      display_name: 'Canary Platform',
      target_username: 'canary-platform',
      member_usernames: ['alice', 'canary-platform'],
    }),
    undefined,
  );
});
test('uses an authoritative active peer from the channel API', () => {
  assert.deepEqual(
    resolveDirectChannelPeer({
      peer: {
        username: 'bob',
        display_name: 'Bob',
        status: 'active',
        active: true,
      },
    }),
    {
      username: 'bob',
      displayName: 'Bob',
      status: 'active',
      active: true,
    },
  );
});
