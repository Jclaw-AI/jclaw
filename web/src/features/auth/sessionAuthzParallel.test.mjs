import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
const source = fs.readFileSync(new URL('../../shared/api/auth.ts', import.meta.url), 'utf8');
const body = source.slice(source.indexOf('export async function fetchSession('));
const fnEnd = body.indexOf('\n}\n');
const fetchSession = body.slice(0, fnEnd);
test('fetchSession starts /api/authz/me before awaiting /api/session', () => {
  const authzStart = fetchSession.indexOf('fetchAuthzMe()');
  const sessionFetch = fetchSession.indexOf("apiUrl('/api/session')");
  assert.ok(authzStart > 0, 'fetchSession must start fetchAuthzMe');
  assert.ok(sessionFetch > 0, 'fetchSession must fetch /api/session');
  assert.ok(authzStart < sessionFetch, 'authz/me must be in flight before /api/session is awaited');
  assert.doesNotMatch(
    fetchSession,
    /await fetchAuthzMe\(\)/,
    'authz/me must not be awaited serially',
  );
});
test('authz result is only applied after the session is confirmed', () => {
  const rejectInvalid = fetchSession.indexOf('payload.authenticated === false) return null');
  const awaitAuthz = fetchSession.indexOf('await authzPending');
  assert.ok(
    rejectInvalid > 0 && awaitAuthz > rejectInvalid,
    'invalid session must return null before authz is used',
  );
  assert.match(
    fetchSession,
    /fetchAuthzMe\(\)\.catch\(\(\) => null\)/,
    'authz failure must not break login',
  );
  assert.match(fetchSession, /return applyAuthz\(base, authz\)/);
});
