export type RecentKind = 'pr' | 'commit' | 'deployment';
export type RecentCandidate = {
  kind: RecentKind;
  repository: string;
  number?: number;
  sha?: string;
  title: string;
  url: string;
  at: string;
  author?: string;
};
export type RecentItem<C extends RecentCandidate = RecentCandidate> = {
  c: C;
  key: string;
  already: boolean;
};
export type RepoGroup = 'web' | 'backend' | 'mobile' | 'desktop' | 'release' | 'other';
const REPO_GROUP: Record<string, RepoGroup> = {
  'web-app': 'web',
  'api-server': 'backend',
  'jclaw-mobile-rn': 'mobile',
  'jclaw-desktop': 'desktop',
  'example-gitops': 'release',
};
export function repoGroup(repository: string): RepoGroup {
  return REPO_GROUP[(repository || '').toLowerCase()] || 'other';
}
export type RecentSection = 'pr' | 'release' | 'commit';
export function recentSection(c: RecentCandidate): RecentSection {
  if (c.kind === 'deployment' || repoGroup(c.repository) === 'release') return 'release';
  return c.kind === 'pr' ? 'pr' : 'commit';
}
const PREFIX =
  /^\s*(feat|fix|chore|docs|refactor|perf|test|tests|build|ci|style|revert|release|ops|hotfix)(\([^)]*\))?!?\s*[:：]\s*/i;
export function cleanTitle(title: string): string {
  const t = (title || '').trim();
  const stripped = t.replace(PREFIX, '').trim();
  return stripped || t;
}
export function candidateDay(at: string): string {
  const m = /^(\d{4}-\d{2}-\d{2})T[^]*\+09:00$/.exec((at || '').trim());
  return m ? m[1] : '';
}
export function candidateWhen(at: string): string {
  const m = /^\d{4}-(\d{2})-(\d{2})T(\d{2}:\d{2})/.exec((at || '').trim());
  return m ? `${m[1]}/${m[2]} ${m[3]}` : '';
}
export function hasCJK(s: string): boolean {
  return /[぀-ヿ㐀-鿿]/.test(s || '');
}
export type RecentFilter = {
  day: 'plan' | 'week';
  workDate: string;
  repo: 'all' | RepoGroup;
  query: string;
  translated?: Record<string, string>;
};
export function filterRecent<I extends RecentItem>(items: I[], f: RecentFilter): I[] {
  const q = f.query.trim().toLowerCase();
  return items.filter(({c, key}) => {
    if (f.day === 'plan' && (!f.workDate || candidateDay(c.at) !== f.workDate)) return false;
    if (f.repo !== 'all' && repoGroup(c.repository) !== f.repo) return false;
    if (q) {
      const hay = [
        c.title,
        cleanTitle(c.title),
        c.repository,
        c.number ? `#${c.number}` : '',
        c.sha || '',
        f.translated?.[key] || '',
      ]
        .join(' ')
        .toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}
export function groupRecent<I extends RecentItem>(items: I[]): Record<RecentSection, I[]> {
  const out: Record<RecentSection, I[]> = {pr: [], release: [], commit: []};
  for (const it of items) out[recentSection(it.c)].push(it);
  return out;
}
export const RECENT_PAGE_SIZE = 5;
export function pageOf<T>(
  list: T[],
  page: number,
  size = RECENT_PAGE_SIZE,
): {
  items: T[];
  page: number;
  pages: number;
} {
  const pages = Math.max(1, Math.ceil(list.length / size));
  const p = Math.min(Math.max(0, page), pages - 1);
  return {items: list.slice(p * size, p * size + size), page: p, pages};
}
export type RecentEmpty = 'no_date' | 'future' | 'none_today' | 'truncated' | 'no_match';
export function recentEmptyReason(
  f: RecentFilter,
  opts: {
    today: string;
    truncated?: boolean;
  },
): RecentEmpty {
  if (f.day === 'plan' && !f.workDate) return 'no_date';
  if (f.day === 'plan' && f.workDate > opts.today) return 'future';
  if (opts.truncated) return 'truncated';
  if (f.day === 'plan' && f.repo === 'all' && !f.query.trim()) return 'none_today';
  return 'no_match';
}
