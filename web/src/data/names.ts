import {useMemo} from 'react';
import {useQuery} from '@tanstack/react-query';
import {listColleagues} from '../shared/api/endpoints';
import {useAuth} from '../features/auth/AuthProvider';
import {EMPLOYEES} from './seed';
export function useMemberName(): (u?: string) => string {
  const {demo, user} = useAuth();
  const q = useQuery({queryKey: ['colleagues'], queryFn: listColleagues, enabled: !demo, retry: 2});
  const map = useMemo(() => {
    const m: Record<string, string> = {};
    if (demo) {
      Object.values(EMPLOYEES).forEach((e) => {
        if (e.username) m[e.username.toLowerCase()] = e.display_name || e.username;
      });
      return m;
    }
    const members = ((q.data as any)?.members || []) as any[];
    members.forEach((x) => {
      const u = String(x?.username || '').toLowerCase();
      if (u) m[u] = x?.display_name || x?.username || u;
    });
    const meU = String(user?.username || '').toLowerCase();
    if (meU && user?.display_name) m[meU] = user.display_name;
    return m;
  }, [q.data, demo, user?.username, user?.display_name]);
  return useMemo(
    () => (u?: string) => {
      if (!u) return '';
      return map[u.toLowerCase()] || u;
    },
    [map],
  );
}
