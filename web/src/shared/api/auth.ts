import {t} from '../../i18n';
import {apiUrl} from './config';
import {
  applyRenewedSessionFromHeaders,
  applySessionHeaders,
  cookieHeaderFromResponse,
  fetchWithTimeout,
  jsonBody,
  setSessionCookie,
} from './http';
import {classifySessionProbe, type SessionProbeResult} from '../../features/auth/sessionRecheck';
export type SessionUser = {
  username: string;
  uid?: string;
  display_name?: string;
  email?: string;
  is_admin?: boolean;
  is_boss?: boolean;
  can_view_team?: boolean;
  can_manage_team?: boolean;
  can_manage_people?: boolean;
  can_assign_to_all?: boolean;
  task_role?: string;
  company?: {
    id?: string;
    code?: string;
    name?: string;
    kind?: string;
  };
  can_view_all_companies?: boolean;
  department?: string;
  roles?: string[];
  viewer_scope_mode?: string;
  scope_usernames?: string[];
  team_usernames?: string[];
  managed_usernames?: string[];
  direct_reports?: string[];
  people_scope_usernames?: string[];
  department_scope_usernames?: string[];
  department_tree_scope_usernames?: string[];
  allowed_assignees?: string[];
  can_create_tasks?: boolean;
  permissions?: string[];
  authz_source?: string;
};
export type AuthzMe = {
  authenticated: boolean;
  username?: string;
  roles?: string[];
  permissions?: string[];
  direct_grants?: string[];
  direct_denies?: string[];
  scope_mode?: string;
  scope_usernames?: string[];
  team_usernames?: string[];
  managed_usernames?: string[];
  direct_reports?: string[];
  people_scope_usernames?: string[];
  department_scope_usernames?: string[];
  department_tree_scope_usernames?: string[];
  allowed_assignees?: string[];
  can_create_tasks?: boolean;
  can_assign_to_all?: boolean;
  source?: string;
  can_view_team?: boolean;
  org_scope?: {
    mode?: string;
    can_manage_all?: boolean;
    scope_usernames?: string[];
    team_usernames?: string[];
    managed_usernames?: string[];
    direct_reports?: string[];
    people_scope_usernames?: string[];
    department_scope_usernames?: string[];
    department_tree_scope_usernames?: string[];
    can_view_team?: boolean;
    can_manage_team?: boolean;
    can_manage_department?: boolean;
  };
};
import {deriveRoleKeys, roleTitleI18nKey, type RoleTitleKey, type ViewerRole} from './roleTitle';
export {roleTitleI18nKey};
export type {RoleTitleKey, ViewerRole};
export async function logoutSession(): Promise<void> {
  const response = await fetchWithTimeout(apiUrl('/api/logout'), {
    method: 'POST',
    credentials: 'include',
    headers: {Accept: 'application/json'},
  }).catch(() => null);
  if (response && !response.ok && response.status !== 401) {
    throw new Error(`Logout failed (${response.status})`);
  }
}
export function deriveRole(user?: SessionUser | null): {
  role: ViewerRole;
  title: string;
  titleKey: RoleTitleKey;
} {
  const {role, titleKey} = deriveRoleKeys(user);
  return {role, title: t(roleTitleI18nKey(titleKey)), titleKey};
}
function cookieFromLogin(payload: any, headers: Headers): string {
  const direct = String(
    payload?.session_cookie ||
      payload?.sessionCookie ||
      payload?.cookie ||
      payload?.config?.cookie ||
      '',
  ).trim();
  return direct || cookieHeaderFromResponse(headers);
}
export async function desktopLogin(
  loginId: string,
  password: string,
): Promise<{
  cookie: string;
  user: SessionUser;
}> {
  const response = await fetchWithTimeout(
    apiUrl('/api/desktop/login'),
    {
      method: 'POST',
      credentials: 'include',
      headers: {Accept: 'application/json', 'Content-Type': 'application/json'},
      body: jsonBody({login_id: loginId, password}),
    },
    20000,
  );
  const payload = await response.json().catch(() => ({}));
  if (!response.ok || payload?.error) {
    throw new Error(payload?.error || t('auth.loginFailed', {status: response.status}));
  }
  const cookie = cookieFromLogin(payload, response.headers);
  if (!cookie) throw new Error(t('auth.noSessionCookie'));
  setSessionCookie(cookie);
  const user =
    (await fetchSession()) ??
    ({
      username: String(payload?.user?.username || payload?.username || loginId),
    } as SessionUser);
  return {cookie, user};
}
const arr = (v: unknown): string[] | undefined => (Array.isArray(v) ? v.map(String) : undefined);
export async function fetchAuthzMe(): Promise<AuthzMe | null> {
  const response = await fetchWithTimeout(apiUrl('/api/authz/me'), {
    method: 'GET',
    credentials: 'include',
    headers: {Accept: 'application/json'},
  }).catch(() => null);
  if (!response || !response.ok) return null;
  const payload = await response.json().catch(() => null);
  if (!payload || payload.authenticated === false) return null;
  return payload as AuthzMe;
}
function applyAuthz(user: SessionUser, authz: AuthzMe | null): SessionUser {
  if (!authz) return {...user, authz_source: 'session-fallback'};
  const org = authz.org_scope || {};
  const roles = arr(authz.roles) ?? [];
  const hasRole = (role: string) => roles.includes(role);
  const pick = (a?: string[], b?: string[]) =>
    (a && a.length ? a : undefined) ?? (b && b.length ? b : undefined) ?? [];
  const taskRole =
    hasRole('ceo') || hasRole('boss') ? 'ceo' : hasRole('manager') ? 'manager' : 'member';
  return {
    ...user,
    roles,
    permissions: arr(authz.permissions) ?? [],
    is_admin: hasRole('super_admin') || hasRole('system_admin'),
    is_boss:
      hasRole('boss') ||
      hasRole('ceo') ||
      org.can_manage_all === true ||
      authz.scope_mode === 'all',
    task_role: taskRole,
    viewer_scope_mode: authz.scope_mode || org.mode || 'self',
    scope_usernames: pick(arr(authz.scope_usernames), arr(org.scope_usernames)),
    team_usernames: pick(arr(authz.team_usernames), arr(org.team_usernames)),
    managed_usernames: pick(arr(authz.managed_usernames), arr(org.managed_usernames)),
    direct_reports: pick(arr(authz.direct_reports), arr(org.direct_reports)),
    people_scope_usernames: pick(
      arr(authz.people_scope_usernames),
      arr(org.people_scope_usernames),
    ),
    department_scope_usernames: pick(
      arr(authz.department_scope_usernames),
      arr(org.department_scope_usernames),
    ),
    department_tree_scope_usernames: pick(
      arr(authz.department_tree_scope_usernames),
      arr(org.department_tree_scope_usernames),
    ),
    allowed_assignees: arr(authz.allowed_assignees) ?? [],
    can_view_team: !!authz.can_view_team || !!org.can_view_team,
    can_create_tasks: !!authz.can_create_tasks,
    can_assign_to_all: !!authz.can_assign_to_all,
    can_manage_team: !!org.can_manage_team,
    authz_source: authz.source || 'authz',
  };
}
export async function probeSessionStatus(): Promise<SessionProbeResult> {
  const headers = new Headers({Accept: 'application/json'});
  applySessionHeaders(headers);
  let response: Response;
  try {
    response = await fetchWithTimeout(apiUrl('/api/session'), {
      method: 'GET',
      credentials: 'include',
      headers,
    });
  } catch {
    return classifySessionProbe(null, null);
  }
  if (response.ok) applyRenewedSessionFromHeaders(response.headers);
  const payload = await response.json().catch(() => null);
  return classifySessionProbe(response.status, payload);
}
export async function fetchSession(): Promise<SessionUser | null> {
  const authzPending = fetchAuthzMe().catch(() => null);
  const response = await fetchWithTimeout(apiUrl('/api/session'), {
    method: 'GET',
    credentials: 'include',
    headers: {Accept: 'application/json'},
  }).catch(() => null);
  if (!response || !response.ok) return null;
  applyRenewedSessionFromHeaders(response.headers);
  const payload = await response.json().catch(() => null);
  if (!payload || payload.authenticated === false) return null;
  const u = {...payload, ...(payload.user || {})};
  const base: SessionUser = {
    username: String(u.username || ''),
    uid: u.uid ? String(u.uid) : undefined,
    display_name: u.display_name,
    email: u.email,
    is_admin: !!u.is_admin,
    is_boss: !!u.is_boss,
    can_view_team: !!u.can_view_team,
    can_manage_team: !!u.can_manage_team,
    can_manage_people: !!u.can_manage_people,
    can_assign_to_all: !!u.can_assign_to_all,
    task_role: u.task_role,
    department: u.department,
    roles: arr(u.roles),
    viewer_scope_mode: u.viewer_scope_mode,
    scope_usernames: arr(u.scope_usernames),
    team_usernames: arr(u.team_usernames),
    managed_usernames: arr(u.managed_usernames),
    direct_reports: arr(u.direct_reports),
    people_scope_usernames: arr(u.people_scope_usernames),
    department_scope_usernames: arr(u.department_scope_usernames),
    department_tree_scope_usernames: arr(u.department_tree_scope_usernames),
    allowed_assignees: arr(u.allowed_assignees),
    can_create_tasks: !!u.can_create_tasks,
  };
  const authz = await authzPending;
  return applyAuthz(base, authz);
}
