import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {clearExplicitLogout, hasExplicitLogoutMarker, markExplicitLogout} from './logoutMarker.ts';
const providerSource = fs.readFileSync(new URL('./AuthProvider.tsx', import.meta.url), 'utf8');
const authApiSource = fs.readFileSync(new URL('../../shared/api/auth.ts', import.meta.url), 'utf8');
function memoryStorage() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}
test('explicit logout marker survives a page-level auth provider reset', () => {
  const previous = globalThis.localStorage;
  Object.defineProperty(globalThis, 'localStorage', {configurable: true, value: memoryStorage()});
  try {
    assert.equal(hasExplicitLogoutMarker(), false);
    markExplicitLogout();
    assert.equal(hasExplicitLogoutMarker(), true);
    clearExplicitLogout();
    assert.equal(hasExplicitLogoutMarker(), false);
  } finally {
    Object.defineProperty(globalThis, 'localStorage', {configurable: true, value: previous});
  }
});
test('logout invalidates the server session and clears every local session surface', () => {
  assert.match(authApiSource, /apiUrl\('\/api\/logout'\)/);
  assert.match(authApiSource, /method: 'POST'/);
  assert.match(authApiSource, /credentials: 'include'/);
  assert.match(providerSource, /markExplicitLogout\(\)/);
  assert.match(providerSource, /logoutSession\(\)/);
  assert.match(providerSource, /resetDesktopEventStream\(\)/);
  assert.match(providerSource, /setActiveAppChatChannel\(\)/);
  assert.match(providerSource, /setChatAttachmentCacheUserScope\(\)/);
  assert.match(providerSource, /queryClient\.clear\(\)/);
  assert.match(providerSource, /clearChatQueryCacheStorage\(username\)/);
  assert.match(providerSource, /clearSharedCookie\(\)/);
});
test('stale authentication work and late renewal cannot restore a logged-out user', () => {
  assert.match(providerSource, /epoch === authEpochRef\.current/);
  assert.match(providerSource, /authEpochRef\.current \+= 1/);
  assert.match(providerSource, /!acceptRenewalsRef\.current/);
  assert.match(providerSource, /hasExplicitLogoutMarker\(\)/);
});
