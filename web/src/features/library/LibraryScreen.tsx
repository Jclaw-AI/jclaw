import React, {useEffect, useMemo, useRef, useState} from 'react';
import {
  ActivityIndicator,
  Linking,
  Modal,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {OPEN_RESOURCE_EVENT} from '../../shared/resourceLinks';
import {openExternalUrl} from '../../shared/openExternalUrl';
import {colors, radii, typography} from './theme';
import {Icon, IconName} from '../../components/Icon';
import {DateTimeField} from '../../components/DateTimeField';
import {Lightbox, LightboxItem} from '../../components/Lightbox';
import {AttachmentList} from '../../components/AttachmentList';
import {MarkdownPreview} from '../../components/MarkdownPreview';
import {useAuth} from '../auth/AuthProvider';
import {getDatasetPermissions, listResourceAudit} from '../../shared/api/endpoints';
import {ArticleEditorModal} from './ArticleEditor';
import {useI18n, t} from '../../i18n';
import {
  adaptRes,
  ResFolder,
  ResItem,
  ResType,
  Visibility,
  useLibrary,
  useResourceFolders,
} from '../../data/more';
import {canShowWithheld, withheldForType, withheldTotal} from './withheldDisplay';
import {
  createResource,
  updateResource,
  deleteResourceById,
  revealResource,
  createResourceFolder,
  deleteResourceFolder,
  patchResourceFolder,
  uploadFile,
  sendChatMessage,
  listChannels,
  listColleagues,
  getResourceById,
} from '../../shared/api/endpoints';
import {
  resourceVisibilityAccess,
  resourceVisibilityChoice,
  type ResourceVisibilityChoice,
} from './resourceVisibility';
const TYPE_META: Record<
  ResType,
  {
    labelKey: string;
    icon: IconName;
    tint: string;
  }
> = {
  article: {labelKey: 'lib.type.article', icon: 'pencil', tint: colors.blue},
  table: {labelKey: 'lib.type.table', icon: 'table', tint: colors.green},
  file: {labelKey: 'lib.type.file', icon: 'paperclip', tint: colors.orange},
  credential: {labelKey: 'lib.type.credential', icon: 'key', tint: colors.red},
};
const TYPE_ORDER: ResType[] = ['article', 'table', 'file', 'credential'];
const VIS_META: Record<
  ResourceVisibilityChoice,
  {
    labelKey: string;
    icon: IconName;
    descKey: string;
  }
> = {
  inherit: {labelKey: 'lib.vis.inherit', icon: 'folder', descKey: 'lib.vis.inheritDesc'},
  private: {labelKey: 'lib.vis.private', icon: 'shield', descKey: 'lib.vis.privateDesc'},
  owner_ceo: {labelKey: 'lib.vis.owner_ceo', icon: 'user', descKey: 'lib.vis.owner_ceoDesc'},
  team: {labelKey: 'lib.vis.team', icon: 'user', descKey: 'lib.vis.teamDesc'},
  company: {labelKey: 'lib.vis.company', icon: 'home', descKey: 'lib.vis.companyDesc'},
  public: {labelKey: 'lib.vis.public', icon: 'globe', descKey: 'lib.vis.publicDesc'},
};
const RESOURCE_VIS_ORDER: ResourceVisibilityChoice[] = [
  'private',
  'owner_ceo',
  'team',
  'company',
  'public',
];
const FOLDER_VIS_ORDER: Visibility[] = ['private', 'team', 'company', 'public'];
function resourceVisOptionsFor(inFolder: boolean): ResourceVisibilityChoice[] {
  return inFolder ? ['inherit', ...RESOURCE_VIS_ORDER] : RESOURCE_VIS_ORDER;
}
function folderVisOptionsFor(inFolder: boolean): Visibility[] {
  return inFolder ? ['inherit', ...FOLDER_VIS_ORDER] : FOLDER_VIS_ORDER;
}
type FolderNode = ResFolder & {
  children: FolderNode[];
  depth: number;
};
function buildFolderTree(folders: ResFolder[]): FolderNode[] {
  const byId = new Map<string, FolderNode>();
  folders.forEach((f) => byId.set(f.id, {...f, children: [], depth: 0}));
  const roots: FolderNode[] = [];
  byId.forEach((n) => {
    const p = n.parent_id ? byId.get(n.parent_id) : undefined;
    if (p) p.children.push(n);
    else roots.push(n);
  });
  const sortRec = (arr: FolderNode[], depth: number) => {
    arr.sort((a, b) => a.name.localeCompare(b.name));
    arr.forEach((n) => {
      n.depth = depth;
      sortRec(n.children, depth + 1);
    });
  };
  sortRec(roots, 0);
  return roots;
}
function FolderTree({
  folders,
  group,
  currentId,
  me,
  onSelect,
  onAddChild,
  onEditFolder,
  onDelFolder,
  canManageFolder,
}: {
  folders: ResFolder[];
  group: 'mine' | 'shared';
  me?: string;
  currentId: string;
  onSelect: (id: string) => void;
  onAddChild: (parentId: string) => void;
  onEditFolder: (f: ResFolder) => void;
  onDelFolder: (f: ResFolder) => void;
  canManageFolder: (f: ResFolder) => boolean;
}) {
  const tree = useMemo(() => buildFolderTree(folders), [folders]);
  const meLower = (me || '').toLowerCase();
  const roots = tree.filter(
    (n) => ((n.owner || '').toLowerCase() === meLower) === (group === 'mine'),
  );
  const showOwner = group === 'shared';
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set());
  const toggle = (id: string) =>
    setCollapsed((s) => {
      const n = new Set(s);
      if (n.has(id)) n.delete(id);
      else n.add(id);
      return n;
    });
  const [hoverId, setHoverId] = useState('');
  const rows: React.ReactNode[] = [];
  const walk = (nodes: FolderNode[]) => {
    nodes.forEach((n) => {
      const hasKids = n.children.length > 0;
      const isCol = collapsed.has(n.id);
      const on = currentId === n.id;
      const hot = on || hoverId === n.id;
      rows.push(
        <Pressable
          key={n.id}
          style={[
            styles.treeRow,
            on && styles.treeRowOn,
            !on && hoverId === n.id && styles.treeRowHover,
            {paddingLeft: 4 + n.depth * 14},
          ]}
          onPress={() => onSelect(n.id)}
          {...({
            onHoverIn: () => setHoverId(n.id),
            onHoverOut: () => setHoverId((h) => (h === n.id ? '' : h)),
          } as any)}
        >
          <Pressable
            hitSlop={4}
            onPress={(e) => {
              (e as any).stopPropagation?.();
              if (hasKids) toggle(n.id);
            }}
            style={styles.treeCaret}
          >
            {hasKids ? (
              <Icon name={isCol ? 'chevronRight' : 'chevronDown'} size={11} color={colors.muted} />
            ) : null}
          </Pressable>
          <Icon name="folder" size={13} color={on ? colors.brand : '#9DB4AD'} />
          <Text style={[styles.treeLabel, on && styles.treeLabelOn]} numberOfLines={1}>
            {n.name}
          </Text>
          {showOwner && n.owner ? (
            <Text style={styles.treeOwner} numberOfLines={1}>
              @{n.owner}
            </Text>
          ) : null}
          {hot && canManageFolder(n) ? (
            <View style={styles.treeActs}>
              <Pressable
                hitSlop={4}
                onPress={(e) => {
                  (e as any).stopPropagation?.();
                  onAddChild(n.id);
                }}
                style={styles.treeAct}
              >
                <Icon name="plus" size={12} color={colors.muted} />
              </Pressable>
              <Pressable
                hitSlop={4}
                onPress={(e) => {
                  (e as any).stopPropagation?.();
                  onEditFolder(n);
                }}
                style={styles.treeAct}
              >
                <Icon name="pencil" size={11} color={colors.muted} />
              </Pressable>
              <Pressable
                hitSlop={4}
                onPress={(e) => {
                  (e as any).stopPropagation?.();
                  onDelFolder(n);
                }}
                style={styles.treeAct}
              >
                <Icon name="close" size={11} color={colors.muted} />
              </Pressable>
            </View>
          ) : null}
        </Pressable>,
      );
      if (hasKids && !isCol) walk(n.children);
    });
  };
  walk(roots);
  return <View>{rows}</View>;
}
function fmtDate(iso: string) {
  return iso ? iso.slice(0, 10).replace(/-/g, '/').slice(5) : '';
}
type ExpiryKind = 'ok' | 'soon' | 'expired' | 'pending' | 'none';
function expiryOf(item: {effectiveAt?: string; expiresAt?: string}): {
  label: string;
  kind: ExpiryKind;
} {
  const now = Date.now();
  if (item.effectiveAt) {
    const te = Date.parse(item.effectiveAt);
    if (!Number.isNaN(te) && te > now) return {label: t('lib.expiryPending'), kind: 'pending'};
  }
  if (!item.expiresAt) return {label: '', kind: 'none'};
  const tx = Date.parse(item.expiresAt);
  if (Number.isNaN(tx)) return {label: '', kind: 'none'};
  const days = Math.ceil((tx - now) / 86400000);
  if (days < 0) return {label: t('lib.expiryExpired'), kind: 'expired'};
  if (days <= 7) return {label: t('lib.expirySoon', {days}), kind: 'soon'};
  return {label: t('lib.expiryOk'), kind: 'ok'};
}
const EXP_COLOR: Record<ExpiryKind, string> = {
  ok: colors.green,
  soon: colors.orange,
  expired: colors.red,
  pending: colors.muted,
  none: colors.muted,
};
export function pickFiles(multiple = false): Promise<File[]> {
  return new Promise((resolve) => {
    if (Platform.OS !== 'web' || typeof document === 'undefined') return resolve([]);
    const input = document.createElement('input');
    input.type = 'file';
    input.multiple = multiple;
    input.tabIndex = -1;
    input.setAttribute('aria-hidden', 'true');
    input.style.position = 'fixed';
    input.style.left = '-9999px';
    input.style.opacity = '0';
    let settled = false;
    let focusTimer: number | null = null;
    const finish = (files: File[]) => {
      if (settled) return;
      settled = true;
      if (focusTimer) window.clearTimeout(focusTimer);
      window.removeEventListener('focus', onWindowFocus, true);
      input.remove();
      resolve(files);
    };
    const onWindowFocus = () => {
      if (focusTimer) window.clearTimeout(focusTimer);
      focusTimer = window.setTimeout(() => finish(Array.from(input.files || [])), 500);
    };
    input.addEventListener('change', () => finish(Array.from(input.files || [])), {once: true});
    input.addEventListener('cancel', () => finish([]), {once: true});
    document.body.appendChild(input);
    window.setTimeout(() => window.addEventListener('focus', onWindowFocus, true), 0);
    try {
      input.click();
    } catch {
      finish([]);
    }
  });
}
function resourceLightboxItem(item: ResItem): LightboxItem | null {
  const p = item.payload || {};
  const fileId = String(p.file_id || '').trim();
  if (item.type !== 'file' || !fileId) return null;
  return {
    url: `/api/resources/files/${encodeURIComponent(fileId)}`,
    downloadUrl: `/api/resources/files/${encodeURIComponent(fileId)}?download=1`,
    name: String(p.filename || item.filename || item.title || ''),
    mime: String(p.mime_type || ''),
    resourceId: item.id,
  };
}
const DEMO_RES: ResItem[] = [
  {
    id: 'r1',
    title: 'フロントエンド規約 v3', // i18n-ignore
    type: 'article',
    category: 'doc',
    owner: 'chen',
    summary: 'コンポーネント命名 / コミット規約', // i18n-ignore
    url: 'https://example.com',
    filename: '',
    hasSecret: false,
    visibility: 'company',
    tags: ['規約'], // i18n-ignore
    payload: {format: 'markdown', content_md: '# 規約\n- 命名\n- コミット'}, // i18n-ignore
    effectiveAt: '',
    expiresAt: '',
    updatedAt: '2026-06-10',
    createdAt: '2026-06-01',
  },
  {
    id: 'r2',
    title: 'サーバー一覧', // i18n-ignore
    type: 'table',
    category: 'server',
    owner: 'wang',
    summary: '本番環境', // i18n-ignore
    url: '',
    filename: '',
    hasSecret: false,
    visibility: 'team',
    tags: [],
    payload: {
      columns: [
        {key: 'name', label: '名前', type: 'text'}, // i18n-ignore
        {key: 'ip', label: 'IP', type: 'text'},
      ],
      rows: [{name: 'core', ip: '203.0.113.10'}],
    },
    effectiveAt: '',
    expiresAt: '',
    updatedAt: '2026-06-12',
    createdAt: '2026-06-02',
  },
  {
    id: 'r3',
    title: '2026 契約書.pdf', // i18n-ignore
    type: 'file',
    category: 'doc',
    owner: 'wang',
    summary: 'PDF · 1.2MB',
    url: '',
    filename: '2026契約書.pdf', // i18n-ignore
    hasSecret: false,
    visibility: 'team',
    tags: [],
    payload: {file_id: 'fil_demo', filename: '2026契約書.pdf', mime_type: 'application/pdf'}, // i18n-ignore
    effectiveAt: '',
    expiresAt: '',
    updatedAt: '2026-06-09',
    createdAt: '2026-06-09',
  },
  {
    id: 'r4',
    title: 'OpenAI API キー',
    type: 'credential',
    category: 'api_key',
    owner: 'han',
    summary: 'svc-openai',
    url: '',
    filename: '',
    hasSecret: true,
    visibility: 'private',
    tags: ['キー'],
    payload: {username: 'svc-openai', login_url: 'https://platform.openai.com', notes: ''},
    effectiveAt: '',
    expiresAt: '2026-06-25',
    updatedAt: '2026-06-12',
    createdAt: '2026-06-03',
  },
];
export function LibraryScreen({
  me,
  myDept: _myDept,
  initialQuick = 'all',
}: {
  me: string;
  myDept?: string;
  initialQuick?: 'all' | 'mine' | 'shared' | 'expiring';
}) {
  const {t} = useI18n();
  const {demo, role} = useAuth();
  const qc = useQueryClient();
  const [q, setQ] = useState('');
  const [activeType, setActiveType] = useState<ResType | 'all'>('all');
  const permProbe = useQuery({
    queryKey: ['dataset-permissions'],
    queryFn: getDatasetPermissions,
    enabled: !demo,
    retry: 1,
    staleTime: 5 * 60000,
  });
  const isLibAdmin = permProbe.data?.can_create === true;
  const [tab, setTab] = useState<'pan' | 'vault'>('pan');
  const [quick, setQuick] = useState<'all' | 'mine' | 'shared' | 'expiring'>(initialQuick);
  useEffect(() => setQuick(initialQuick), [initialQuick]);
  const [sideCollapsed, setSideCollapsed] = useState(false);
  const lib = useLibrary(!demo, q);
  const all = demo ? DEMO_RES : lib.items;
  const foldersHook = useResourceFolders(!demo);
  const [folderId, setFolderId] = useState('');
  const [folderPath, setFolderPath] = useState<
    {
      id: string;
      name: string;
    }[]
  >([]);
  const [newFolderParent, setNewFolderParent] = useState<string | null>(null);
  const [delFolder, setDelFolder] = useState<ResFolder | null>(null);
  const [editFolder, setEditFolder] = useState<ResFolder | null>(null);
  const enterFolder = (f: {id: string; name: string}) => {
    setFolderPath((p) => [...p, f]);
    setFolderId(f.id);
    setActiveType('all');
  };
  const gotoCrumb = (idx: number) => {
    if (idx < 0) {
      setFolderPath([]);
      setFolderId('');
    } else {
      const np = folderPath.slice(0, idx + 1);
      setFolderPath(np);
      setFolderId(np[np.length - 1].id);
    }
    setActiveType('all');
  };
  const folderById = useMemo(() => {
    const m = new Map<string, ResFolder>();
    foldersHook.folders.forEach((f) => m.set(f.id, f));
    return m;
  }, [foldersHook.folders]);
  const selectFolder = (id: string) => {
    setActiveType('all');
    if (!id) {
      setFolderId('');
      setFolderPath([]);
      return;
    }
    const path: {
      id: string;
      name: string;
    }[] = [];
    const guard = new Set<string>();
    let cur: ResFolder | undefined = folderById.get(id);
    while (cur && !guard.has(cur.id)) {
      guard.add(cur.id);
      path.unshift({id: cur.id, name: cur.name});
      cur = cur.parent_id ? folderById.get(cur.parent_id) : undefined;
    }
    setFolderPath(path);
    setFolderId(id);
  };
  const treeShown = !q.trim() && foldersHook.folders.length > 0;
  const matchQ = (r: ResItem) =>
    !demo ||
    !q.trim() ||
    [r.title, r.summary, r.category, ...(r.tags || [])]
      .join(' ')
      .toLowerCase()
      .includes(q.trim().toLowerCase());
  const driveAll = all.filter((r) => r.type !== 'table' && r.type !== 'credential' && !r.hasSecret);
  const searched = driveAll.filter(matchQ);
  const searching = !!q.trim();
  const childFolders = searching
    ? []
    : foldersHook.folders.filter((f) => (f.parent_id || '') === folderId);
  const scoped =
    searching || !folderId ? searched : searched.filter((r) => (r.folder_id || '') === folderId);
  const showWithheld = canShowWithheld({searching, folderId});
  const withheldAll = showWithheld ? withheldTotal(lib.withheld) : 0;
  const counts = useMemo(() => {
    const c: Record<ResType, number> = {article: 0, table: 0, file: 0, credential: 0};
    scoped.forEach((r) => {
      c[r.type] = (c[r.type] || 0) + 1;
    });
    return c;
  }, [scoped]);
  const stat = useMemo(() => {
    let secret = 0,
      soon = 0,
      expired = 0;
    scoped.forEach((r) => {
      if (r.hasSecret) secret++;
      const k = expiryOf(r).kind;
      if (k === 'soon') soon++;
      else if (k === 'expired') expired++;
    });
    return {total: scoped.length, secret, soon, expired};
  }, [scoped]);
  const shown = useMemo(
    () =>
      scoped
        .filter((r) => activeType === 'all' || r.type === activeType)
        .filter((r) =>
          quick === 'all'
            ? true
            : quick === 'mine'
              ? !!me && r.owner === me
              : quick === 'shared'
                ? !!me && r.owner !== me
                : expiryOf(r).kind !== 'none',
        )
        .slice()
        .sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || '')),
    [scoped, activeType, quick, me],
  );
  const [detail, setDetail] = useState<ResItem | null>(null);
  const [lightbox, setLightbox] = useState<LightboxItem | null>(null);
  const [edit, setEdit] = useState<{
    type: ResType;
    record?: ResItem;
  } | null>(null);
  const [articleEd, setArticleEd] = useState<{
    record?: ResItem;
  } | null>(null);
  const [pickNewType, setPickNewType] = useState(false);
  const [importing, setImporting] = useState(false);
  const [initialImportFiles, setInitialImportFiles] = useState<File[]>([]);
  const [pageDragOver, setPageDragOver] = useState(false);
  const dragDepth = useRef(0);
  const beginImport = (files: File[] = []) => {
    setInitialImportFiles(files);
    setImporting(true);
  };
  useEffect(() => {
    if (Platform.OS !== 'web' || typeof window === 'undefined') return;
    const hasFiles = (event: DragEvent) =>
      Array.from(event.dataTransfer?.types || []).includes('Files') ||
      !!event.dataTransfer?.files?.length;
    const onPaste = (event: ClipboardEvent) => {
      if (importing) return;
      const active = document.activeElement as HTMLElement | null;
      const tag = String(active?.tagName || '').toLowerCase();
      if (tag === 'input' || tag === 'textarea' || active?.isContentEditable) return;
      const files = Array.from(event.clipboardData?.files || []);
      if (!files.length) return;
      event.preventDefault();
      beginImport(files);
    };
    const onDragEnter = (event: DragEvent) => {
      if (importing || !hasFiles(event)) return;
      event.preventDefault();
      dragDepth.current += 1;
      setPageDragOver(true);
    };
    const onDragOver = (event: DragEvent) => {
      if (importing || !hasFiles(event)) return;
      event.preventDefault();
    };
    const onDragLeave = (event: DragEvent) => {
      if (importing || !hasFiles(event)) return;
      dragDepth.current = Math.max(0, dragDepth.current - 1);
      if (dragDepth.current === 0) setPageDragOver(false);
    };
    const onDrop = (event: DragEvent) => {
      if (importing || !hasFiles(event)) return;
      event.preventDefault();
      dragDepth.current = 0;
      setPageDragOver(false);
      const dt = event.dataTransfer;
      const files = dt?.files ? (Array.from(dt.files) as File[]) : [];
      if (files.length) beginImport(files);
    };
    window.addEventListener('paste', onPaste);
    window.addEventListener('dragenter', onDragEnter);
    window.addEventListener('dragover', onDragOver);
    window.addEventListener('dragleave', onDragLeave);
    window.addEventListener('drop', onDrop);
    return () => {
      window.removeEventListener('paste', onPaste);
      window.removeEventListener('dragenter', onDragEnter);
      window.removeEventListener('dragover', onDragOver);
      window.removeEventListener('dragleave', onDragLeave);
      window.removeEventListener('drop', onDrop);
    };
  }, [importing]);
  const openResourceByIdRef = useRef<(id: string) => Promise<void>>(async () => {});
  const openResDone = useRef(false);
  const openResFetched = useRef(false);
  const [openLinkFailed, setOpenLinkFailed] = useState(false);
  useEffect(() => {
    if (openResDone.current || typeof window === 'undefined') return;
    const id = new URLSearchParams(window.location.search).get('open_resource');
    if (!id) return;
    const r = all.find((x) => x.id === id);
    if (!r) {
      if (openResFetched.current) return;
      openResFetched.current = true;
      openResourceByIdRef.current(id).then(
        () => {
          openResDone.current = true;
          const url = new URL(window.location.href);
          url.searchParams.delete('open_resource');
          window.history.replaceState({}, '', url.pathname + url.search + url.hash);
        },
        () => {
          openResDone.current = true;
          setOpenLinkFailed(true);
          const url = new URL(window.location.href);
          url.searchParams.delete('open_resource');
          window.history.replaceState({}, '', url.pathname + url.search + url.hash);
        },
      );
      return;
    }
    openResDone.current = true;
    setDetail(r);
    const url = new URL(window.location.href);
    url.searchParams.delete('open_resource');
    window.history.replaceState({}, '', url.pathname + url.search + url.hash);
  }, [all]);
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onOpen = (event: Event) => {
      const id = String((event as CustomEvent).detail || '');
      if (!id) return;
      openResDone.current = true;
      openResourceByIdRef.current(id).catch(() => setOpenLinkFailed(true));
      const url = new URL(window.location.href);
      url.searchParams.delete('open_resource');
      window.history.replaceState({}, '', url.pathname + url.search + url.hash);
    };
    window.addEventListener(OPEN_RESOURCE_EVENT, onOpen);
    return () => window.removeEventListener(OPEN_RESOURCE_EVENT, onOpen);
  }, []);
  const [reveal, setReveal] = useState<ResItem | null>(null);
  const [forward, setForward] = useState<ResItem | null>(null);
  const [confirmDel, setConfirmDel] = useState<ResItem | null>(null);
  const canManage = (r: ResItem) => demo || (!!me && r.owner === me) || role === 'boss';
  const refresh = () => {
    if (!demo) qc.invalidateQueries({queryKey: ['resources']});
  };
  const openResource = (item: ResItem) => {
    const preview = resourceLightboxItem(item);
    if (preview) setLightbox(preview);
    else setDetail(item);
  };
  const openResourceById = async (id: string) => {
    let item = all.find((resource) => resource.id === id);
    if (!item) {
      const response = await getResourceById(id);
      if (response.resource) item = adaptRes(response.resource);
    }
    if (!item?.id) throw new Error('resource not found');
    openResource(item);
  };
  openResourceByIdRef.current = openResourceById;
  return (
    <View style={styles.root}>
      {pageDragOver ? (
        <View pointerEvents="none" style={styles.pageDropOverlay}>
          <View style={styles.pageDropBadge}>
            <Icon name="upload" size={24} color={colors.brand} />
            <Text style={styles.pageDropText}>{t('lib.dropHere')}</Text>
          </View>
        </View>
      ) : null}
      {openLinkFailed ? (
        <Pressable style={styles.openLinkFailed} onPress={() => setOpenLinkFailed(false)}>
          <Icon name="alertTriangle" size={14} color={colors.orange} />
          <Text style={styles.openLinkFailedText}>{t('lib.openLinkFailed')}</Text>
          <Icon name="close" size={13} color={colors.muted} />
        </Pressable>
      ) : null}

      <View style={styles.headWrap}>
        <View style={styles.topbar}>
          <View style={styles.tabBar}>
            {(
              [
                ['pan', 'lib.tabPan'],
                ['vault', 'lib.tabVault'],
              ] as const
            ).map(([key, labelKey]) => (
              <Pressable
                key={key}
                style={[styles.tabBtn, tab === key && styles.tabBtnOn]}
                onPress={() => setTab(key)}
              >
                <Text style={[styles.tabText, tab === key && styles.tabTextOn]}>{t(labelKey)}</Text>
              </Pressable>
            ))}
          </View>
          <View style={{flex: 1}} />
          <View style={styles.searchBox}>
            <Icon name="search" size={15} color={colors.muted} />
            <TextInput
              style={styles.searchInput}
              placeholder={t('lib.searchPlaceholder')}
              placeholderTextColor={colors.muted}
              value={q}
              onChangeText={setQ}
            />
          </View>
        </View>
      </View>

      {tab === 'vault' ? (
        <VaultTab
          me={me}
          demo={demo}
          isAdmin={isLibAdmin}
          items={all.filter((r) => r.type === 'credential' || r.hasSecret).filter(matchQ)}
          onOpen={openResource}
          onAdd={() => setEdit({type: 'credential'})}
        />
      ) : (
        <View style={styles.cols}>
          {treeShown && sideCollapsed ? (
            <Pressable
              style={styles.sideRail}
              onPress={() => setSideCollapsed(false)}
              accessibilityLabel="expand"
            >
              <Icon name="chevronRight" size={14} color={colors.muted} />
            </Pressable>
          ) : null}
          {treeShown && !sideCollapsed ? (
            <ScrollView style={styles.treePane} contentContainerStyle={styles.treeInner}>
              <View style={{flexDirection: 'row', alignItems: 'center', gap: 2}}>
                <Pressable
                  style={[
                    styles.quickItem,
                    {flex: 1},
                    quick === 'all' && !folderId && styles.quickItemOn,
                  ]}
                  onPress={() => {
                    setQuick('all');
                    selectFolder('');
                  }}
                >
                  <Text
                    style={[styles.quickText, quick === 'all' && !folderId && styles.quickTextOn]}
                  >
                    🏠 {t('lib.allFolders')}
                  </Text>
                </Pressable>
                <Pressable
                  style={styles.sideCollapseBtn}
                  onPress={() => setSideCollapsed(true)}
                  accessibilityLabel="collapse"
                >
                  <Icon name="chevronLeft" size={13} color={colors.muted} />
                </Pressable>
              </View>

              <View style={styles.treeTitleRow}>
                <Text style={styles.treeTitle}>📁 {t('lib.myFolders')}</Text>
                <Pressable
                  hitSlop={6}
                  onPress={() => setNewFolderParent('')}
                  style={styles.treeAct}
                >
                  <Icon name="plus" size={13} color={colors.muted} />
                </Pressable>
              </View>
              <FolderTree
                folders={foldersHook.folders}
                group="mine"
                me={me}
                currentId={folderId}
                onSelect={(id) => {
                  setQuick('all');
                  selectFolder(id);
                }}
                onAddChild={(pid) => setNewFolderParent(pid)}
                onEditFolder={setEditFolder}
                onDelFolder={setDelFolder}
                canManageFolder={(f) => demo || f.owner === me || role === 'boss'}
              />

              <Pressable
                style={[styles.quickItem, quick === 'shared' && styles.quickItemOn, {marginTop: 8}]}
                onPress={() => {
                  setQuick('shared');
                  selectFolder('');
                }}
              >
                <Text style={[styles.quickText, quick === 'shared' && styles.quickTextOn]}>
                  🤝 {t('lib.quickShared')}
                </Text>
              </Pressable>

              <View style={styles.treeTitleRow}>
                <Text style={styles.treeTitle}>📂 {t('lib.sharedFolders')}</Text>
              </View>
              <FolderTree
                folders={foldersHook.folders}
                group="shared"
                me={me}
                currentId={folderId}
                onSelect={(id) => {
                  setQuick('all');
                  selectFolder(id);
                }}
                onAddChild={(pid) => setNewFolderParent(pid)}
                onEditFolder={setEditFolder}
                onDelFolder={setDelFolder}
                canManageFolder={(f) => demo || f.owner === me || role === 'boss'}
              />

              <Pressable
                style={[
                  styles.quickItem,
                  quick === 'expiring' && styles.quickItemOn,
                  {marginTop: 8},
                ]}
                onPress={() => {
                  setQuick('expiring');
                  selectFolder('');
                }}
              >
                <Text style={[styles.quickText, quick === 'expiring' && styles.quickTextOn]}>
                  ⏳ {t('lib.quickExpiring')}
                </Text>
                {stat.soon + stat.expired > 0 ? (
                  <View style={styles.quickBadge}>
                    <Text style={styles.quickBadgeText}>{stat.soon + stat.expired}</Text>
                  </View>
                ) : null}
              </Pressable>
            </ScrollView>
          ) : null}

          <ScrollView style={styles.content} contentContainerStyle={styles.inner}>
            {!searching ? (
              <>
                {folderPath.length ? (
                  <View style={styles.crumbRow}>
                    <Pressable onPress={() => gotoCrumb(-1)}>
                      <Text style={styles.crumbLink}>{t('nav.library')}</Text>
                    </Pressable>
                    {folderPath.map((f, i) => (
                      <React.Fragment key={f.id}>
                        <Text style={styles.crumbSep}>/</Text>
                        {i === folderPath.length - 1 ? (
                          <Text style={styles.crumbCur} numberOfLines={1}>
                            {f.name}
                          </Text>
                        ) : (
                          <Pressable onPress={() => gotoCrumb(i)}>
                            <Text style={styles.crumbLink} numberOfLines={1}>
                              {f.name}
                            </Text>
                          </Pressable>
                        )}
                      </React.Fragment>
                    ))}
                  </View>
                ) : null}
                {childFolders.length && !treeShown ? (
                  <View style={styles.folderGrid}>
                    {childFolders.map((f) => (
                      <Pressable
                        key={f.id}
                        style={styles.folderCard}
                        onPress={() => enterFolder({id: f.id, name: f.name})}
                      >
                        <Icon name="folder" size={17} color={colors.brand} />
                        <Text style={styles.folderName} numberOfLines={1}>
                          {f.name}
                        </Text>
                        {demo || f.owner === me || role === 'boss' ? (
                          <Pressable hitSlop={6} onPress={() => setDelFolder(f)}>
                            <Icon name="close" size={13} color={colors.muted} />
                          </Pressable>
                        ) : null}
                      </Pressable>
                    ))}
                  </View>
                ) : null}
              </>
            ) : null}

            <View style={styles.panToolbar}>
              <View style={{flex: 1}} />
              <Pressable style={styles.ghostBtn} onPress={() => setNewFolderParent(folderId)}>
                <Icon name="folder" size={15} color={colors.text2} />
                <Text style={styles.ghostBtnText}>
                  {folderId ? t('lib.newSubfolder') : t('lib.newFolder')}
                </Text>
              </Pressable>
              <Pressable style={styles.ghostBtn} onPress={() => setArticleEd({})}>
                <Icon name="pencil" size={14} color={colors.text2} />
                <Text style={styles.ghostBtnText}>{t('lib.newDoc')}</Text>
              </Pressable>
              <Pressable style={styles.newBtn} onPress={() => beginImport()}>
                <Icon name="upload" size={15} color="#fff" />
                <Text style={styles.newText}>{t('lib.uploadFiles')}</Text>
              </Pressable>
            </View>

            {!searching ? (
              <Pressable style={styles.dropBar} onPress={() => beginImport()}>
                <Icon name="upload" size={14} color={colors.brand} />
                <Text style={styles.dropBarText}>{t('lib.dropBar')}</Text>
              </Pressable>
            ) : null}

            <View style={styles.typeChips}>
              <Pressable
                style={[styles.typeChip, activeType === 'all' && styles.typeChipOn]}
                onPress={() => setActiveType('all')}
              >
                <Text style={[styles.typeChipText, activeType === 'all' && styles.typeChipTextOn]}>
                  {t('lib.statTotal')} · {stat.total}
                </Text>
                {withheldAll > 0 ? (
                  <Text style={styles.typeChipWithheld}>+{withheldAll}</Text>
                ) : null}
              </Pressable>
              {TYPE_ORDER.filter((ty) => ty !== 'credential' && ty !== 'table').map((ty) => {
                const m = TYPE_META[ty];
                const on = activeType === ty;
                const hidden = showWithheld ? withheldForType(lib.withheld, ty) : 0;
                return (
                  <Pressable
                    key={ty}
                    style={[styles.typeChip, on && styles.typeChipOn]}
                    onPress={() => setActiveType(on ? 'all' : ty)}
                  >
                    <Icon name={m.icon} size={13} color={on ? colors.brand : colors.text2} />
                    <Text style={[styles.typeChipText, on && styles.typeChipTextOn]}>
                      {t(m.labelKey)} · {counts[ty] || 0}
                    </Text>
                    {hidden > 0 ? <Text style={styles.typeChipWithheld}>+{hidden}</Text> : null}
                  </Pressable>
                );
              })}
            </View>

            {withheldAll > 0 ? (
              <Text style={styles.withheldHint}>{t('lib.withheldHint', {n: withheldAll})}</Text>
            ) : null}

            {
              <>
                <Text style={styles.listLabel}>
                  {t('lib.recentUpdated')}
                  {activeType !== 'all' ? ` · ${t(TYPE_META[activeType].labelKey)}` : ''}
                </Text>
                {!demo && lib.loading ? (
                  <ActivityIndicator color={colors.brand} style={{marginTop: 40}} />
                ) : shown.length === 0 ? (
                  <Text style={styles.empty}>
                    {withheldAll > 0
                      ? t('lib.emptyAllWithheld', {n: withheldAll})
                      : q
                        ? t('lib.emptyNoMatch')
                        : lib.error
                          ? t('lib.emptyUnauthorized')
                          : t('lib.emptyNone')}
                  </Text>
                ) : (
                  <View style={styles.list}>
                    <View style={styles.listHead}>
                      <Text style={[styles.listHeadCell, {flex: 1}]}>{t('lib.colName')}</Text>
                      <Text style={[styles.listHeadCell, styles.colSize]}>{t('lib.colSize')}</Text>
                      <Text style={[styles.listHeadCell, styles.colOwner]}>
                        {t('lib.colOwner')}
                      </Text>
                      <Text style={[styles.listHeadCell, styles.colVis]}>
                        {t('lib.colVisibility')}
                      </Text>
                      <Text style={[styles.listHeadCell, styles.colDate]}>
                        {t('lib.colUpdated')}
                      </Text>
                      <View style={{width: 22}} />
                    </View>
                    {shown.map((r) => (
                      <ResRow
                        key={r.id}
                        item={r}
                        onOpen={() => openResource(r)}
                        onDetails={() => setDetail(r)}
                      />
                    ))}
                  </View>
                )}
              </>
            }
          </ScrollView>
        </View>
      )}

      {detail ? (
        <DetailModal
          item={detail}
          canManage={canManage(detail)}
          demo={demo}
          folders={foldersHook.folders}
          onClose={() => setDetail(null)}
          onEdit={() => {
            if (detail.type === 'article') setArticleEd({record: detail});
            else setEdit({type: detail.type, record: detail});
            setDetail(null);
          }}
          onDelete={() => {
            setConfirmDel(detail);
          }}
          onForward={() => setForward(detail)}
          onReveal={() => setReveal(detail)}
          onChangedVisibility={refresh}
        />
      ) : null}
      {lightbox ? <Lightbox item={lightbox} onClose={() => setLightbox(null)} /> : null}
      {edit ? (
        <EditModal
          demo={demo}
          me={me}
          type={edit.type}
          record={edit.record}
          folderId={edit.record ? undefined : folderId}
          onClose={() => setEdit(null)}
          onSaved={() => {
            setEdit(null);
            refresh();
          }}
        />
      ) : null}
      {articleEd ? (
        <ArticleEditorModal
          demo={demo}
          me={me}
          record={articleEd.record}
          folderId={articleEd.record ? undefined : folderId}
          onClose={() => setArticleEd(null)}
          onSaved={() => {
            setArticleEd(null);
            refresh();
          }}
        />
      ) : null}
      {importing ? (
        <ImportModal
          demo={demo}
          folderId={folderId}
          initialFiles={initialImportFiles}
          onClose={() => {
            setImporting(false);
            setInitialImportFiles([]);
          }}
          onChanged={refresh}
          onDone={() => {
            setImporting(false);
            setInitialImportFiles([]);
            refresh();
          }}
        />
      ) : null}
      {reveal ? <RevealModal res={reveal} onClose={() => setReveal(null)} /> : null}
      {forward ? (
        <ForwardModal item={forward} demo={demo} me={me} onClose={() => setForward(null)} />
      ) : null}
      {confirmDel ? (
        <ConfirmModal
          title={t('lib.deleteTitle')}
          body={`${t('lib.deleteConfirm', {title: confirmDel.title})}${confirmDel.type === 'credential' ? t('lib.deleteCredHint') : t('lib.deleteIrreversible')}`}
          danger
          demo={demo}
          onCancel={() => setConfirmDel(null)}
          onConfirm={async () => {
            if (!demo) await deleteResourceById(confirmDel.id);
            setConfirmDel(null);
            setDetail(null);
            refresh();
          }}
        />
      ) : null}
      {newFolderParent !== null ? (
        <NewFolderModal
          demo={demo}
          parentId={newFolderParent}
          onClose={() => setNewFolderParent(null)}
          onDone={() => {
            setNewFolderParent(null);
            if (!demo) qc.invalidateQueries({queryKey: ['resource-folders']});
          }}
        />
      ) : null}
      {editFolder ? (
        <EditFolderModal
          demo={demo}
          folder={editFolder}
          onClose={() => setEditFolder(null)}
          onDone={() => {
            setEditFolder(null);
            if (!demo) {
              qc.invalidateQueries({queryKey: ['resource-folders']});
              qc.invalidateQueries({queryKey: ['resources']});
            }
          }}
        />
      ) : null}
      {delFolder ? (
        <ConfirmModal
          title={t('lib.deleteFolderTitle')}
          body={t('lib.deleteFolderConfirm', {name: delFolder.name})}
          danger
          demo={demo}
          onCancel={() => setDelFolder(null)}
          onConfirm={async () => {
            if (!demo) {
              await deleteResourceFolder(delFolder.id);
              qc.invalidateQueries({queryKey: ['resource-folders']});
            }
            setDelFolder(null);
          }}
        />
      ) : null}
    </View>
  );
}
function VaultTab({
  me,
  demo,
  isAdmin,
  items,
  onOpen,
  onAdd,
}: {
  me: string;
  demo: boolean;
  isAdmin: boolean;
  items: ResItem[];
  onOpen: (r: ResItem) => void;
  onAdd: () => void;
}) {
  const [vf, setVf] = useState<'all' | 'mine' | 'shared' | 'expiring'>('all');
  const [collapsed, setCollapsed] = useState(false);
  const [auditOpen, setAuditOpen] = useState(false);
  const auditQ = useQuery({
    queryKey: ['resource-audit'],
    queryFn: () => listResourceAudit(300),
    enabled: !demo && isAdmin,
    retry: 1,
    staleTime: 60000,
  });
  const revealThisMonth = useMemo(() => {
    const events = (auditQ.data?.events || []) as any[];
    const month = new Date().toISOString().slice(0, 7);
    return events.filter(
      (e) =>
        String(e?.type || '').includes('reveal') &&
        String(e?.at || e?.ts || '').slice(0, 7) === month,
    ).length;
  }, [auditQ.data]);
  const stats = useMemo(() => {
    let soon = 0,
      mine = 0;
    items.forEach((r) => {
      const k = expiryOf(r).kind;
      if (k === 'soon' || k === 'expired') soon++;
      if ((r.visibility || 'private') === 'private') mine++;
    });
    return {total: items.length, mine, soon};
  }, [items]);
  const shown = items.filter((r) =>
    vf === 'all'
      ? true
      : vf === 'mine'
        ? !!me && r.owner === me
        : vf === 'shared'
          ? !!me && r.owner !== me
          : expiryOf(r).kind !== 'none',
  );
  return (
    <View style={styles.cols}>
      {collapsed ? (
        <Pressable style={styles.sideRail} onPress={() => setCollapsed(false)}>
          <Icon name="chevronRight" size={14} color={colors.muted} />
        </Pressable>
      ) : (
        <ScrollView style={styles.treePane} contentContainerStyle={styles.treeInner}>
          <Pressable style={styles.sideCollapseBtn} onPress={() => setCollapsed(true)}>
            <Icon name="chevronLeft" size={13} color={colors.muted} />
          </Pressable>
          {(
            [
              ['all', t('lib.vaultAll')],
              ['mine', t('lib.vaultByMe')],
              ['shared', t('lib.quickShared')],
              ['expiring', t('lib.quickExpiring')],
            ] as const
          ).map(([key, label]) => (
            <Pressable
              key={key}
              style={[styles.quickItem, vf === key && styles.quickItemOn]}
              onPress={() => setVf(key)}
            >
              <Text style={[styles.quickText, vf === key && styles.quickTextOn]}>{label}</Text>
              {key === 'expiring' && stats.soon > 0 ? (
                <View style={styles.quickBadge}>
                  <Text style={styles.quickBadgeText}>{stats.soon}</Text>
                </View>
              ) : null}
            </Pressable>
          ))}
          <Text style={styles.spaceLabel}>{t('lib.vaultActions')}</Text>
          <Pressable style={styles.quickItem} onPress={onAdd}>
            <Text style={styles.quickText}>＋ {t('lib.vaultAdd')}</Text>
          </Pressable>
          {isAdmin ? (
            <Pressable style={styles.quickItem} onPress={() => setAuditOpen(true)}>
              <Text style={styles.quickText}>🧾 {t('lib.vaultAudit')}</Text>
            </Pressable>
          ) : null}
        </ScrollView>
      )}
      <ScrollView style={styles.content} contentContainerStyle={styles.inner}>
        <View style={styles.vaultStats}>
          {(
            [
              [String(stats.total), t('lib.vaultTotal'), false],
              [String(stats.mine), t('lib.vaultMine'), false],
              [String(stats.soon), t('lib.vaultExpiring'), stats.soon > 0],
              ...(isAdmin
                ? [[String(revealThisMonth), t('lib.vaultReveals'), false] as const]
                : []),
            ] as const
          ).map(([n, l, warn]) => (
            <View key={l} style={styles.vaultStat}>
              <Text style={[styles.vaultStatNum, warn ? {color: colors.orange} : null]}>{n}</Text>
              <Text style={styles.vaultStatLabel}>{l}</Text>
            </View>
          ))}
        </View>
        {shown.length === 0 ? (
          <Text style={styles.empty}>{t('lib.vaultEmpty')}</Text>
        ) : (
          <View style={styles.vaultGrid}>
            {shown.map((r) => {
              const exp = expiryOf(r);
              const login = String(
                (r.payload as any)?.login_url || (r.payload as any)?.username || r.summary || '',
              );
              return (
                <Pressable key={r.id} style={styles.vaultCard} onPress={() => onOpen(r)}>
                  <View style={styles.vaultCardTop}>
                    <View style={styles.vaultLock}>
                      <Icon name="key" size={13} color={colors.red} />
                    </View>
                    <Text style={styles.vaultCardTitle} numberOfLines={1}>
                      {r.title}
                    </Text>
                  </View>
                  {login ? (
                    <Text style={styles.vaultCardMeta} numberOfLines={1}>
                      {login}
                    </Text>
                  ) : null}
                  <View style={styles.vaultCardBadges}>
                    {exp.kind !== 'none' ? (
                      <View style={[styles.badge, {backgroundColor: EXP_COLOR[exp.kind] + '1a'}]}>
                        <Text style={[styles.badgeText, {color: EXP_COLOR[exp.kind]}]}>
                          {exp.label}
                        </Text>
                      </View>
                    ) : (
                      <View style={[styles.badge, {backgroundColor: colors.surface2}]}>
                        <Text style={[styles.badgeText, {color: colors.muted}]}>
                          {t('lib.vaultOk')}
                        </Text>
                      </View>
                    )}
                    <View style={[styles.badge, {backgroundColor: colors.surface2}]}>
                      <Text style={[styles.badgeText, {color: colors.muted}]}>
                        {t(`lib.vis.${resourceVisibilityChoice(r)}`)}
                      </Text>
                    </View>
                    {r.owner ? <Text style={styles.vaultCardOwner}>@{r.owner}</Text> : null}
                  </View>
                </Pressable>
              );
            })}
          </View>
        )}
      </ScrollView>
      {auditOpen ? (
        <Modal visible transparent animationType="fade" onRequestClose={() => setAuditOpen(false)}>
          <Pressable style={styles.backdrop} onPress={() => setAuditOpen(false)}>
            <Pressable style={styles.auditSheet} onPress={(e) => (e as any).stopPropagation?.()}>
              <Text style={styles.vaultCardTitle}>{t('lib.vaultAudit')}</Text>
              <ScrollView style={{maxHeight: 420}}>
                {((auditQ.data?.events || []) as any[]).slice(0, 100).map((e, i) => (
                  <Text
                    key={i}
                    style={{fontSize: 12, color: colors.text2, paddingVertical: 3}}
                    numberOfLines={2}
                  >
                    {String(e?.at || e?.ts || '')
                      .slice(0, 16)
                      .replace('T', ' ')}{' '}
                    · {String(e?.type || '')} · @{String(e?.by || e?.viewer || '')} ·{' '}
                    {String(e?.resource_id || '').slice(0, 10)}
                  </Text>
                ))}
              </ScrollView>
            </Pressable>
          </Pressable>
        </Modal>
      ) : null}
    </View>
  );
}
function ResRow({
  item,
  onOpen,
  onDetails,
}: {
  item: ResItem;
  onOpen: () => void;
  onDetails: () => void;
}) {
  const m = TYPE_META[item.type];
  const exp = expiryOf(item);
  const previewable = !!resourceLightboxItem(item);
  const size = Number((item.payload as any)?.size || 0);
  return (
    <Pressable
      style={styles.row}
      onPress={onOpen}
      accessibilityLabel={previewable ? t('lib.preview') : t('lib.viewDetails')}
    >
      <View style={[styles.rowIcon, {backgroundColor: m.tint + '18'}]}>
        <Icon name={m.icon} size={17} color={m.tint} />
      </View>
      <View style={{flex: 1, minWidth: 0}}>
        <View style={styles.rowTitleLine}>
          <Text style={styles.rowTitle} numberOfLines={1}>
            {item.title}
          </Text>
          {item.hasSecret ? <Icon name="key" size={11} color={colors.muted} /> : null}
          {exp.kind !== 'none' ? (
            <View style={[styles.badge, {backgroundColor: EXP_COLOR[exp.kind] + '1a'}]}>
              <Text style={[styles.badgeText, {color: EXP_COLOR[exp.kind]}]}>{exp.label}</Text>
            </View>
          ) : null}
        </View>
        {item.summary ? (
          <Text style={styles.rowSub} numberOfLines={1}>
            {item.summary}
          </Text>
        ) : null}
      </View>
      <Text style={[styles.rowCell, styles.colSize]}>{size ? formatBytes(size) : '—'}</Text>
      <Text style={[styles.rowCell, styles.colOwner]} numberOfLines={1}>
        {item.owner ? `@${item.owner}` : '—'}
      </Text>
      <Text style={[styles.rowCell, styles.colVis]} numberOfLines={1}>
        {t(`lib.vis.${resourceVisibilityChoice(item)}`)}
      </Text>
      <Text style={[styles.rowCell, styles.colDate]}>{fmtDate(item.updatedAt)}</Text>
      <Pressable
        style={styles.rowDetails}
        accessibilityLabel={t('lib.viewDetails')}
        onPress={(e) => {
          (e as any).stopPropagation?.();
          onDetails();
        }}
      >
        <Icon name="chevronRight" size={15} color={colors.muted} />
      </Pressable>
    </Pressable>
  );
}
function DetailModal({
  item,
  canManage,
  demo,
  folders,
  onClose,
  onEdit,
  onDelete,
  onForward,
  onReveal,
  onChangedVisibility,
}: {
  item: ResItem;
  canManage: boolean;
  demo: boolean;
  folders: ResFolder[];
  onClose: () => void;
  onEdit: () => void;
  onDelete: () => void;
  onForward: () => void;
  onReveal: () => void;
  onChangedVisibility: () => void;
}) {
  const m = TYPE_META[item.type];
  const exp = expiryOf(item);
  const [vis, setVis] = useState<ResourceVisibilityChoice>(() => resourceVisibilityChoice(item));
  const [visOpen, setVisOpen] = useState(false);
  const [folderId, setFolderId] = useState(item.folder_id || '');
  const [folderOpen, setFolderOpen] = useState(false);
  const [lightbox, setLightbox] = useState<LightboxItem | null>(null);
  const p = item.payload || {};
  async function changeVis(v: ResourceVisibilityChoice) {
    setVis(v);
    setVisOpen(false);
    if (!demo && v !== vis) {
      await updateResource(item.id, resourceVisibilityAccess(v));
      onChangedVisibility();
    }
  }
  const folderName = folderId
    ? folders.find((f) => f.id === folderId)?.name || t('lib.folders')
    : t('lib.allFolders');
  const folderOptions = useMemo(() => {
    const tree = buildFolderTree(folders);
    const out: {
      id: string;
      name: string;
      depth: number;
    }[] = [];
    const walk = (ns: FolderNode[]) =>
      ns.forEach((n) => {
        out.push({id: n.id, name: n.name, depth: n.depth});
        walk(n.children);
      });
    walk(tree);
    return out;
  }, [folders]);
  async function moveTo(id: string) {
    setFolderOpen(false);
    if (id === folderId) return;
    setFolderId(id);
    if (!demo) {
      await updateResource(item.id, {folder_id: id});
      onChangedVisibility();
    }
  }
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose}>
        <Pressable style={styles.sheet} onPress={(e) => (e as any).stopPropagation?.()}>
          <View style={styles.dHead}>
            <View style={[styles.dIcon, {backgroundColor: m.tint + '18'}]}>
              <Icon name={m.icon} size={20} color={m.tint} />
            </View>
            <View style={{flex: 1, minWidth: 0}}>
              <Text style={styles.dTitle} numberOfLines={2}>
                {item.title}
              </Text>
              <Text style={styles.dMeta}>
                {t(m.labelKey)}
                {item.owner ? ` · @${item.owner}` : ''}
                {item.updatedAt ? ` · ${fmtDate(item.updatedAt)}` : ''}
              </Text>
            </View>
            <Pressable style={styles.iconBtn} onPress={onForward}>
              <Icon name="send" size={16} color={colors.text2} />
            </Pressable>
            {canManage ? (
              <Pressable style={styles.iconBtn} onPress={onEdit}>
                <Icon name="pencil" size={16} color={colors.text2} />
              </Pressable>
            ) : null}
            {canManage ? (
              <Pressable style={styles.iconBtn} onPress={onDelete}>
                <Icon name="trash" size={16} color={colors.red} />
              </Pressable>
            ) : null}
            <Pressable
              style={styles.iconBtn}
              onPress={onClose}
              accessibilityLabel={t('common.close')}
            >
              <Icon name="close" size={16} color={colors.text2} />
            </Pressable>
          </View>

          <View style={styles.chipRow}>
            <Pressable
              style={[styles.chip, {backgroundColor: colors.blue + '14'}]}
              onPress={() => canManage && setVisOpen((v) => !v)}
            >
              <Icon name={VIS_META[vis].icon} size={12} color={colors.blue} />
              <Text style={[styles.chipText, {color: colors.blue}]}>
                {t(VIS_META[vis].labelKey)}
                {canManage ? ` · ${t('lib.visChange')}` : ''}
              </Text>
            </Pressable>
            {canManage ? (
              <Pressable
                style={[styles.chip, {backgroundColor: colors.surface2}]}
                onPress={() => setFolderOpen((v) => !v)}
              >
                <Icon name="folder" size={12} color={colors.text2} />
                <Text style={[styles.chipText, {color: colors.text2}]} numberOfLines={1}>
                  {folderName} · {t('lib.moveTo')}
                </Text>
              </Pressable>
            ) : null}
            {exp.kind !== 'none' ? (
              <View style={[styles.chip, {backgroundColor: EXP_COLOR[exp.kind] + '1a'}]}>
                <Text style={[styles.chipText, {color: EXP_COLOR[exp.kind]}]}>{exp.label}</Text>
              </View>
            ) : null}
            {Array.isArray(p.shared_with) && p.shared_with.length ? (
              <View style={[styles.chip, {backgroundColor: colors.surface2}]}>
                <Icon name="user" size={11} color={colors.text2} />
                <Text style={[styles.chipText, {color: colors.text2}]}>
                  {t('lib.sharedWithCount', {count: p.shared_with.length})}
                </Text>
              </View>
            ) : null}
            {(item.tags || []).map((t) => (
              <View key={t} style={[styles.chip, {backgroundColor: colors.surface2}]}>
                <Text style={[styles.chipText, {color: colors.text2}]}>#{t}</Text>
              </View>
            ))}
          </View>
          {visOpen ? (
            <View style={styles.visMenu}>
              {resourceVisOptionsFor(!!item.folder_id || vis === 'inherit').map((v) => (
                <Pressable key={v} style={styles.visOpt} onPress={() => changeVis(v)}>
                  <Icon
                    name={VIS_META[v].icon}
                    size={14}
                    color={v === vis ? colors.brand : colors.text2}
                  />
                  <Text
                    style={[
                      styles.visOptText,
                      v === vis && {color: colors.brand, fontWeight: typography.weight.medium},
                    ]}
                  >
                    {t(VIS_META[v].labelKey)}
                  </Text>
                  <Text style={styles.visOptDesc}>{t(VIS_META[v].descKey)}</Text>
                </Pressable>
              ))}
            </View>
          ) : null}
          {folderOpen ? (
            <ScrollView style={[styles.visMenu, {maxHeight: 220}]}>
              <Pressable style={styles.visOpt} onPress={() => moveTo('')}>
                <Icon name="home" size={14} color={folderId === '' ? colors.brand : colors.text2} />
                <Text
                  style={[
                    styles.visOptText,
                    folderId === '' && {color: colors.brand, fontWeight: typography.weight.medium},
                  ]}
                >
                  {t('lib.allFolders')}
                </Text>
              </Pressable>
              {folderOptions.map((f) => (
                <Pressable
                  key={f.id}
                  style={[styles.visOpt, {paddingLeft: 12 + f.depth * 16}]}
                  onPress={() => moveTo(f.id)}
                >
                  <Icon
                    name="folder"
                    size={14}
                    color={folderId === f.id ? colors.brand : colors.text2}
                  />
                  <Text
                    style={[
                      styles.visOptText,
                      folderId === f.id && {
                        color: colors.brand,
                        fontWeight: typography.weight.medium,
                      },
                    ]}
                    numberOfLines={1}
                  >
                    {f.name}
                  </Text>
                </Pressable>
              ))}
            </ScrollView>
          ) : null}

          <ScrollView
            style={{maxHeight: 360}}
            contentContainerStyle={{gap: 12, paddingVertical: 4}}
          >
            {item.summary ? <Text style={styles.dSummary}>{item.summary}</Text> : null}

            {item.type === 'article' ? (
              <>
                <View style={styles.mdBox}>
                  <MarkdownPreview
                    content={String(p.content_md || p.content || '')}
                    emptyText={t('lib.noContent')}
                  />
                </View>
                {item.url ? (
                  <Pressable style={styles.linkBtn} onPress={() => openExternalUrl(item.url)}>
                    <Icon name="externalLink" size={14} color={colors.brand} />
                    <Text style={styles.linkBtnText}>{t('lib.openSourceLink')}</Text>
                  </Pressable>
                ) : null}
              </>
            ) : null}

            {item.type === 'table' ? (
              <TableView columns={p.columns || []} rows={p.rows || []} />
            ) : null}

            {item.type === 'file' ? (
              <Pressable
                style={styles.fileCard}
                disabled={!p.file_id}
                accessibilityLabel={t('lib.preview')}
                onPress={() => {
                  const preview = resourceLightboxItem(item);
                  if (preview) setLightbox(preview);
                }}
              >
                <Icon name="paperclip" size={20} color={colors.orange} />
                <View style={{flex: 1, minWidth: 0}}>
                  <Text style={styles.fileName} numberOfLines={1}>
                    {p.filename || item.filename || t('lib.attachment')}
                  </Text>
                  <Text style={styles.fileMeta}>{p.mime_type || ''}</Text>
                </View>
                {p.file_id ? (
                  <>
                    <Icon name="eye" size={16} color={colors.brand} />
                    <Pressable
                      style={styles.smallBtn}
                      onPress={(e) => {
                        (e as any).stopPropagation?.();
                        Linking.openURL(
                          `/api/resources/files/${encodeURIComponent(String(p.file_id))}?download=1`,
                        ).catch(() => {});
                      }}
                    >
                      <Icon name="download" size={14} color={colors.text2} />
                      <Text style={styles.smallBtnText}>{t('lib.download')}</Text>
                    </Pressable>
                  </>
                ) : null}
              </Pressable>
            ) : null}

            {item.type === 'credential' ? (
              <>
                <View style={styles.kvBox}>
                  {p.username ? <KV k={t('lib.fieldAccount')} v={String(p.username)} /> : null}
                  {p.login_url ? (
                    <KV k={t('lib.fieldLoginUrl')} v={String(p.login_url)} link />
                  ) : null}
                  {p.notes ? <KV k={t('lib.fieldNotes')} v={String(p.notes)} /> : null}
                  <KV k={t('lib.fieldSecret')} v={t('lib.secretMasked')} />
                </View>
                {item.hasSecret && !demo ? (
                  <Pressable style={styles.revealBtn} onPress={onReveal}>
                    <Icon name="eye" size={16} color="#fff" />
                    <Text style={styles.revealBtnText}>{t('lib.revealSecretBtn')}</Text>
                  </Pressable>
                ) : null}
              </>
            ) : null}
          </ScrollView>
        </Pressable>
      </Pressable>
      {lightbox ? <Lightbox item={lightbox} onClose={() => setLightbox(null)} /> : null}
    </Modal>
  );
}
function KV({k, v, link}: {k: string; v: string; link?: boolean}) {
  return (
    <View style={styles.kvRow}>
      <Text style={styles.kvK}>{k}</Text>
      {link ? (
        <Pressable onPress={() => openExternalUrl(v)}>
          <Text style={[styles.kvV, {color: colors.brand}]} numberOfLines={1}>
            {v}
          </Text>
        </Pressable>
      ) : (
        <Text style={styles.kvV} numberOfLines={2} selectable>
          {v}
        </Text>
      )}
    </View>
  );
}
function TableView({columns, rows}: {columns: any[]; rows: any[]}) {
  if (!columns.length) return <Text style={styles.dMeta}>{t('lib.noTableSchema')}</Text>;
  return (
    <ScrollView horizontal showsHorizontalScrollIndicator={false}>
      <View>
        <View style={[styles.tr, styles.trHead]}>
          {columns.map((c: any) => (
            <Text key={c.key} style={[styles.td, styles.thh]}>
              {c.label || c.key}
            </Text>
          ))}
        </View>
        {rows.map((r: any, i: number) => (
          <View key={i} style={styles.tr}>
            {columns.map((c: any) => (
              <Text key={c.key} style={styles.td} numberOfLines={1}>
                {String(r?.[c.key] ?? '')}
              </Text>
            ))}
          </View>
        ))}
      </View>
    </ScrollView>
  );
}
function TypePickModal({onPick, onClose}: {onPick: (t: ResType) => void; onClose: () => void}) {
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose}>
        <Pressable
          style={[styles.sheet, {width: 460}]}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <Text style={styles.dTitle}>{t('lib.addResource')}</Text>
          <Text style={styles.dMeta}>{t('lib.pickType')}</Text>
          <View style={styles.typeGrid}>
            {TYPE_ORDER.map((ty) => {
              const m = TYPE_META[ty];
              return (
                <Pressable key={ty} style={styles.typePick} onPress={() => onPick(ty)}>
                  <View style={[styles.dIcon, {backgroundColor: m.tint + '18'}]}>
                    <Icon name={m.icon} size={20} color={m.tint} />
                  </View>
                  <Text style={styles.typePickText}>{t(m.labelKey)}</Text>
                </Pressable>
              );
            })}
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function EditModal({
  demo,
  me,
  type,
  record,
  folderId,
  onClose,
  onSaved,
}: {
  demo: boolean;
  me?: string;
  type: ResType;
  record?: ResItem;
  folderId?: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const m = TYPE_META[type];
  const p0 = record?.payload || {};
  const [title, setTitle] = useState(record?.title || '');
  const [summary, setSummary] = useState(record?.summary || '');
  const [visibility, setVisibility] = useState<ResourceVisibilityChoice>(
    record
      ? resourceVisibilityChoice(record)
      : folderId
        ? 'inherit'
        : type === 'credential'
          ? 'private'
          : 'team',
  );
  const [sharedWith, setSharedWith] = useState<string[]>(
    Array.isArray((record as any)?.payload?.shared_with)
      ? (record as any).payload.shared_with.map(String)
      : Array.isArray((record as any)?.acl?.users)
        ? (record as any).acl.users.map(String)
        : [],
  );
  const [tags, setTags] = useState((record?.tags || []).join(', '));
  const [expiresAt, setExpiresAt] = useState(record?.expiresAt || '');
  const [contentMd, setContentMd] = useState(String(p0.content_md || ''));
  const [articleMode, setArticleMode] = useState<'edit' | 'preview'>('edit');
  const [sourceUrl, setSourceUrl] = useState(String(p0.source_url || record?.url || ''));
  const [columns, setColumns] = useState<
    {
      key: string;
      label: string;
    }[]
  >(
    Array.isArray(p0.columns) && p0.columns.length
      ? p0.columns.map((c: any) => ({
          key: String(c.key || ''),
          label: String(c.label || c.key || ''),
        }))
      : [{key: 'col1', label: t('lib.col1Default')}],
  );
  const [rows, setRows] = useState<Record<string, string>[]>(Array.isArray(p0.rows) ? p0.rows : []);
  const [fileId, setFileId] = useState(String(p0.file_id || ''));
  const [fileSize, setFileSize] = useState<number>(Number((record?.payload as any)?.size || 0));
  const [filename, setFilename] = useState(String(p0.filename || record?.filename || ''));
  const [mime, setMime] = useState(String(p0.mime_type || ''));
  const [uploading, setUploading] = useState(false);
  const [username, setUsername] = useState(String(p0.username || ''));
  const [loginUrl, setLoginUrl] = useState(String(p0.login_url || ''));
  const [notes, setNotes] = useState(String(p0.notes || ''));
  const [secret, setSecret] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  async function doPickFile() {
    const fs = await pickFiles(false);
    if (!fs.length) return;
    const f = fs[0];
    setFilename(f.name);
    setMime(f.type || 'application/octet-stream');
    setFileSize(f.size || 0);
    if (demo) {
      setFileId('fil_demo');
      return;
    }
    setUploading(true);
    setErr('');
    try {
      const r: any = await uploadFile('resource', f, f.name, f.type || 'application/octet-stream');
      if (r?.file_id || r?.id) {
        setFileId(String(r.file_id || r.id));
        if (r?.url) {
        }
      } else setErr(r?.error || t('lib.uploadFailed'));
    } catch (e: any) {
      setErr(e?.message || t('lib.uploadFailed'));
    } finally {
      setUploading(false);
    }
  }
  function build(): {
    body: Record<string, any>;
    error?: string;
  } {
    if (!title.trim()) return {body: {}, error: t('lib.errTitleRequired')};
    if (expiresAt && record?.effectiveAt && expiresAt < record.effectiveAt)
      return {body: {}, error: t('lib.errExpiryBeforeEffective')};
    const originalVisibility = record ? resourceVisibilityChoice(record) : undefined;
    const preservedAcl = visibility === originalVisibility ? record?.acl : undefined;
    const access = resourceVisibilityAccess(visibility, sharedWith, preservedAcl);
    const base: Record<string, any> = {
      title: title.trim(),
      type,
      summary: summary.trim(),
      visibility: access.visibility,
      tags: tags
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean),
    };
    if (expiresAt) base.expires_at = expiresAt;
    if (type === 'article')
      base.payload = {
        format: 'markdown',
        content_md: contentMd,
        ...(sourceUrl ? {source_url: sourceUrl.trim()} : {}),
      };
    if (type === 'table') {
      const cols = columns.filter((c) => c.key.trim());
      if (!cols.length) return {body: {}, error: t('lib.errNeedOneColumn')};
      const keys = cols.map((c) => c.key.trim());
      if (new Set(keys).size !== keys.length) return {body: {}, error: t('lib.errDupColumnKey')};
      base.payload = {
        columns: cols.map((c) => ({
          key: c.key.trim(),
          label: c.label.trim() || c.key.trim(),
          type: 'text',
        })),
        rows,
      };
    }
    if (type === 'file') {
      if (!fileId) return {body: {}, error: t('lib.errPickFileFirst')};
      base.payload = {
        file_id: fileId,
        filename,
        mime_type: mime,
        ...(fileSize ? {size: fileSize} : {}),
      };
    }
    if (type === 'credential') {
      const bad = ['secret', 'password', 'token', 'api_key', 'plaintext', 'secret_payload'];
      const payload: Record<string, any> = {};
      if (username.trim()) payload.username = username.trim();
      if (loginUrl.trim()) payload.login_url = loginUrl.trim();
      if (notes.trim()) payload.notes = notes.trim();
      if (Object.keys(payload).some((k) => bad.includes(k.toLowerCase())))
        return {body: {}, error: t('lib.errSensitiveFieldName')};
      base.payload = payload;
      if (secret.trim()) base.secret_payload = secret;
      else if (!record) return {body: {}, error: t('lib.errSecretRequired')};
    }
    if (visibility === 'team') {
      base.payload = {...(base.payload || {}), shared_with: sharedWith};
      base.acl = access.acl;
    } else {
      if (base.payload && 'shared_with' in base.payload) {
        const {shared_with, ...rest} = base.payload;
        base.payload = rest;
      }
      base.acl = access.acl;
    }
    return {body: base};
  }
  async function submit() {
    const {body, error} = build();
    if (error) {
      setErr(error);
      return;
    }
    setBusy(true);
    setErr('');
    try {
      if (demo) {
        onSaved();
        return;
      }
      const r: any = record
        ? await updateResource(record.id, body)
        : await createResource({...body, folder_id: folderId || undefined});
      if (r?.error) setErr(String(r.error));
      else onSaved();
    } catch (e: any) {
      setErr(e?.message || t('lib.saveFailed'));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose}>
        <Pressable
          style={[styles.sheet, {width: 520}]}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <View style={styles.dHead}>
            <View style={[styles.dIcon, {backgroundColor: m.tint + '18'}]}>
              <Icon name={m.icon} size={18} color={m.tint} />
            </View>
            <Text style={[styles.dTitle, {flex: 1}]}>
              {record ? t('lib.editPrefix') : t('lib.addPrefix')}
              {t(m.labelKey)}
            </Text>
            <Pressable
              style={styles.iconBtn}
              onPress={onClose}
              accessibilityLabel={t('common.close')}
            >
              <Icon name="close" size={16} color={colors.text2} />
            </Pressable>
          </View>
          <ScrollView
            style={{maxHeight: 440}}
            contentContainerStyle={{gap: 10, paddingVertical: 4}}
          >
            <Field label={t('lib.labelTitle')}>
              <TextInput
                style={styles.input}
                value={title}
                onChangeText={setTitle}
                placeholder={t('lib.phTitle')}
                placeholderTextColor={colors.muted}
              />
            </Field>
            <Field label={t('lib.labelSummary')}>
              <TextInput
                style={styles.input}
                value={summary}
                onChangeText={setSummary}
                placeholder={t('lib.phSummary')}
                placeholderTextColor={colors.muted}
              />
            </Field>

            {type === 'article' ? (
              <>
                <Field label={t('lib.labelContentMd')}>
                  <View style={styles.editorModeRow}>
                    <Pressable
                      style={[styles.editorMode, articleMode === 'edit' && styles.editorModeOn]}
                      onPress={() => setArticleMode('edit')}
                    >
                      <Icon
                        name="pencil"
                        size={13}
                        color={articleMode === 'edit' ? '#fff' : colors.text2}
                      />
                      <Text
                        style={[styles.editorModeText, articleMode === 'edit' && {color: '#fff'}]}
                      >
                        {t('lib.articleEdit')}
                      </Text>
                    </Pressable>
                    <Pressable
                      style={[styles.editorMode, articleMode === 'preview' && styles.editorModeOn]}
                      onPress={() => setArticleMode('preview')}
                    >
                      <Icon
                        name="eye"
                        size={13}
                        color={articleMode === 'preview' ? '#fff' : colors.text2}
                      />
                      <Text
                        style={[
                          styles.editorModeText,
                          articleMode === 'preview' && {color: '#fff'},
                        ]}
                      >
                        {t('lib.articlePreview')}
                      </Text>
                    </Pressable>
                  </View>
                  {articleMode === 'edit' ? (
                    <TextInput
                      style={[styles.input, styles.textarea]}
                      value={contentMd}
                      onChangeText={setContentMd}
                      multiline
                      placeholder={t('lib.phContentMd')}
                      placeholderTextColor={colors.muted}
                    />
                  ) : (
                    <View style={styles.articlePreview}>
                      <MarkdownPreview content={contentMd} emptyText={t('lib.noContent')} />
                    </View>
                  )}
                </Field>
                <Field label={t('lib.labelSourceUrl')}>
                  <TextInput
                    style={styles.input}
                    value={sourceUrl}
                    onChangeText={setSourceUrl}
                    placeholder={t('lib.phUrlOptional')}
                    placeholderTextColor={colors.muted}
                  />
                </Field>
              </>
            ) : null}

            {type === 'table' ? (
              <TableEditor
                columns={columns}
                rows={rows}
                setColumns={setColumns}
                setRows={setRows}
              />
            ) : null}

            {type === 'file' ? (
              <Field label={t('lib.labelFile')}>
                <Pressable style={styles.fileSelect} onPress={doPickFile} disabled={uploading}>
                  {uploading ? (
                    <ActivityIndicator size="small" color={colors.brand} />
                  ) : (
                    <Icon name={filename ? 'paperclip' : 'upload'} size={16} color={colors.text2} />
                  )}
                  <Text style={styles.fileSelectText} numberOfLines={1}>
                    {uploading ? t('lib.uploading') : filename || t('lib.pickFile')}
                  </Text>
                </Pressable>
                {uploading ? (
                  <AttachmentList
                    items={[
                      {id: 'resource-upload', name: filename, mime, uploadStatus: 'uploading'},
                    ]}
                    size={72}
                  />
                ) : null}
                {fileId ? <Text style={styles.okHint}>{t('lib.uploaded')}</Text> : null}
              </Field>
            ) : null}

            {type === 'credential' ? (
              <>
                <Field label={t('lib.fieldAccount')}>
                  <TextInput
                    style={styles.input}
                    value={username}
                    onChangeText={setUsername}
                    placeholder={t('lib.phAccount')}
                    placeholderTextColor={colors.muted}
                  />
                </Field>
                <Field label={t('lib.fieldLoginUrl')}>
                  <TextInput
                    style={styles.input}
                    value={loginUrl}
                    onChangeText={setLoginUrl}
                    placeholder={t('lib.phUrlOptional')}
                    placeholderTextColor={colors.muted}
                  />
                </Field>
                <Field label={t('lib.fieldNotes')}>
                  <TextInput
                    style={styles.input}
                    value={notes}
                    onChangeText={setNotes}
                    placeholder={t('lib.phNotes')}
                    placeholderTextColor={colors.muted}
                  />
                </Field>
                <Field label={record ? t('lib.labelSecretEdit') : t('lib.fieldSecret')}>
                  <TextInput
                    style={styles.input}
                    value={secret}
                    onChangeText={setSecret}
                    placeholder={t('lib.phSecret')}
                    placeholderTextColor={colors.muted}
                    secureTextEntry
                  />
                </Field>
              </>
            ) : null}

            <Field label={t('lib.labelVisibility')}>
              <View style={styles.visRow}>
                {resourceVisOptionsFor(
                  !!folderId || !!record?.folder_id || visibility === 'inherit',
                ).map((v) => (
                  <Pressable
                    key={v}
                    style={[
                      styles.visPill,
                      visibility === v && {
                        backgroundColor: colors.brand,
                        borderColor: colors.brand,
                      },
                    ]}
                    onPress={() => setVisibility(v)}
                  >
                    <Icon
                      name={VIS_META[v].icon}
                      size={12}
                      color={visibility === v ? '#fff' : colors.text2}
                    />
                    <Text style={[styles.visPillText, visibility === v && {color: '#fff'}]}>
                      {t(VIS_META[v].labelKey)}
                    </Text>
                  </Pressable>
                ))}
              </View>
              {visibility === 'inherit' ? (
                <Text style={styles.visHint}>{t('lib.vis.inheritDesc')}</Text>
              ) : null}
            </Field>
            {visibility === 'team' ? (
              <Field label={t('lib.labelSharedWith')}>
                <PeoplePicker demo={demo} selected={sharedWith} onChange={setSharedWith} me={me} />
              </Field>
            ) : null}
            <Field label={t('lib.labelExpiry')}>
              <DateTimeField value={expiresAt} onChange={setExpiresAt} />
            </Field>

            {err ? <Text style={styles.errText}>{err}</Text> : null}
          </ScrollView>
          <View style={styles.formBtns}>
            <Pressable style={styles.ghost} onPress={onClose}>
              <Text style={styles.ghostText}>{t('common.cancel')}</Text>
            </Pressable>
            <Pressable
              style={[styles.primary, busy && {opacity: 0.5}]}
              disabled={busy}
              onPress={submit}
            >
              <Text style={styles.primaryText}>{busy ? t('lib.saving') : t('common.save')}</Text>
            </Pressable>
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function Field({label, children}: {label: string; children: React.ReactNode}) {
  return (
    <View style={{gap: 5}}>
      <Text style={styles.fieldLabel}>{label}</Text>
      {children}
    </View>
  );
}
const CELL_W = 130;
function TableEditor({
  columns,
  rows,
  setColumns,
  setRows,
}: {
  columns: {
    key: string;
    label: string;
  }[];
  rows: Record<string, string>[];
  setColumns: (
    c: {
      key: string;
      label: string;
    }[],
  ) => void;
  setRows: (r: Record<string, string>[]) => void;
}) {
  const nextKey = () => {
    const used = new Set(columns.map((c) => c.key));
    let n = 1;
    while (used.has(`c${n}`)) n++;
    return `c${n}`;
  };
  const addCol = () => setColumns([...columns, {key: nextKey(), label: ''}]);
  const rmCol = (i: number) => {
    const k = columns[i].key;
    setColumns(columns.filter((_, x) => x !== i));
    setRows(
      rows.map((r) => {
        const n = {...r};
        delete n[k];
        return n;
      }),
    );
  };
  const addRow = () => setRows([...rows, {}]);
  const rmRow = (i: number) => setRows(rows.filter((_, x) => x !== i));
  const setHeader = (i: number, t: string) =>
    setColumns(columns.map((x, xi) => (xi === i ? {...x, label: t} : x)));
  const setCell = (ri: number, key: string, t: string) =>
    setRows(rows.map((x, xi) => (xi === ri ? {...x, [key]: t} : x)));
  return (
    <View style={{gap: 8}}>
      <Text style={styles.fieldLabel}>{t('lib.tableEditorHint')}</Text>
      <ScrollView horizontal showsHorizontalScrollIndicator={false}>
        <View>
          <View style={styles.gRow}>
            {columns.map((c, i) => (
              <View key={c.key} style={[styles.gHeadCell, {width: CELL_W}]}>
                <TextInput
                  style={styles.gHeadInput}
                  value={c.label}
                  onChangeText={(tx) => setHeader(i, tx)}
                  placeholder={t('lib.colN', {n: i + 1})}
                  placeholderTextColor={colors.muted}
                />
                {columns.length > 1 ? (
                  <Pressable hitSlop={6} onPress={() => rmCol(i)}>
                    <Icon name="close" size={12} color={colors.muted} />
                  </Pressable>
                ) : null}
              </View>
            ))}
            <Pressable style={styles.gAddCol} onPress={addCol}>
              <Icon name="plus" size={13} color={colors.text2} />
              <Text style={styles.gAddColText}>{t('lib.addColumn')}</Text>
            </Pressable>
          </View>

          {rows.map((r, ri) => (
            <View key={ri} style={styles.gRow}>
              {columns.map((c) => (
                <View key={c.key} style={[styles.gCell, {width: CELL_W}]}>
                  <TextInput
                    style={styles.gCellInput}
                    value={String(r[c.key] ?? '')}
                    onChangeText={(tx) => setCell(ri, c.key, tx)}
                    placeholder="—"
                    placeholderTextColor={colors.muted}
                  />
                </View>
              ))}
              <Pressable style={styles.gRowDel} hitSlop={6} onPress={() => rmRow(ri)}>
                <Icon name="trash" size={14} color={colors.muted} />
              </Pressable>
            </View>
          ))}
        </View>
      </ScrollView>
      <Pressable style={styles.gAddRow} onPress={addRow}>
        <Icon name="plus" size={13} color={colors.text2} />
        <Text style={styles.gAddColText}>{t('lib.addRow')}</Text>
      </Pressable>
      {!rows.length ? <Text style={styles.gHint}>{t('lib.noRowsHint')}</Text> : null}
    </View>
  );
}
export function PeoplePicker({
  demo,
  selected,
  onChange,
  me,
}: {
  demo: boolean;
  selected: string[];
  onChange: (v: string[]) => void;
  me?: string;
}) {
  const [people, setPeople] = useState<
    {
      username: string;
      name: string;
      dept: string;
    }[]
  >([]);
  const [q, setQ] = useState('');
  useEffect(() => {
    if (demo) {
      setPeople([
        {username: 'sato', name: '佐藤 一郎', dept: '開発'}, // i18n-ignore
        {username: 'suzuki', name: '鈴木 花子', dept: '運用'}, // i18n-ignore
        {username: 'takahashi', name: '高橋 健', dept: 'AI'}, // i18n-ignore
        {username: 'tanaka', name: '田中 美咲', dept: 'AI'}, // i18n-ignore
      ]);
      return;
    }
    listColleagues()
      .then((r: any) =>
        setPeople(
          ((r?.members || []) as any[])
            .map((m) => ({
              username: String(m.username || ''),
              name: String(m.display_name || m.username || ''),
              dept: String(m.department || ''),
            }))
            .filter((p) => p.username && p.username !== me),
        ),
      )
      .catch(() => {});
  }, [demo, me]);
  const add = (u: string) => {
    if (!selected.includes(u)) onChange([...selected, u]);
    setQ('');
  };
  const rm = (u: string) => onChange(selected.filter((x) => x !== u));
  const nameOf = (u: string) => people.find((p) => p.username === u)?.name || u;
  const matches = q.trim()
    ? people
        .filter(
          (p) =>
            !selected.includes(p.username) &&
            (p.name.includes(q.trim()) ||
              p.username.toLowerCase().includes(q.trim().toLowerCase())),
        )
        .slice(0, 6)
    : [];
  return (
    <View style={{gap: 6}}>
      {selected.length ? (
        <View style={styles.chipRow}>
          {selected.map((u) => (
            <Pressable key={u} style={styles.personChip} onPress={() => rm(u)}>
              <Text style={styles.personChipText}>{nameOf(u)}</Text>
              <Icon name="close" size={11} color={colors.brand} />
            </Pressable>
          ))}
        </View>
      ) : null}
      <TextInput
        style={styles.input}
        value={q}
        onChangeText={setQ}
        placeholder={t('lib.searchColleague')}
        placeholderTextColor={colors.muted}
      />
      {matches.length ? (
        <View style={styles.peopleMenu}>
          {matches.map((p) => (
            <Pressable key={p.username} style={styles.peopleOpt} onPress={() => add(p.username)}>
              <Icon name="user" size={13} color={colors.text2} />
              <Text style={styles.peopleOptName}>{p.name}</Text>
              {p.dept ? <Text style={styles.peopleOptDept}>{p.dept}</Text> : null}
            </Pressable>
          ))}
        </View>
      ) : null}
    </View>
  );
}
const IMPORT_MAX_BYTES = 2 * 1024 * 1024 * 1024;
type ImportStatus = 'queued' | 'uploading' | 'creating' | 'success' | 'failed';
type ImportEntry = {
  id: string;
  file: File;
  status: ImportStatus;
  error?: string;
};
function importEntry(file: File): ImportEntry {
  return {
    id: `${file.name}:${file.size}:${file.lastModified}`,
    file,
    status: file.size > IMPORT_MAX_BYTES ? 'failed' : 'queued',
    error: file.size > IMPORT_MAX_BYTES ? t('lib.fileTooLarge') : '',
  };
}
function formatBytes(size: number) {
  if (size >= 1024 * 1024)
    return `${(size / 1024 / 1024).toFixed(size >= 10 * 1024 * 1024 ? 0 : 1)} MB`;
  if (size >= 1024) return `${Math.ceil(size / 1024)} KB`;
  return `${size} B`;
}
function ImportModal({
  demo,
  folderId,
  initialFiles,
  onClose,
  onChanged,
  onDone,
}: {
  demo: boolean;
  folderId?: string;
  initialFiles: File[];
  onClose: () => void;
  onChanged: () => void;
  onDone: () => void;
}) {
  const [entries, setEntries] = useState<ImportEntry[]>(() => {
    const seen = new Set<string>();
    const unique: ImportEntry[] = [];
    for (const file of initialFiles) {
      const entry = importEntry(file);
      if (seen.has(entry.id)) continue;
      seen.add(entry.id);
      unique.push(entry);
    }
    return unique;
  });
  const [visibility, setVisibility] = useState<ResourceVisibilityChoice>(
    folderId ? 'inherit' : 'team',
  );
  const [busy, setBusy] = useState(false);
  const [dragOver, setDragOver] = useState(false);
  const modalDragDepth = useRef(0);
  const addFiles = (incoming: File[]) => {
    if (!incoming.length) return;
    setEntries((prev) => {
      const seen = new Set(prev.map((entry) => entry.id));
      const out = prev.slice();
      for (const f of incoming) {
        const entry = importEntry(f);
        if (!seen.has(entry.id)) {
          seen.add(entry.id);
          out.push(entry);
        }
      }
      return out;
    });
  };
  useEffect(() => {
    if (Platform.OS !== 'web' || typeof window === 'undefined') return;
    const hasFiles = (event: DragEvent) =>
      Array.from(event.dataTransfer?.types || []).includes('Files') ||
      !!event.dataTransfer?.files?.length;
    const onDragEnter = (event: DragEvent) => {
      if (!hasFiles(event)) return;
      event.preventDefault();
      modalDragDepth.current += 1;
      if (!busy) setDragOver(true);
    };
    const onDragOver = (event: DragEvent) => {
      if (!hasFiles(event)) return;
      event.preventDefault();
    };
    const onDragLeave = (event: DragEvent) => {
      if (!hasFiles(event)) return;
      modalDragDepth.current = Math.max(0, modalDragDepth.current - 1);
      if (modalDragDepth.current === 0) setDragOver(false);
    };
    const onDrop = (event: DragEvent) => {
      if (!hasFiles(event)) return;
      event.preventDefault();
      modalDragDepth.current = 0;
      setDragOver(false);
      if (!busy) addFiles(Array.from(event.dataTransfer?.files || []) as File[]);
    };
    window.addEventListener('dragenter', onDragEnter);
    window.addEventListener('dragover', onDragOver);
    window.addEventListener('dragleave', onDragLeave);
    window.addEventListener('drop', onDrop);
    return () => {
      window.removeEventListener('dragenter', onDragEnter);
      window.removeEventListener('dragover', onDragOver);
      window.removeEventListener('dragleave', onDragLeave);
      window.removeEventListener('drop', onDrop);
    };
  }, [busy]);
  const patchEntry = (id: string, patch: Partial<ImportEntry>) => {
    setEntries((current) =>
      current.map((entry) => (entry.id === id ? {...entry, ...patch} : entry)),
    );
  };
  async function run(onlyIds?: string[]) {
    const allow = onlyIds ? new Set(onlyIds) : null;
    const queue = entries.filter(
      (entry) =>
        entry.file.size <= IMPORT_MAX_BYTES &&
        (!allow || allow.has(entry.id)) &&
        (entry.status === 'queued' || entry.status === 'failed'),
    );
    if (!queue.length) return;
    setBusy(true);
    const successful = new Set(
      entries.filter((entry) => entry.status === 'success').map((entry) => entry.id),
    );
    for (const entry of queue) {
      const f = entry.file;
      if (f.size > IMPORT_MAX_BYTES) {
        patchEntry(entry.id, {status: 'failed', error: t('lib.fileTooLarge')});
        continue;
      }
      patchEntry(entry.id, {status: 'uploading', error: ''});
      try {
        if (!demo) {
          const up: any = await uploadFile(
            'resource',
            f,
            f.name,
            f.type || 'application/octet-stream',
          );
          const fid = String(up?.file_id || up?.id || '').trim();
          if (!fid) throw new Error(String(up?.error || t('lib.uploadMissingId')));
          patchEntry(entry.id, {status: 'creating'});
          const access = resourceVisibilityAccess(visibility);
          await createResource({
            title: f.name,
            type: 'file',
            visibility: access.visibility,
            acl: access.acl,
            folder_id: folderId || undefined,
            payload: {
              file_id: fid,
              filename: f.name,
              mime_type: f.type || 'application/octet-stream',
              size: Number(up?.size || f.size),
            },
          });
        }
        successful.add(entry.id);
        patchEntry(entry.id, {status: 'success', error: ''});
      } catch (error: any) {
        successful.delete(entry.id);
        patchEntry(entry.id, {status: 'failed', error: error?.message || t('lib.importFailed')});
      }
    }
    setBusy(false);
    const allSuccess = entries.every((entry) => successful.has(entry.id));
    if (successful.size > 0 && !allSuccess) onChanged();
    if (allSuccess) onDone();
  }
  const processable = entries.filter(
    (entry) =>
      entry.file.size <= IMPORT_MAX_BYTES &&
      (entry.status === 'queued' || entry.status === 'failed'),
  ).length;
  const completed = entries.filter((entry) => entry.status === 'success').length;
  return (
    <Modal
      visible
      transparent
      animationType="fade"
      onRequestClose={() => {
        if (!busy) onClose();
      }}
    >
      <Pressable
        style={styles.backdrop}
        onPress={() => {
          if (!busy) onClose();
        }}
      >
        <Pressable
          style={[
            styles.sheet,
            {width: 460},
            dragOver && {borderColor: colors.brand, borderWidth: 2},
          ]}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <View style={{margin: -20, padding: 20, gap: 12}}>
            <Text style={styles.dTitle}>{t('lib.importTitle')}</Text>
            <Text style={styles.dMeta}>{t('lib.importDesc')}</Text>
            <Pressable
              style={[
                styles.fileSelect,
                dragOver && {borderColor: colors.brand, backgroundColor: colors.brand + '12'},
              ]}
              disabled={busy}
              onPress={async () => addFiles(await pickFiles(true))}
            >
              <Icon name="upload" size={16} color={dragOver ? colors.brand : colors.text2} />
              <Text style={styles.fileSelectText}>
                {dragOver
                  ? t('lib.dropHere')
                  : entries.length
                    ? t('lib.selectedCount', {count: entries.length})
                    : t('lib.pickMultiFiles')}
              </Text>
            </Pressable>
            {entries.length ? (
              <ScrollView style={styles.importList} contentContainerStyle={{gap: 6}}>
                {entries.map((entry) => (
                  <View key={entry.id} style={styles.importRow}>
                    <View style={styles.importStatusIcon}>
                      {entry.status === 'uploading' || entry.status === 'creating' ? (
                        <ActivityIndicator size="small" color={colors.brand} />
                      ) : (
                        <Icon
                          name={
                            entry.status === 'success'
                              ? 'check'
                              : entry.status === 'failed'
                                ? 'close'
                                : 'paperclip'
                          }
                          size={14}
                          color={
                            entry.status === 'success'
                              ? colors.green
                              : entry.status === 'failed'
                                ? colors.red
                                : colors.text2
                          }
                        />
                      )}
                    </View>
                    <View style={{flex: 1, minWidth: 0}}>
                      <Text style={styles.importName} numberOfLines={1}>
                        {entry.file.name}
                      </Text>
                      <Text
                        style={[
                          styles.importMeta,
                          entry.status === 'failed' && {color: colors.red},
                        ]}
                        numberOfLines={2}
                      >
                        {entry.error ||
                          `${formatBytes(entry.file.size)} · ${t(`lib.importStatus.${entry.status}`)}`}
                      </Text>
                    </View>
                    {entry.status === 'failed' && entry.file.size <= IMPORT_MAX_BYTES && !busy ? (
                      <Pressable style={styles.importRetry} onPress={() => run([entry.id])}>
                        <Icon name="upload" size={12} color={colors.brand} />
                        <Text style={styles.importRetryText}>{t('lib.retry')}</Text>
                      </Pressable>
                    ) : null}
                    {(entry.status === 'queued' || entry.status === 'failed') && !busy ? (
                      <Pressable
                        hitSlop={5}
                        onPress={() =>
                          setEntries((current) => current.filter((item) => item.id !== entry.id))
                        }
                      >
                        <Icon name="close" size={13} color={colors.muted} />
                      </Pressable>
                    ) : null}
                  </View>
                ))}
              </ScrollView>
            ) : null}
            {entries.length && !busy ? (
              <Pressable
                onPress={() => setEntries([])}
                style={{alignSelf: 'flex-end', paddingVertical: 4, paddingHorizontal: 6}}
              >
                <Text style={{fontSize: 12, color: colors.text2}}>{t('lib.clearFiles')}</Text>
              </Pressable>
            ) : null}
            <Field label={t('lib.labelVisibilityShort')}>
              <View style={styles.visRow}>
                {resourceVisOptionsFor(!!folderId).map((v) => (
                  <Pressable
                    key={v}
                    disabled={busy}
                    style={[
                      styles.visPill,
                      visibility === v && {
                        backgroundColor: colors.brand,
                        borderColor: colors.brand,
                      },
                    ]}
                    onPress={() => setVisibility(v)}
                  >
                    <Icon
                      name={VIS_META[v].icon}
                      size={12}
                      color={visibility === v ? '#fff' : colors.text2}
                    />
                    <Text style={[styles.visPillText, visibility === v && {color: '#fff'}]}>
                      {t(VIS_META[v].labelKey)}
                    </Text>
                  </Pressable>
                ))}
              </View>
              {visibility === 'inherit' ? (
                <Text style={styles.visHint}>{t('lib.vis.inheritDesc')}</Text>
              ) : null}
            </Field>
            {busy ? (
              <View style={styles.importProgress}>
                <ActivityIndicator size="small" color={colors.brand} />
                <Text style={styles.okHint}>
                  {t('lib.importing', {done: completed, total: entries.length})}
                </Text>
              </View>
            ) : null}
            <View style={styles.formBtns}>
              <Pressable
                style={[styles.ghost, busy && {opacity: 0.5}]}
                disabled={busy}
                onPress={onClose}
              >
                <Text style={styles.ghostText}>{t('common.cancel')}</Text>
              </Pressable>
              <Pressable
                style={[styles.primary, (!processable || busy) && {opacity: 0.5}]}
                disabled={!processable || busy}
                onPress={() => run()}
              >
                <Text style={styles.primaryText}>
                  {busy ? t('lib.importingShort') : `${t('lib.import')} ${processable || ''}`}
                </Text>
              </Pressable>
            </View>
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function forwardChannelName(c: any, members: any[], meLower: string): string {
  if (c?.is_bot) return t('lib.channelFallback');
  const type = String(c?.type || 'O');
  if (type === 'D') {
    const ids = new Set(String(c?.name || '').split('__'));
    const byMm = members.find(
      (m) =>
        m?.mm_uid &&
        ids.has(String(m.mm_uid)) &&
        String(m.username || '').toLowerCase() !== meLower &&
        !m?.is_self,
    );
    if (byMm) return String(byMm.display_name || byMm.username);
    const usernames = [c?.target_username, ...((c?.member_usernames as any[]) || [])]
      .map((u) => String(u || '').toLowerCase())
      .filter((u) => u && u !== meLower);
    for (const u of usernames) {
      const mm = members.find((x) => String(x?.username || '').toLowerCase() === u);
      if (mm) return String(mm.display_name || mm.username);
    }
    return t('lib.channelFallback');
  }
  return String(c?.display_name || c?.name || c?.title || t('lib.channelFallback'));
}
function ForwardModal({
  item,
  demo,
  me,
  onClose,
}: {
  item: ResItem;
  demo: boolean;
  me: string;
  onClose: () => void;
}) {
  const [chans, setChans] = useState<
    {
      id: string;
      name: string;
    }[]
  >([]);
  const [sent, setSent] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (demo) {
      setChans([
        {id: 'c1', name: '全体チャンネル'}, // i18n-ignore
        {id: 'c2', name: 'プロジェクト進捗'}, // i18n-ignore
      ]);
      return;
    }
    const meLower = String(me || '').toLowerCase();
    Promise.all([listChannels(), listColleagues()])
      .then(([rc, rm]: any[]) => {
        const members = (rm?.members || []) as any[];
        const list = ((rc?.channels || []) as any[])
          .map((c) => ({
            id: String(c.id || c.channel_id || ''),
            name: forwardChannelName(c, members, meLower),
          }))
          .filter((c) => c.id);
        setChans(list);
      })
      .catch(() => {});
  }, [demo, me]);
  async function send(ch: {id: string; name: string}) {
    setBusy(true);
    const m = TYPE_META[item.type];
    const origin = typeof window !== 'undefined' ? window.location.origin : '';
    const link = `${origin}/app/?open_resource=${encodeURIComponent(item.id)}`;
    const text = `${t('lib.sharePrefix', {title: item.title})}\n${t('lib.shareType', {type: t(m.labelKey)})}${item.type === 'credential' ? t('lib.shareCredNote') : ''}\n${link}`;
    try {
      if (!demo) await sendChatMessage(ch.id, text);
      setSent(ch.name);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose}>
        <Pressable
          style={[styles.sheet, {width: 420}]}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <Text style={styles.dTitle}>{t('lib.forwardTitle', {title: item.title})}</Text>
          {item.type === 'credential' ? (
            <Text style={[styles.dMeta, {color: colors.orange}]}>{t('lib.forwardCredNote')}</Text>
          ) : (
            <Text style={styles.dMeta}>{t('lib.forwardPickChat')}</Text>
          )}
          {sent ? (
            <Text style={styles.okHint}>{t('lib.forwardedTo', {name: sent})}</Text>
          ) : (
            <ScrollView style={{maxHeight: 300}}>
              {chans.map((c) => (
                <Pressable key={c.id} style={styles.fwdRow} disabled={busy} onPress={() => send(c)}>
                  <Icon name="message" size={15} color={colors.text2} />
                  <Text style={styles.fwdName}>{c.name}</Text>
                  <Icon name="send" size={14} color={colors.brand} />
                </Pressable>
              ))}
              {!chans.length ? <Text style={styles.dMeta}>{t('lib.noChatToForward')}</Text> : null}
            </ScrollView>
          )}
          <View style={styles.formBtns}>
            <Pressable style={styles.ghost} onPress={onClose}>
              <Text style={styles.ghostText}>{sent ? t('lib.done') : t('common.cancel')}</Text>
            </Pressable>
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function NewFolderModal({
  demo,
  parentId,
  onClose,
  onDone,
}: {
  demo: boolean;
  parentId: string;
  onClose: () => void;
  onDone: () => void;
}) {
  const {t} = useI18n();
  const [name, setName] = useState('');
  const [vis, setVis] = useState<Visibility>(parentId ? 'inherit' : 'private');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const create = async () => {
    if (!name.trim()) {
      setErr(t('lib.folderNameRequired'));
      return;
    }
    setBusy(true);
    setErr('');
    try {
      if (!demo) {
        const r: any = await createResourceFolder({
          name: name.trim(),
          parent_id: parentId || undefined,
          visibility: vis,
        });
        if (r?.error) {
          setErr(String(r.error));
          setBusy(false);
          return;
        }
      }
      onDone();
    } catch (e: any) {
      setErr(e?.message || t('lib.saveFailed'));
      setBusy(false);
    }
  };
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose}>
        <Pressable
          style={[styles.sheet, {width: 380}]}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <Text style={styles.dTitle}>{t('lib.newFolder')}</Text>
          <TextInput
            style={styles.folderInput}
            placeholder={t('lib.folderNamePh')}
            placeholderTextColor={colors.muted}
            value={name}
            onChangeText={setName}
            autoFocus
          />
          <View style={styles.folderVisRow}>
            {folderVisOptionsFor(!!parentId).map((v) => (
              <Pressable
                key={v}
                style={[styles.folderVisChip, vis === v && styles.folderVisChipOn]}
                onPress={() => setVis(v)}
              >
                <Icon name={VIS_META[v].icon} size={12} color={vis === v ? '#fff' : colors.text2} />
                <Text style={[styles.folderVisTxt, vis === v && {color: '#fff'}]}>
                  {t(VIS_META[v].labelKey)}
                </Text>
              </Pressable>
            ))}
          </View>
          {vis === 'inherit' ? (
            <Text style={styles.visHint}>{t('lib.vis.inheritDesc')}</Text>
          ) : null}
          {err ? <Text style={styles.folderErr}>{err}</Text> : null}
          <View style={styles.formBtns}>
            <Pressable style={styles.ghost} onPress={onClose}>
              <Text style={styles.ghostText}>{t('common.cancel')}</Text>
            </Pressable>
            <Pressable
              style={[styles.primary, (busy || !name.trim()) && {opacity: 0.5}]}
              disabled={busy || !name.trim()}
              onPress={create}
            >
              <Text style={styles.primaryText}>
                {busy ? t('lib.processing') : t('common.confirm')}
              </Text>
            </Pressable>
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function EditFolderModal({
  demo,
  folder,
  onClose,
  onDone,
}: {
  demo: boolean;
  folder: ResFolder;
  onClose: () => void;
  onDone: () => void;
}) {
  const {t} = useI18n();
  const [name, setName] = useState(folder.name);
  const [vis, setVis] = useState<Visibility>(folder.visibility || 'private');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const hasParent = !!folder.parent_id;
  const save = async () => {
    if (!name.trim()) {
      setErr(t('lib.folderNameRequired'));
      return;
    }
    setBusy(true);
    setErr('');
    try {
      if (!demo) {
        const r: any = await patchResourceFolder(folder.id, {name: name.trim(), visibility: vis});
        if (r?.error) {
          setErr(String(r.error));
          setBusy(false);
          return;
        }
      }
      onDone();
    } catch (e: any) {
      setErr(e?.message || t('lib.saveFailed'));
      setBusy(false);
    }
  };
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose}>
        <Pressable
          style={[styles.sheet, {width: 380}]}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <Text style={styles.dTitle}>{t('lib.editFolder')}</Text>
          <TextInput
            style={styles.folderInput}
            placeholder={t('lib.folderNamePh')}
            placeholderTextColor={colors.muted}
            value={name}
            onChangeText={setName}
            autoFocus
          />
          <View style={styles.folderVisRow}>
            {folderVisOptionsFor(hasParent).map((v) => (
              <Pressable
                key={v}
                style={[styles.folderVisChip, vis === v && styles.folderVisChipOn]}
                onPress={() => setVis(v)}
              >
                <Icon name={VIS_META[v].icon} size={12} color={vis === v ? '#fff' : colors.text2} />
                <Text style={[styles.folderVisTxt, vis === v && {color: '#fff'}]}>
                  {t(VIS_META[v].labelKey)}
                </Text>
              </Pressable>
            ))}
          </View>
          {vis === 'inherit' ? (
            <Text style={styles.visHint}>{t('lib.vis.inheritDesc')}</Text>
          ) : null}
          {err ? <Text style={styles.folderErr}>{err}</Text> : null}
          <View style={styles.formBtns}>
            <Pressable style={styles.ghost} onPress={onClose}>
              <Text style={styles.ghostText}>{t('common.cancel')}</Text>
            </Pressable>
            <Pressable
              style={[styles.primary, (busy || !name.trim()) && {opacity: 0.5}]}
              disabled={busy || !name.trim()}
              onPress={save}
            >
              <Text style={styles.primaryText}>
                {busy ? t('lib.processing') : t('common.confirm')}
              </Text>
            </Pressable>
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function ConfirmModal({
  title,
  body,
  danger,
  demo: _demo,
  onCancel,
  onConfirm,
}: {
  title: string;
  body: string;
  danger?: boolean;
  demo: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const [busy, setBusy] = useState(false);
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onCancel}>
      <Pressable style={styles.backdrop} onPress={onCancel}>
        <Pressable
          style={[styles.sheet, {width: 380}]}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <Text style={styles.dTitle}>{title}</Text>
          <Text style={styles.dSummary}>{body}</Text>
          <View style={styles.formBtns}>
            <Pressable style={styles.ghost} onPress={onCancel}>
              <Text style={styles.ghostText}>{t('common.cancel')}</Text>
            </Pressable>
            <Pressable
              style={[danger ? styles.danger : styles.primary, busy && {opacity: 0.5}]}
              disabled={busy}
              onPress={async () => {
                setBusy(true);
                await onConfirm();
              }}
            >
              <Text style={styles.primaryText}>
                {busy ? t('lib.processing') : t('common.confirm')}
              </Text>
            </Pressable>
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function RevealModal({res, onClose}: {res: ResItem; onClose: () => void}) {
  const [reason, setReason] = useState('');
  const [plain, setPlain] = useState<string | null>(null);
  const [ttl, setTtl] = useState(0);
  const [err, setErr] = useState('');
  const [loading, setLoading] = useState(false);
  useEffect(() => {
    if (ttl <= 0) {
      if (plain) {
        setPlain(null);
        onClose();
      }
      return;
    }
    const id = setTimeout(() => setTtl((t) => t - 1), 1000);
    return () => clearTimeout(id);
  }, [ttl, plain, onClose]);
  async function doReveal() {
    setLoading(true);
    setErr('');
    try {
      const r: any = await revealResource(res.id, reason.trim());
      if (r?.error) setErr(String(r.error));
      else if (r?.credential_plaintext != null || r?.plaintext != null) {
        setPlain(String(r.credential_plaintext ?? r.plaintext));
        setTtl(Number(r.ttl_seconds) || 30);
      } else setErr(t('lib.noSecretContent'));
    } catch (e: any) {
      setErr(e?.message || t('lib.revealFailed'));
    } finally {
      setLoading(false);
    }
  }
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose}>
        <Pressable
          style={[styles.sheet, {width: 440}]}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <Text style={styles.dTitle}>{res.title}</Text>
          {plain == null ? (
            <>
              <Text style={styles.dMeta}>{t('lib.revealNeedReason')}</Text>
              <TextInput
                style={styles.input}
                placeholder={t('lib.phReason')}
                placeholderTextColor={colors.muted}
                value={reason}
                onChangeText={setReason}
              />
              {err ? <Text style={styles.errText}>{err}</Text> : null}
              <View style={styles.formBtns}>
                <Pressable style={styles.ghost} onPress={onClose}>
                  <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                </Pressable>
                <Pressable
                  style={[styles.primary, (!reason.trim() || loading) && {opacity: 0.4}]}
                  disabled={!reason.trim() || loading}
                  onPress={doReveal}
                >
                  <Text style={styles.primaryText}>
                    {loading ? t('lib.fetching') : t('lib.view')}
                  </Text>
                </Pressable>
              </View>
            </>
          ) : (
            <>
              <View style={styles.plainBox}>
                <Text selectable style={styles.plainText}>
                  {plain}
                </Text>
              </View>
              <Text style={styles.ttlText}>{t('lib.autoHideIn', {ttl})}</Text>
              <View style={styles.formBtns}>
                <Pressable style={styles.primary} onPress={onClose}>
                  <Text style={styles.primaryText}>{t('common.close')}</Text>
                </Pressable>
              </View>
            </>
          )}
        </Pressable>
      </Pressable>
    </Modal>
  );
}
const styles = StyleSheet.create({
  openLinkFailed: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    marginHorizontal: 16,
    marginTop: 10,
    paddingVertical: 9,
    paddingHorizontal: 12,
    borderRadius: 10,
    backgroundColor: 'rgba(245,158,11,0.1)',
  },
  openLinkFailedText: {flex: 1, fontSize: 13, color: colors.text2},
  root: {flex: 1, backgroundColor: colors.bg, position: 'relative'},
  pageDropOverlay: {
    position: 'absolute',
    left: 10,
    top: 10,
    right: 10,
    bottom: 10,
    zIndex: 1000,
    borderWidth: 2,
    borderStyle: 'dashed',
    borderColor: colors.brand,
    borderRadius: radii.card,
    backgroundColor: colors.brandSoft,
    alignItems: 'center',
    justifyContent: 'center',
  },
  pageDropBadge: {
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 24,
    paddingVertical: 18,
    borderRadius: radii.card,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  pageDropText: {fontSize: 14, color: colors.brand, fontWeight: typography.weight.bold},
  topbar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    paddingHorizontal: 20,
    height: 52,
    backgroundColor: colors.surface,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  panToolbar: {flexDirection: 'row', alignItems: 'center', gap: 8, marginBottom: 12},
  tabBar: {flexDirection: 'row', gap: 2, alignSelf: 'stretch', alignItems: 'stretch'},
  tabBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 14,
    justifyContent: 'center',
    height: 52,
    borderBottomWidth: 2,
    borderBottomColor: 'transparent',
  },
  tabBtnOn: {borderBottomColor: colors.brand},
  tabText: {fontSize: 13.5, color: colors.text2},
  tabTextOn: {color: colors.brand, fontWeight: typography.weight.semibold},
  typeChips: {flexDirection: 'row', gap: 8, flexWrap: 'wrap', marginBottom: 14},
  typeChip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 12,
    paddingVertical: 6,
    borderRadius: radii.pill,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  typeChipOn: {backgroundColor: colors.brand + '14', borderColor: colors.brand},
  typeChipText: {fontSize: 12.5, color: colors.text2},
  typeChipWithheld: {fontSize: 11.5, color: colors.muted},
  typeChipTextOn: {color: colors.brand, fontWeight: typography.weight.medium},
  vaultStats: {flexDirection: 'row', alignItems: 'center', gap: 12, marginBottom: 16},
  vaultStat: {
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    paddingVertical: 12,
    paddingHorizontal: 18,
    minWidth: 110,
  },
  vaultStatNum: {fontSize: 21, fontWeight: typography.weight.bold, color: colors.text},
  vaultStatLabel: {fontSize: 12, color: colors.muted, marginTop: 1},
  vaultGrid: {flexDirection: 'row', flexWrap: 'wrap', gap: 12},
  vaultCard: {
    width: 250,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    padding: 14,
    gap: 7,
  },
  vaultCardTop: {flexDirection: 'row', alignItems: 'center', gap: 8},
  vaultLock: {
    width: 26,
    height: 26,
    borderRadius: 7,
    backgroundColor: colors.red + '14',
    alignItems: 'center',
    justifyContent: 'center',
  },
  vaultCardTitle: {
    flex: 1,
    fontSize: 13.5,
    fontWeight: typography.weight.semibold,
    color: colors.text,
  },
  vaultCardMeta: {fontSize: 12, color: colors.muted},
  vaultCardBadges: {flexDirection: 'row', alignItems: 'center', gap: 8},
  vaultCardOwner: {fontSize: 11.5, color: colors.muted, marginLeft: 'auto'},
  headWrap: {paddingHorizontal: 8, paddingTop: 14, backgroundColor: colors.bg},
  auditSheet: {
    width: 560,
    maxWidth: '100%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 18,
    gap: 10,
  },
  quickItem: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 10,
    paddingVertical: 7,
    borderRadius: radii.control,
  },
  quickItemOn: {backgroundColor: colors.brand + '14'},
  quickText: {fontSize: 13, color: colors.text2},
  quickTextOn: {color: colors.brand, fontWeight: typography.weight.medium},
  quickBadge: {
    marginLeft: 'auto',
    backgroundColor: colors.orange + '22',
    borderRadius: radii.pill,
    paddingHorizontal: 7,
    paddingVertical: 1,
  },
  quickBadgeText: {fontSize: 10.5, color: colors.orange, fontWeight: typography.weight.semibold},
  spaceLabel: {
    fontSize: 11.5,
    fontWeight: typography.weight.semibold,
    color: colors.muted,
    paddingHorizontal: 10,
    paddingTop: 12,
    paddingBottom: 4,
    letterSpacing: 0.4,
  },
  dropBar: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 7,
    borderWidth: 1.5,
    borderStyle: 'dashed',
    borderColor: colors.brand + '55',
    backgroundColor: colors.brand + '0a',
    borderRadius: radii.control,
    paddingVertical: 10,
    marginBottom: 14,
  },
  dropBarText: {fontSize: 12.5, color: colors.brand},
  listHead: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 14,
    paddingVertical: 9,
    backgroundColor: colors.surface2,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  listHeadCell: {fontSize: 12, fontWeight: typography.weight.semibold, color: colors.text2},
  rowCell: {fontSize: 12.5, color: colors.text2},
  colSize: {width: 74},
  colOwner: {width: 92},
  colVis: {width: 86},
  colDate: {width: 84},
  cols: {flex: 1, flexDirection: 'row', minHeight: 0},
  treePane: {
    width: 208,
    flexGrow: 0,
    flexShrink: 0,
    flexBasis: 208,
    borderRightWidth: StyleSheet.hairlineWidth,
    borderRightColor: colors.border,
    backgroundColor: colors.surface,
  },
  treeInner: {paddingVertical: 10, paddingHorizontal: 8, paddingBottom: 40},
  content: {flex: 1, minWidth: 0},
  treeTitleRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 6,
    paddingBottom: 5,
    marginTop: 12,
  },
  treeTitle: {
    fontSize: 11,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    letterSpacing: 0.4,
  },
  treeOwner: {
    fontSize: 10.5,
    color: colors.muted,
    maxWidth: 60,
    backgroundColor: colors.surface2,
    borderRadius: radii.pill,
    paddingHorizontal: 6,
    paddingVertical: 1,
  },
  sideRail: {
    width: 18,
    alignItems: 'center',
    justifyContent: 'center',
    borderRightWidth: StyleSheet.hairlineWidth,
    borderRightColor: colors.border,
    backgroundColor: colors.surface,
  },
  sideCollapseBtn: {alignSelf: 'flex-end', padding: 4, borderRadius: 6, marginBottom: 2},
  treeAct: {width: 20, height: 20, alignItems: 'center', justifyContent: 'center', borderRadius: 5},
  treeActs: {flexDirection: 'row', alignItems: 'center'},
  treeRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingRight: 4,
    paddingVertical: 6,
    borderRadius: 7,
    marginBottom: 1,
  },
  treeRowOn: {backgroundColor: colors.brandSoft},
  treeRowHover: {backgroundColor: colors.surface2},
  treeCaret: {width: 14, alignItems: 'center'},
  treeLabel: {flex: 1, fontSize: 13, color: colors.text2},
  treeLabelOn: {color: colors.brand, fontWeight: typography.weight.medium},
  inner: {padding: 24},
  searchBox: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    height: 36,
    width: 200,
  },
  searchInput: {
    flex: 1,
    fontSize: 13,
    color: colors.text,
    ...(Platform.OS === 'web' ? ({outlineStyle: 'none'} as any) : {}),
  },
  ghostBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    height: 36,
  },
  ghostBtnText: {fontSize: 13, color: colors.text2},
  newBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    height: 36,
  },
  newText: {color: '#fff', fontSize: 13.5, fontWeight: typography.weight.medium},
  crumbRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    marginBottom: 10,
    flexWrap: 'wrap',
  },
  crumbLink: {
    fontSize: 13,
    color: colors.brand,
    fontWeight: typography.weight.medium,
    maxWidth: 160,
  },
  crumbSep: {fontSize: 13, color: colors.muted},
  crumbCur: {fontSize: 13, color: colors.text, fontWeight: typography.weight.medium, maxWidth: 200},
  folderGrid: {flexDirection: 'row', flexWrap: 'wrap', gap: 10, marginBottom: 12},
  folderCard: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    flexGrow: 1,
    flexBasis: 180,
    maxWidth: '32%',
    padding: 10,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    backgroundColor: colors.surface,
  },
  folderName: {
    flex: 1,
    fontSize: 13,
    color: colors.text,
    fontWeight: typography.weight.medium,
    minWidth: 0,
  },
  folderInput: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 10,
    fontSize: 14,
    color: colors.text,
    backgroundColor: colors.surface,
    marginTop: 10,
  },
  folderVisRow: {flexDirection: 'row', flexWrap: 'wrap', gap: 6, marginTop: 10},
  folderVisChip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 10,
    paddingVertical: 5,
    borderRadius: 999,
    backgroundColor: colors.surface2,
  },
  folderVisChipOn: {backgroundColor: colors.brand},
  folderVisTxt: {fontSize: 12, color: colors.text2},
  folderErr: {fontSize: 12, color: colors.red, marginTop: 8},
  withheldHint: {fontSize: 12, color: colors.muted, marginTop: -6, marginBottom: 12},
  listLabel: {fontSize: 13, color: colors.muted, marginBottom: 8},
  list: {
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    overflow: 'hidden',
  },
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    paddingHorizontal: 14,
    paddingVertical: 10,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.surface2,
  },
  rowIcon: {
    width: 34,
    height: 34,
    borderRadius: radii.control,
    alignItems: 'center',
    justifyContent: 'center',
  },
  rowTitleLine: {flexDirection: 'row', alignItems: 'center', gap: 6},
  rowTitle: {fontSize: 14, fontWeight: typography.weight.medium, color: colors.text, flexShrink: 1},
  rowSub: {fontSize: 12, color: colors.text2, marginTop: 2},
  badge: {borderRadius: radii.control, paddingHorizontal: 8, paddingVertical: 2},
  badgeText: {fontSize: 11, fontWeight: typography.weight.medium},
  rowDetails: {
    width: 28,
    height: 28,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: radii.control,
  },
  empty: {textAlign: 'center', color: colors.muted, fontSize: 13, marginTop: 50},
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  sheet: {
    width: 480,
    maxWidth: '100%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 20,
    gap: 12,
  },
  dHead: {flexDirection: 'row', alignItems: 'center', gap: 10},
  dIcon: {
    width: 40,
    height: 40,
    borderRadius: radii.control,
    alignItems: 'center',
    justifyContent: 'center',
  },
  dTitle: {fontSize: 16, fontWeight: typography.weight.bold, color: colors.text},
  dMeta: {fontSize: 12.5, color: colors.text2},
  iconBtn: {padding: 7, borderRadius: radii.control, backgroundColor: colors.surface2},
  chipRow: {flexDirection: 'row', flexWrap: 'wrap', gap: 8, alignItems: 'center'},
  chip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 4,
  },
  chipText: {fontSize: 12, fontWeight: typography.weight.medium},
  visMenu: {backgroundColor: colors.surface2, borderRadius: radii.control, padding: 6, gap: 2},
  visOpt: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 8,
    paddingVertical: 8,
    borderRadius: radii.control,
  },
  visOptText: {fontSize: 13, color: colors.text},
  visOptDesc: {fontSize: 11.5, color: colors.muted, marginLeft: 'auto'},
  dSummary: {fontSize: 13.5, color: colors.text, lineHeight: 20},
  mdBox: {backgroundColor: colors.surface2, borderRadius: radii.control, padding: 12},
  linkBtn: {flexDirection: 'row', alignItems: 'center', gap: 6, alignSelf: 'flex-start'},
  linkBtnText: {fontSize: 13, color: colors.brand, fontWeight: typography.weight.medium},
  fileCard: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    padding: 12,
  },
  fileName: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  fileMeta: {fontSize: 11.5, color: colors.muted},
  smallBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 6,
  },
  smallBtnText: {fontSize: 12, color: colors.text2},
  kvBox: {backgroundColor: colors.surface2, borderRadius: radii.control, padding: 12, gap: 8},
  kvRow: {flexDirection: 'row', gap: 12},
  kvK: {fontSize: 12.5, color: colors.muted, width: 70},
  kvV: {fontSize: 13, color: colors.text, flex: 1},
  revealBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 7,
    backgroundColor: colors.red,
    borderRadius: radii.control,
    paddingVertical: 11,
  },
  revealBtnText: {fontSize: 13.5, color: '#fff', fontWeight: typography.weight.medium},
  tr: {flexDirection: 'row'},
  trHead: {borderBottomWidth: StyleSheet.hairlineWidth, borderBottomColor: colors.border},
  td: {
    minWidth: 110,
    paddingHorizontal: 10,
    paddingVertical: 7,
    fontSize: 12.5,
    color: colors.text,
  },
  thh: {fontWeight: typography.weight.bold, color: colors.text2},
  typeGrid: {flexDirection: 'row', gap: 12, marginTop: 6},
  typePick: {
    flex: 1,
    alignItems: 'center',
    gap: 8,
    backgroundColor: colors.surface2,
    borderRadius: radii.card,
    paddingVertical: 16,
  },
  typePickText: {fontSize: 13, color: colors.text, fontWeight: typography.weight.medium},
  fieldLabel: {fontSize: 12, color: colors.muted},
  input: {
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 9,
    fontSize: 13.5,
    color: colors.text,
    backgroundColor: colors.surface,
    ...(Platform.OS === 'web' ? ({outlineStyle: 'none'} as any) : {}),
  },
  textarea: {minHeight: 110, textAlignVertical: 'top'},
  editorModeRow: {
    flexDirection: 'row',
    alignSelf: 'flex-start',
    padding: 3,
    gap: 3,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    marginBottom: 6,
  },
  editorMode: {
    height: 30,
    paddingHorizontal: 10,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    borderRadius: 5,
  },
  editorModeOn: {backgroundColor: colors.brand},
  editorModeText: {fontSize: 12.5, color: colors.text2, fontWeight: typography.weight.medium},
  articlePreview: {
    minHeight: 180,
    maxHeight: 300,
    overflow: 'scroll',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    padding: 12,
    backgroundColor: colors.surface,
  },
  okHint: {fontSize: 12.5, color: colors.green},
  importProgress: {flexDirection: 'row', alignItems: 'center', gap: 8},
  errText: {fontSize: 12.5, color: colors.red},
  fileSelect: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    borderWidth: 1,
    borderColor: colors.border,
    borderStyle: 'dashed',
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 12,
  },
  fileSelectText: {fontSize: 13, color: colors.text2, flex: 1},
  importList: {maxHeight: 190},
  importRow: {
    minHeight: 48,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 9,
    paddingVertical: 7,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  importStatusIcon: {width: 22, alignItems: 'center', justifyContent: 'center'},
  importName: {fontSize: 12.5, color: colors.text, fontWeight: typography.weight.medium},
  importMeta: {fontSize: 11.5, lineHeight: 16, color: colors.muted, marginTop: 1},
  importRetry: {
    height: 28,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 8,
    borderRadius: radii.control,
    backgroundColor: colors.brandSoft,
  },
  importRetryText: {fontSize: 11.5, color: colors.brand, fontWeight: typography.weight.medium},
  visRow: {flexDirection: 'row', gap: 8, flexWrap: 'wrap'},
  visPill: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.pill,
    paddingHorizontal: 12,
    paddingVertical: 7,
    backgroundColor: colors.surface,
  },
  visPillText: {fontSize: 12.5, color: colors.text2},
  visHint: {fontSize: 11.5, color: colors.muted, marginTop: 6},
  gRow: {flexDirection: 'row', alignItems: 'stretch'},
  gHeadCell: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    backgroundColor: colors.surface2,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    paddingHorizontal: 8,
    paddingVertical: 6,
  },
  gHeadInput: {
    flex: 1,
    fontSize: 12.5,
    fontWeight: typography.weight.medium,
    color: colors.text,
    ...(Platform.OS === 'web' ? ({outlineStyle: 'none'} as any) : {}),
  },
  gAddCol: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 3,
    paddingHorizontal: 10,
    justifyContent: 'center',
    backgroundColor: colors.surface2,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  gAddColText: {fontSize: 12, color: colors.text2},
  gCell: {borderWidth: StyleSheet.hairlineWidth, borderColor: colors.border, borderTopWidth: 0},
  gCellInput: {
    paddingHorizontal: 8,
    paddingVertical: 7,
    fontSize: 12.5,
    color: colors.text,
    ...(Platform.OS === 'web' ? ({outlineStyle: 'none'} as any) : {}),
  },
  gRowDel: {justifyContent: 'center', paddingHorizontal: 8},
  gAddRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    alignSelf: 'flex-start',
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 7,
  },
  gHint: {fontSize: 12, color: colors.muted},
  personChip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    backgroundColor: colors.brand + '14',
    borderRadius: radii.pill,
    paddingHorizontal: 10,
    paddingVertical: 5,
  },
  personChipText: {fontSize: 12.5, color: colors.brand, fontWeight: typography.weight.medium},
  peopleMenu: {backgroundColor: colors.surface2, borderRadius: radii.control, padding: 5, gap: 2},
  peopleOpt: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 8,
    paddingVertical: 8,
    borderRadius: radii.control,
  },
  peopleOptName: {fontSize: 13, color: colors.text},
  peopleOptDept: {fontSize: 11.5, color: colors.muted, marginLeft: 'auto'},
  formBtns: {flexDirection: 'row', justifyContent: 'flex-end', gap: 10},
  ghost: {
    paddingVertical: 9,
    paddingHorizontal: 16,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  ghostText: {fontSize: 13, color: colors.text2},
  primary: {
    paddingVertical: 9,
    paddingHorizontal: 18,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
  },
  primaryText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
  danger: {
    paddingVertical: 9,
    paddingHorizontal: 18,
    borderRadius: radii.control,
    backgroundColor: colors.red,
  },
  fwdRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingVertical: 11,
    paddingHorizontal: 6,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  fwdName: {fontSize: 13.5, color: colors.text, flex: 1},
  plainBox: {backgroundColor: '#0f1117', borderRadius: radii.control, padding: 14},
  plainText: {
    fontSize: 14,
    color: '#e5e7eb',
    fontFamily: Platform.OS === 'web' ? 'monospace' : undefined,
  },
  ttlText: {fontSize: 12, color: colors.orange, textAlign: 'center'},
});
