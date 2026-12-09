export type ViewerRole = 'boss' | 'manager' | 'staff';
export type RoleSubject = {
  roles?: string[];
  authz_source?: string;
  is_admin?: boolean;
  is_boss?: boolean;
  can_manage_team?: boolean;
  viewer_scope_mode?: string;
  managed_usernames?: string[];
  can_assign_to_all?: boolean;
  task_role?: string;
};
const ADMIN_ROLE_KEYS = ['admin', 'super_admin', 'system_admin'];
const BOSS_ROLE_KEYS = ['ceo', 'boss', 'president', ...ADMIN_ROLE_KEYS];
const MANAGER_ROLE_KEYS = [
  'manager',
  'lead',
  'department_head',
  'dept_manager',
  'department_manager',
];
export type RoleTitleKey = 'admin' | 'boss' | 'manager' | 'staff';
export function deriveRoleKeys(user?: RoleSubject | null): {
  role: ViewerRole;
  titleKey: RoleTitleKey;
} {
  const roles = (user?.roles || []).map((r) => String(r).toLowerCase());
  const hasAdminRole = roles.some((r) => ADMIN_ROLE_KEYS.includes(r));
  const hasBossRole = roles.some((r) => BOSS_ROLE_KEYS.includes(r));
  const hasManagerRole = roles.some((r) => MANAGER_ROLE_KEYS.includes(r));
  const authzAnswered = !!user?.authz_source && user.authz_source !== 'session-fallback';
  let role: ViewerRole = 'staff';
  let titleKey: RoleTitleKey = 'staff';
  if (authzAnswered && roles.length > 0) {
    if (user?.is_admin || hasBossRole) role = 'boss';
    else if (hasManagerRole) role = 'manager';
    else role = 'staff';
    if (hasAdminRole) titleKey = 'admin';
    else if (hasBossRole) titleKey = 'boss';
    else if (hasManagerRole) titleKey = 'manager';
  } else {
    if (user?.is_boss || user?.is_admin) role = 'boss';
    else if (
      user?.can_manage_team ||
      user?.viewer_scope_mode === 'managed' ||
      (Array.isArray(user?.managed_usernames) && user!.managed_usernames!.length > 0) ||
      user?.can_assign_to_all ||
      user?.task_role === 'manager' ||
      user?.task_role === 'lead'
    )
      role = 'manager';
    if (user?.task_role === 'ceo') titleKey = 'boss';
    else if (user?.is_admin) titleKey = 'admin';
    else if (role === 'boss' || role === 'manager') titleKey = 'manager';
  }
  return {role, titleKey};
}
export function roleTitleI18nKey(titleKey: RoleTitleKey): string {
  return `role.${titleKey}`;
}
export function personTitleParts(position?: string, roleLabel?: string): string[] {
  const parts = [position, roleLabel].map((v) => (v || '').trim()).filter(Boolean);
  return parts.length === 2 && parts[0] === parts[1] ? [parts[0]] : parts;
}
