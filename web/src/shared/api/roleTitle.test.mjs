import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {deriveRoleKeys, personTitleParts, roleTitleI18nKey} from './roleTitle.ts';
const authz = (roles, extra = {}) => ({roles, authz_source: 'db-rbac', ...extra});
test('super_admin sees the whole company but is titled admin, not boss', () => {
  assert.deepEqual(
    deriveRoleKeys(authz(['super_admin'], {is_admin: true, is_boss: true, task_role: 'Member'})),
    {
      role: 'boss',
      titleKey: 'admin',
    },
  );
  assert.equal(deriveRoleKeys(authz(['system_admin'])).titleKey, 'admin');
});
test('bound boss/ceo is titled boss regardless of free-text position', () => {
  assert.deepEqual(deriveRoleKeys(authz(['boss'], {task_role: 'Founder / CEO'})), {
    role: 'boss',
    titleKey: 'boss',
  });
  assert.deepEqual(deriveRoleKeys(authz(['ceo'])), {role: 'boss', titleKey: 'boss'});
});
test('manager and member follow the bound role, not exception grants', () => {
  assert.deepEqual(deriveRoleKeys(authz(['manager'], {task_role: 'Manager'})), {
    role: 'manager',
    titleKey: 'manager',
  });
  assert.deepEqual(
    deriveRoleKeys(
      authz(['member'], {can_manage_team: true, viewer_scope_mode: 'all', is_boss: true}),
    ),
    {role: 'staff', titleKey: 'staff'},
  );
});
test('without authz the session fallback never promotes global scope to boss title', () => {
  assert.equal(deriveRoleKeys({task_role: 'ceo', is_boss: true}).titleKey, 'boss');
  assert.equal(deriveRoleKeys({is_admin: true, is_boss: true}).titleKey, 'admin');
  assert.deepEqual(deriveRoleKeys({is_boss: true, viewer_scope_mode: 'all'}), {
    role: 'boss',
    titleKey: 'manager',
  });
  assert.deepEqual(deriveRoleKeys({}), {role: 'staff', titleKey: 'staff'});
  assert.deepEqual(deriveRoleKeys(null), {role: 'staff', titleKey: 'staff'});
});
test('every title key has copy in all locales', () => {
  for (const locale of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const dict = JSON.parse(
      fs.readFileSync(new URL(`../../i18n/locales/${locale}.json`, import.meta.url), 'utf8'),
    );
    for (const key of ['admin', 'boss', 'manager', 'staff']) {
      assert.ok(dict[roleTitleI18nKey(key)], `${locale} missing ${roleTitleI18nKey(key)}`);
    }
  }
});
test('desktop shell badge uses the bound-role title, not the visibility tier', () => {
  const shell = fs.readFileSync(new URL('../../shell/DesktopShell.tsx', import.meta.url), 'utf8');
  assert.match(shell, /const title = t\(roleTitleI18nKey\(titleKey\)\)/);
  assert.doesNotMatch(shell, /viewer === 'boss' \? 'role\.boss'/);
});
test('personTitleParts joins position and backend role label, deduped', () => {
  assert.deepEqual(personTitleParts('CTO', '超级管理员'), ['CTO', '超级管理员']);
  assert.deepEqual(personTitleParts('', '超级管理员'), ['超级管理员']);
  assert.deepEqual(personTitleParts('主管', '主管'), ['主管']);
  assert.deepEqual(personTitleParts(undefined, undefined), []);
});
test('contact rows show role_label, never the raw role key; dead role tables are gone', () => {
  const read = (rel) => fs.readFileSync(new URL(rel, import.meta.url), 'utf8');
  const chat = read('../../features/chat/ChatScreen.tsx');
  assert.match(chat, /\{m\.department \|\| m\.role_label \|\| t\('chat\.colleague'\)\}/);
  assert.doesNotMatch(chat, /m\.department \|\| m\.role \|\|/);
  assert.doesNotMatch(read('../../data/model.ts'), /deriveRole as deriveViewer/);
});
