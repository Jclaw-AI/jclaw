import assert from 'node:assert/strict';
import test from 'node:test';
import {resourceVisibilityAccess, resourceVisibilityChoice} from './resourceVisibility.ts';
test('maps the owner-and-CEO choice to private visibility with a CEO read ACL', () => {
  assert.deepEqual(resourceVisibilityAccess('owner_ceo'), {
    visibility: 'private',
    acl: {roles: ['ceo']},
  });
});
test('recognizes an owner-and-CEO resource from its persisted ACL', () => {
  assert.equal(
    resourceVisibilityChoice({visibility: 'private', acl: {roles: ['CEO']}}),
    'owner_ceo',
  );
  assert.equal(
    resourceVisibilityChoice({visibility: 'private', acl: {roles: ['member', 'CEO']}}),
    'private',
  );
  assert.equal(
    resourceVisibilityChoice({visibility: 'private', acl: {roles: ['ceo'], users: ['alice']}}),
    'private',
  );
  assert.equal(
    resourceVisibilityChoice({visibility: 'private', acl: {roles: ['manager']}}),
    'private',
  );
});
test('keeps existing team member ACL writes unchanged', () => {
  assert.deepEqual(resourceVisibilityAccess('team', ['alice', 'bob']), {
    visibility: 'team',
    acl: {users: ['alice', 'bob']},
  });
});
test('preserves an existing ACL when visibility was not changed', () => {
  const acl = {roles: ['manager'], groups: ['finance']};
  assert.deepEqual(resourceVisibilityAccess('private'), {
    visibility: 'private',
    acl: {},
  });
  assert.deepEqual(resourceVisibilityAccess('private', [], acl), {
    visibility: 'private',
    acl,
  });
  assert.deepEqual(resourceVisibilityAccess('team', ['alice'], acl), {
    visibility: 'team',
    acl: {...acl, users: ['alice']},
  });
});
