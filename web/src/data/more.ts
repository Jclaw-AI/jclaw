import {useMemo} from 'react';
import {useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {categoryUnreadOf} from '../features/notifications/notifModel';
import {
  listNotifications,
  markAllNotificationsRead,
  markNotificationsRead,
  NotifItem,
  listResources,
  listResourceFolders,
  getNotificationSummary,
  NotifSummary,
} from '../shared/api/endpoints';
import {parseWithheld} from '../features/library/withheldDisplay';
export type ResType = 'article' | 'table' | 'file' | 'credential';
export type Visibility = 'inherit' | 'private' | 'team' | 'company' | 'public';
export type ResItem = {
  id: string;
  folder_id?: string;
  title: string;
  type: ResType;
  category: string;
  owner: string;
  summary: string;
  url: string;
  filename: string;
  hasSecret: boolean;
  visibility: Visibility;
  tags: string[];
  payload: Record<string, any>;
  acl?: {
    users?: string[];
    roles?: string[];
    groups?: string[];
    projects?: string[];
    public?: boolean;
  };
  effectiveAt: string;
  expiresAt: string;
  updatedAt: string;
  createdAt: string;
};
const RES_TYPES: ResType[] = ['article', 'table', 'file', 'credential'];
function asResType(v: any): ResType {
  return RES_TYPES.includes(v) ? v : 'article';
}
export function adaptRes(r: any): ResItem {
  const payload = (r?.payload && typeof r.payload === 'object' ? r.payload : {}) as Record<
    string,
    any
  >;
  const acl = (r?.acl && typeof r.acl === 'object' ? r.acl : undefined) as ResItem['acl'];
  const sharedWith = Array.isArray(payload.shared_with)
    ? payload.shared_with.map(String)
    : Array.isArray(acl?.users)
      ? acl.users.map(String)
      : [];
  const vis = ['inherit', 'private', 'team', 'company', 'public'].includes(r?.visibility)
    ? r.visibility
    : 'private';
  return {
    id: String(r?.id || ''),
    folder_id: String(r?.folder_id || payload?.folder_id || ''),
    title: String(r?.title || r?.filename || payload?.filename || '(无标题)'),
    type: asResType(r?.type),
    category: String(r?.category || ''),
    owner: String(r?.owner || ''),
    summary: String(r?.summary || ''),
    url: String(r?.url || r?.link || r?.source_url || payload?.source_url || ''),
    filename: String(r?.filename || payload?.filename || ''),
    hasSecret: !!r?.has_secret,
    visibility: vis as Visibility,
    tags: Array.isArray(r?.tags) ? r.tags.map(String) : [],
    payload: {...payload, shared_with: sharedWith},
    acl,
    effectiveAt: String(r?.effective_at || ''),
    expiresAt: String(r?.expires_at || ''),
    updatedAt: String(r?.updated_at || r?.last_update_at || r?.created_at || ''),
    createdAt: String(r?.created_at || ''),
  };
}
export function useLibrary(enabled: boolean, q = '') {
  const query = useQuery({
    queryKey: ['resources', q],
    queryFn: () => listResources(q),
    enabled,
    retry: 1,
  });
  const items: ResItem[] = useMemo(
    () => (((query.data as any)?.resources || []) as any[]).map(adaptRes),
    [query.data],
  );
  const withheld = useMemo(() => parseWithheld(query.data), [query.data]);
  return {
    live: enabled && query.isSuccess,
    loading: enabled && query.isLoading,
    error: enabled && query.isError,
    items,
    withheld,
    refetch: query.refetch,
  };
}
export type ResFolder = {
  id: string;
  name: string;
  parent_id: string;
  visibility: Visibility;
  owner: string;
};
export function useResourceFolders(enabled: boolean) {
  const query = useQuery({
    queryKey: ['resource-folders'],
    queryFn: () => listResourceFolders(),
    enabled,
    retry: 1,
  });
  const folders: ResFolder[] = (((query.data as any)?.folders || []) as any[])
    .map((f) => ({
      id: String(f?.id || ''),
      name: String(f?.name || ''),
      parent_id: String(f?.parent_id || ''),
      visibility: (['inherit', 'private', 'team', 'company', 'public'].includes(f?.visibility)
        ? f.visibility
        : 'private') as Visibility,
      owner: String(f?.owner || ''),
    }))
    .filter((f) => f.id);
  return {folders, loading: enabled && query.isLoading, refetch: query.refetch};
}
export function useNotifications(
  enabled: boolean,
  opts: {
    category?: string;
    lang?: string;
    view?: string;
  } = {},
) {
  const qc = useQueryClient();
  const category = opts.category && opts.category !== 'all' ? opts.category : '';
  const lang = opts.lang || '';
  const view = opts.view === 'todo' ? 'todo' : opts.view === 'unread' ? 'unread' : '';
  const query = useQuery({
    queryKey: ['notifications', category, lang, view],
    queryFn: () =>
      listNotifications('', view === 'unread', 30, category, lang, view === 'todo' ? 'todo' : ''),
    enabled,
    retry: 1,
    refetchInterval: enabled ? 60000 : false,
  });
  const data = query.data as any;
  const items: NotifItem[] = (data?.items || []) as NotifItem[];
  const markRead = useMutation({
    mutationFn: (ids: string[]) => markNotificationsRead(ids),
    onSuccess: () => qc.invalidateQueries({queryKey: ['notifications']}),
  });
  const markAll = useMutation({
    mutationFn: async (cat: string) => {
      const res = await markAllNotificationsRead(cat);
      if (res && res.error) throw new Error(String(res.error));
      return res;
    },
    onSuccess: () => {
      qc.invalidateQueries({queryKey: ['notifications']});
      qc.invalidateQueries({queryKey: ['notifications-summary']});
    },
  });
  return {
    live: enabled && query.isSuccess,
    loading: enabled && query.isLoading,
    error: enabled && query.isError && !query.data,
    items,
    unreadCount: Number(data?.unread_count || 0),
    categoryUnreadCount: categoryUnreadOf(data),
    nextCursor: String(data?.next_cursor || ''),
    hasFeed: enabled,
    markRead: (
      ids: string[],
      opts?: {
        onError?: () => void;
      },
    ) => markRead.mutate(ids, {onError: opts?.onError}),
    markAll: (cat = '') => markAll.mutate(cat),
    markingAll: markAll.isPending,
    refetch: () => {
      qc.invalidateQueries({queryKey: ['notifications']});
      qc.invalidateQueries({queryKey: ['notifications-summary']});
    },
  };
}
export function useNotificationSummary(enabled: boolean) {
  const query = useQuery({
    queryKey: ['notifications-summary'],
    queryFn: getNotificationSummary,
    enabled,
    retry: 1,
    refetchInterval: enabled ? 60000 : false,
  });
  const data = (query.data || {}) as NotifSummary;
  return {
    data: data.error ? ({} as NotifSummary) : data,
    loading: enabled && query.isLoading,
  };
}
