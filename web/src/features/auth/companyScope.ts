export type CompanyScope = {
  username: string;
  companyId: string;
};
export function companyScopeOf(
  user?: {
    username?: string;
    company?: {
      id?: string;
    };
  } | null,
): CompanyScope {
  return {
    username: (user?.username || '').trim(),
    companyId: (user?.company?.id || '').trim(),
  };
}
export function shouldResetPeopleCaches(prev: CompanyScope | null, next: CompanyScope): boolean {
  if (!next.username) return false;
  if (!prev || !prev.username) return true;
  return prev.username !== next.username || prev.companyId !== next.companyId;
}
export const COMPANY_SCOPE_STORAGE_KEY = 'jclaw.auth.company-scope';
export function serializeScope(scope: CompanyScope): string {
  return `${scope.username}\u0000${scope.companyId}`;
}
export function parseScope(raw: string | null | undefined): CompanyScope | null {
  if (typeof raw !== 'string' || !raw) return null;
  const [username = '', companyId = ''] = raw.split('\u0000');
  if (!username) return null;
  return {username, companyId};
}
export const PEOPLE_CACHE_LOCAL_KEYS = ['jclaw.chat.recent-searches'];
export const PEOPLE_CACHE_QUERY_HEADS = [
  'colleagues',
  'chat-members',
  'member-names',
  'avatar-versions',
  'chat-channels',
  'chat-msgs',
];
