import assert from 'node:assert/strict';
import test from 'node:test';
import {
  applyAppBadge,
  pageFocused,
  shouldOfferNotifyPrompt,
  titleWithUnread,
  unreadLabel,
} from './webAttention.ts';
test('title prefix: add, replace, strip, cap at 99+', () => {
  assert.equal(titleWithUnread('JClaw Work Desktop', 3), '(3) JClaw Work Desktop');
  assert.equal(titleWithUnread('(3) JClaw Work Desktop', 5), '(5) JClaw Work Desktop');
  assert.equal(titleWithUnread('(99+) JClaw', 0), 'JClaw');
  assert.equal(titleWithUnread('JClaw', 120), '(99+) JClaw');
  assert.equal(titleWithUnread('JClaw', -2), 'JClaw');
  assert.equal(titleWithUnread('📞 西田 来电', 1), '(1) 📞 西田 来电');
  assert.equal(unreadLabel(100), '99+');
});
test('focus: covered/unfocused window counts as not looking', () => {
  assert.equal(pageFocused({hidden: true, hasFocus: () => true}), false);
  assert.equal(pageFocused({hidden: false, hasFocus: () => false}), false);
  assert.equal(pageFocused({hidden: false, hasFocus: () => true}), true);
  assert.equal(pageFocused({hidden: false}), true);
  assert.equal(
    pageFocused({
      hidden: false,
      hasFocus: () => {
        throw new Error('x');
      },
    }),
    true,
  );
});
test('app badge: set / clear / missing API / rejected promise', async () => {
  const calls = [];
  const nav = {
    setAppBadge: (n) => {
      calls.push(['set', n]);
      return Promise.reject(new Error('not installed'));
    },
    clearAppBadge: () => {
      calls.push(['clear']);
      return Promise.resolve();
    },
  };
  applyAppBadge(4, nav);
  applyAppBadge(0, nav);
  applyAppBadge(2.7, nav);
  applyAppBadge(3, undefined);
  applyAppBadge(3, {});
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(calls, [['set', 4], ['clear'], ['set', 2]]);
});
test('notify prompt only when permission never asked and not opted out', () => {
  const base = {
    inDesktopShell: false,
    permission: 'default',
    notifyFlag: null,
    promptDismissed: false,
  };
  assert.equal(shouldOfferNotifyPrompt(base), true);
  assert.equal(shouldOfferNotifyPrompt({...base, inDesktopShell: true}), false);
  assert.equal(shouldOfferNotifyPrompt({...base, permission: 'granted'}), false);
  assert.equal(shouldOfferNotifyPrompt({...base, permission: 'denied'}), false);
  assert.equal(shouldOfferNotifyPrompt({...base, permission: undefined}), false);
  assert.equal(shouldOfferNotifyPrompt({...base, notifyFlag: 'off'}), false);
  assert.equal(shouldOfferNotifyPrompt({...base, promptDismissed: true}), false);
});
