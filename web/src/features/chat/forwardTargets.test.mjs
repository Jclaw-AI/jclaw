import assert from 'node:assert/strict';
import test from 'node:test';
import {buildForwardPeople} from './forwardTargets.ts';
test('removes duplicate and self targets', () => {
  assert.deepEqual(
    buildForwardPeople(
      [
        {username: 'self', display_name: 'Self', is_self: true},
        {username: 'lisi', display_name: '李四'},
        {username: 'LISI', display_name: 'Duplicate'},
      ],
      '',
    ),
    [{username: 'lisi', display_name: '李四'}],
  );
});
test('matches display name, username and email', () => {
  const contacts = [
    {username: 'lisi', display_name: '李四', email: 'lisi@example.com'},
    {username: 'wangwu', display_name: '王五'},
  ];
  assert.deepEqual(
    buildForwardPeople(contacts, '李').map((p) => p.username),
    ['lisi'],
  );
  assert.deepEqual(
    buildForwardPeople(contacts, 'example').map((p) => p.username),
    ['lisi'],
  );
  assert.deepEqual(
    buildForwardPeople(contacts, 'WANG').map((p) => p.username),
    ['wangwu'],
  );
});
