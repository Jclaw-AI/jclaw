import React, {useEffect, useRef, useState} from 'react';
import {
  ActivityIndicator,
  Image,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import {useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {Lightbox, type LightboxItem} from '../../components/Lightbox';
import {useI18n} from '../../i18n';
import {useAuth} from '../auth/AuthProvider';
import {ApiError} from '../../shared/api/http';
import {apiUrl} from '../../shared/api/config';
import {
  getFeedback,
  listFeedback,
  patchFeedback,
  submitFeedback,
  uploadFile,
} from '../../shared/api/endpoints';
import {friendlyError} from '../../data/friendlyError';
import {
  FEEDBACK_CATEGORIES,
  FEEDBACK_DESC_MAX,
  FEEDBACK_MAX_IMAGES,
  FEEDBACK_REPLY_MAX,
  FEEDBACK_STATUSES,
  FEEDBACK_UPLOAD_SCOPE,
  buildFeedbackContext,
  buildFeedbackPayload,
  categoryLabelKey,
  checkSubmit,
  feedbackListPath,
  feedbackPatch,
  feedbackTime,
  firstLine,
  parseFeedbackDetail,
  parseFeedbackItem,
  parseFeedbackList,
  statusLabelKey,
  statusTone,
  type FeedbackAttachment,
  type FeedbackCategory,
  type FeedbackItem,
  type FeedbackScope,
  type FeedbackStatus,
} from './feedbackModel';
const TONE: Record<ReturnType<typeof statusTone>, string> = {
  orange: colors.orange,
  blue: colors.blue,
  green: colors.green,
  muted: colors.muted,
};
type ShotResult = {
  ok: boolean;
  dataUrl?: string | null;
  error?: string;
};
type DesktopBridge = {
  isDesktopShell?: () => boolean;
  captureRegionAnnotated?: (opts: {hideWindow: boolean}) => Promise<ShotResult>;
};
function desktopBridge(): DesktopBridge | undefined {
  if (typeof window === 'undefined') return undefined;
  return (
    window as unknown as {
      jclawDesktopCallState?: DesktopBridge;
    }
  ).jclawDesktopCallState;
}
function isDesktopShell(): boolean {
  try {
    return desktopBridge()?.isDesktopShell?.() === true;
  } catch {
    return false;
  }
}
function canCapture(): boolean {
  return isDesktopShell() && typeof desktopBridge()?.captureRegionAnnotated === 'function';
}
function pickImages(max: number): Promise<File[]> {
  return new Promise((resolve) => {
    if (Platform.OS !== 'web' || typeof document === 'undefined' || max <= 0) return resolve([]);
    const input = document.createElement('input');
    input.type = 'file';
    input.accept = 'image/*';
    input.multiple = true;
    input.style.position = 'fixed';
    input.style.left = '-9999px';
    input.addEventListener(
      'change',
      () => {
        resolve(Array.from(input.files || []).slice(0, max));
        input.remove();
      },
      {once: true},
    );
    input.addEventListener(
      'cancel',
      () => {
        resolve([]);
        input.remove();
      },
      {once: true},
    );
    document.body.appendChild(input);
    input.click();
  });
}
type Shot = {
  key: string;
  preview: string;
  status: 'uploading' | 'done' | 'failed';
  att?: FeedbackAttachment;
};
let shotSeq = 0;
export function FeedbackPanel({
  initialId,
  page,
  onBack,
}: {
  initialId?: string;
  page: string;
  onBack: () => void;
}) {
  const {t} = useI18n();
  const [openId, setOpenId] = useState(initialId || '');
  if (openId) return <FeedbackDetail id={openId} onBack={() => setOpenId('')} />;
  return (
    <View style={styles.wrap}>
      <Header title={t('feedback.title')} onBack={onBack} />
      <FeedbackForm page={page} />
      <FeedbackList onOpen={setOpenId} />
    </View>
  );
}
function Header({title, onBack}: {title: string; onBack: () => void}) {
  const {t} = useI18n();
  return (
    <View style={styles.header}>
      <Pressable
        onPress={onBack}
        hitSlop={8}
        accessibilityRole="button"
        accessibilityLabel={t('feedback.back')}
        style={({pressed}) => [styles.backBtn, pressed && styles.pressed]}
      >
        <Icon name="chevronLeft" size={16} color={colors.text2} />
        <Text style={styles.backTxt}>{t('feedback.back')}</Text>
      </Pressable>
      <Text style={styles.headerTitle} numberOfLines={1}>
        {title}
      </Text>
    </View>
  );
}
function Segmented<T extends string>({
  options,
  value,
  onChange,
}: {
  options: {
    key: T;
    label: string;
  }[];
  value: T;
  onChange: (k: T) => void;
}) {
  return (
    <View style={styles.seg} accessibilityRole="radiogroup">
      {options.map((o) => {
        const on = o.key === value;
        return (
          <Pressable
            key={o.key}
            onPress={() => onChange(o.key)}
            accessibilityRole="radio"
            accessibilityState={{checked: on}}
            style={[styles.segItem, on && styles.segItemOn]}
          >
            <Text style={[styles.segTxt, on && styles.segTxtOn]}>{o.label}</Text>
          </Pressable>
        );
      })}
    </View>
  );
}
function FeedbackForm({page}: {page: string}) {
  const {t, locale} = useI18n();
  const qc = useQueryClient();
  const [category, setCategory] = useState<FeedbackCategory>('bug');
  const [desc, setDesc] = useState('');
  const [shots, setShots] = useState<Shot[]>([]);
  const [err, setErr] = useState('');
  const [flash, setFlash] = useState('');
  const [capturing, setCapturing] = useState(false);
  const shotsRef = useRef(shots);
  shotsRef.current = shots;
  const capture = canCapture();
  useEffect(
    () => () =>
      shotsRef.current.forEach(
        (s) => s.preview.startsWith('blob:') && URL.revokeObjectURL(s.preview),
      ),
    [],
  );
  const addBlobs = (
    blobs: {
      blob: Blob;
      name: string;
    }[],
  ) => {
    const room = FEEDBACK_MAX_IMAGES - shotsRef.current.length;
    if (room <= 0 || !blobs.length) return;
    setErr('');
    setFlash('');
    for (const {blob, name} of blobs.slice(0, room)) {
      const key = `shot-${Date.now()}-${++shotSeq}`;
      const preview = URL.createObjectURL(blob);
      const mime = blob.type || 'image/png';
      setShots((list) => [...list, {key, preview, status: 'uploading'}]);
      uploadFile(FEEDBACK_UPLOAD_SCOPE, blob, name, mime)
        .then((r) => {
          const id = String(r?.file_id || r?.id || '');
          if (!id) throw new Error(String(r?.error || t('common.uploadNoFileId')));
          const att: FeedbackAttachment = {
            file_id: id,
            name: String(r.name || name),
            mime: String(r.mime || mime),
            url: String(r.url || `/api/resources/files/${encodeURIComponent(id)}`),
          };
          setShots((list) => list.map((s) => (s.key === key ? {...s, status: 'done', att} : s)));
        })
        .catch((e) => {
          setShots((list) => list.map((s) => (s.key === key ? {...s, status: 'failed'} : s)));
          setErr(`${t('feedback.uploadFailed')}: ${friendlyError(e, t, 'feedback:upload')}`);
        });
    }
  };
  const remove = (key: string) => {
    setShots((list) => {
      const s = list.find((x) => x.key === key);
      if (s?.preview.startsWith('blob:')) URL.revokeObjectURL(s.preview);
      return list.filter((x) => x.key !== key);
    });
  };
  const pick = async () => {
    const files = await pickImages(FEEDBACK_MAX_IMAGES - shotsRef.current.length);
    addBlobs(files.map((f) => ({blob: f, name: f.name || 'image.png'})));
  };
  const shoot = async () => {
    const fn = desktopBridge()?.captureRegionAnnotated;
    if (!fn) return;
    setCapturing(true);
    setErr('');
    try {
      const r = await fn.call(desktopBridge(), {hideWindow: false});
      if (!r?.ok) throw new Error(r?.error || '');
      if (!r.dataUrl) return;
      const blob = await (await fetch(r.dataUrl)).blob();
      addBlobs([{blob, name: `screenshot-${Date.now()}.png`}]);
    } catch (e) {
      setErr(
        t('feedback.captureFailed', {
          msg: friendlyError(e, t, 'feedback:capture') || t('mine.retryHint'),
        }),
      );
    } finally {
      setCapturing(false);
    }
  };
  useEffect(() => {
    if (Platform.OS !== 'web' || typeof window === 'undefined') return;
    const onPaste = (e: ClipboardEvent) => {
      const files = Array.from(e.clipboardData?.files || []).filter((f) =>
        f.type.startsWith('image/'),
      );
      if (!files.length) return;
      e.preventDefault();
      addBlobs(files.map((f, i) => ({blob: f, name: f.name || `paste-${Date.now()}-${i}.png`})));
    };
    window.addEventListener('paste', onPaste);
    return () => window.removeEventListener('paste', onPaste);
  }, []);
  const done = shots.filter((s) => s.status === 'done' && s.att).map((s) => s.att!);
  const uploading = shots.filter((s) => s.status === 'uploading').length;
  const check = checkSubmit(desc, done.length, uploading);
  const submit = useMutation({
    mutationFn: () => {
      const scr = typeof window !== 'undefined' ? window.screen : undefined;
      const context = buildFeedbackContext({
        isDesktopShell: isDesktopShell(),
        userAgent: typeof navigator !== 'undefined' ? navigator.userAgent : '',
        page,
        locale,
        screenWidth: scr?.width,
        screenHeight: scr?.height,
      });
      return submitFeedback(
        buildFeedbackPayload({category, description: desc, attachments: done, context}),
      );
    },
    onSuccess: () => {
      shotsRef.current.forEach(
        (s) => s.preview.startsWith('blob:') && URL.revokeObjectURL(s.preview),
      );
      setShots([]);
      setDesc('');
      setCategory('bug');
      setErr('');
      setFlash(t('feedback.submitted'));
      void qc.invalidateQueries({queryKey: ['feedback-list']});
    },
    onError: (e: unknown) => {
      setFlash('');
      setErr(
        e instanceof ApiError && e.status === 429
          ? t('feedback.rateLimited')
          : t('feedback.submitFailed', {msg: friendlyError(e, t, 'feedback:submit')}),
      );
    },
  });
  const onSubmit = () => {
    if (!check.ok) {
      setErr(
        check.reason === 'uploading'
          ? t('feedback.uploading')
          : check.reason === 'tooLong'
            ? t('feedback.tooLong', {max: FEEDBACK_DESC_MAX})
            : t('feedback.needContent'),
      );
      return;
    }
    setErr('');
    submit.mutate();
  };
  const room = FEEDBACK_MAX_IMAGES - shots.length;
  return (
    <View style={styles.card}>
      <Segmented
        options={FEEDBACK_CATEGORIES.map((c) => ({key: c, label: t(categoryLabelKey(c))}))}
        value={category}
        onChange={(c) => {
          setCategory(c);
          setFlash('');
        }}
      />
      <View>
        <TextInput
          style={styles.textarea}
          value={desc}
          onChangeText={(v) => {
            setDesc(v);
            setErr('');
            setFlash('');
          }}
          placeholder={t(
            category === 'suggestion'
              ? 'feedback.descPlaceholderSuggestion'
              : 'feedback.descPlaceholder',
          )}
          placeholderTextColor={colors.muted}
          multiline
          maxLength={FEEDBACK_DESC_MAX}
          textAlignVertical="top"
        />
        {desc.length > FEEDBACK_DESC_MAX * 0.8 ? (
          <Text style={styles.counter}>
            {desc.length}/{FEEDBACK_DESC_MAX}
          </Text>
        ) : null}
      </View>

      <View style={styles.shots}>
        {shots.map((s) => (
          <View key={s.key} style={styles.thumb}>
            <Image source={{uri: s.preview}} style={styles.thumbImg} resizeMode="cover" />
            {s.status === 'uploading' ? (
              <View style={styles.thumbVeil}>
                <ActivityIndicator size="small" color="#fff" />
              </View>
            ) : s.status === 'failed' ? (
              <View style={[styles.thumbVeil, styles.thumbFailed]}>
                <Icon name="alertTriangle" size={16} color="#fff" />
              </View>
            ) : null}
            <Pressable
              onPress={() => remove(s.key)}
              hitSlop={6}
              accessibilityRole="button"
              accessibilityLabel={t('feedback.removeImage')}
              style={styles.thumbX}
            >
              <Icon name="close" size={10} color="#fff" />
            </Pressable>
          </View>
        ))}
        {room > 0 ? (
          <Pressable
            onPress={() => void pick()}
            accessibilityRole="button"
            style={({pressed}) => [styles.addTile, pressed && styles.pressed]}
          >
            <Icon name="paperclip" size={16} color={colors.text2} />
            <Text style={styles.addTxt} numberOfLines={1}>
              {t('feedback.addImage')}
            </Text>
          </Pressable>
        ) : null}
        {room > 0 && capture ? (
          <Pressable
            onPress={() => void shoot()}
            disabled={capturing}
            accessibilityRole="button"
            style={({pressed}) => [
              styles.addTile,
              pressed && styles.pressed,
              capturing && styles.disabled,
            ]}
          >
            {capturing ? (
              <ActivityIndicator size="small" color={colors.text2} />
            ) : (
              <Icon name="camera" size={16} color={colors.text2} />
            )}
            <Text style={styles.addTxt} numberOfLines={1}>
              {t('feedback.capture')}
            </Text>
          </Pressable>
        ) : null}
      </View>
      <Text style={styles.hint}>
        {t(Platform.OS === 'web' ? 'feedback.imagesHintPaste' : 'feedback.imagesHint', {
          max: FEEDBACK_MAX_IMAGES,
        })}
      </Text>

      <View style={styles.footer}>
        <View style={styles.footerMsg}>
          {err ? (
            <Text style={styles.err}>{err}</Text>
          ) : flash ? (
            <Text style={styles.flash}>{flash}</Text>
          ) : null}
        </View>
        <Pressable
          onPress={onSubmit}
          disabled={submit.isPending}
          accessibilityRole="button"
          style={({pressed}) => [
            styles.primaryBtn,
            (!check.ok || submit.isPending) && styles.disabled,
            pressed && styles.primaryPressed,
          ]}
        >
          <Text style={styles.primaryTxt}>
            {submit.isPending ? t('feedback.submitting') : t('feedback.submit')}
          </Text>
        </Pressable>
      </View>
    </View>
  );
}
function useFeedbackList(scope: FeedbackScope) {
  return useQuery({
    queryKey: ['feedback-list', scope],
    queryFn: async () => parseFeedbackList(await listFeedback(feedbackListPath(scope))),
    retry: (n, e) => !(e instanceof ApiError && (e.status === 403 || e.status === 404)) && n < 1,
    staleTime: 30000,
  });
}
function FeedbackList({onOpen}: {onOpen: (id: string) => void}) {
  const {t} = useI18n();
  const [scope, setScope] = useState<FeedbackScope>('mine');
  const mine = useFeedbackList('mine');
  const canHandle = mine.data?.canHandle === true;
  const q = useFeedbackList(canHandle ? scope : 'mine');
  const items = q.data?.items || [];
  return (
    <View style={styles.listWrap}>
      <View style={styles.capRow}>
        <Text style={styles.cap}>
          {canHandle && scope !== 'mine' ? t('feedback.allTitle') : t('feedback.mine')}
        </Text>
        {canHandle ? (
          <Segmented
            options={(['mine', 'pending', 'all'] as FeedbackScope[]).map((k) => ({
              key: k,
              label: t(`feedback.scope.${k}`),
            }))}
            value={scope}
            onChange={setScope}
          />
        ) : null}
      </View>
      <View style={styles.group}>
        {q.isLoading ? (
          <View style={styles.emptyRow}>
            <ActivityIndicator size="small" color={colors.muted} />
          </View>
        ) : q.isError ? (
          <Text style={styles.empty}>{t('feedback.loadFailed')}</Text>
        ) : !items.length ? (
          <Text style={styles.empty}>
            {scope === 'pending' && canHandle ? t('feedback.emptyPending') : t('feedback.empty')}
          </Text>
        ) : (
          items.map((it, i) => (
            <FeedbackRow
              key={it.id}
              item={it}
              showReporter={canHandle && scope !== 'mine'}
              divider={i > 0}
              onPress={() => onOpen(it.id)}
            />
          ))
        )}
      </View>
    </View>
  );
}
function FeedbackRow({
  item,
  showReporter,
  divider,
  onPress,
}: {
  item: FeedbackItem;
  showReporter: boolean;
  divider: boolean;
  onPress: () => void;
}) {
  const {t} = useI18n();
  const line = firstLine(item.description) || t('feedback.onlyImages');
  const when = feedbackTime(item.created_at);
  return (
    <Pressable
      onPress={onPress}
      accessibilityRole="button"
      style={({pressed}) => [styles.row, divider && styles.rowDivider, pressed && styles.pressed]}
    >
      <View
        style={[styles.dot, {backgroundColor: TONE[statusTone(item.status)]}]}
        accessibilityLabel={t(statusLabelKey(item.status))}
      />
      <Text style={styles.rowCat}>{t(categoryLabelKey(item.category))}</Text>
      <Text
        style={[styles.rowText, !item.description.trim() && styles.rowTextMuted]}
        numberOfLines={1}
      >
        {line}
      </Text>
      <Text style={styles.rowTime} numberOfLines={1}>
        {showReporter ? `${item.reporter_name || item.reporter} · ${when}` : when}
      </Text>
      <Icon name="chevronRight" size={14} color={colors.muted} />
    </Pressable>
  );
}
function FeedbackDetail({id, onBack}: {id: string; onBack: () => void}) {
  const {t} = useI18n();
  const {user} = useAuth();
  const qc = useQueryClient();
  const [lightbox, setLightbox] = useState<LightboxItem | null>(null);
  const q = useQuery({
    queryKey: ['feedback', id],
    queryFn: async () => parseFeedbackDetail(await getFeedback(id)),
    retry: (n, e) => !(e instanceof ApiError && (e.status === 403 || e.status === 404)) && n < 1,
  });
  const item = q.data?.item || null;
  const canHandle = q.data?.canHandle === true;
  const notFound =
    (q.error instanceof ApiError && (q.error.status === 404 || q.error.status === 403)) ||
    (q.isSuccess && !item);
  return (
    <View style={styles.wrap}>
      <Header title={t('feedback.detailTitle')} onBack={onBack} />
      {q.isLoading ? (
        <View style={[styles.card, styles.center]}>
          <ActivityIndicator size="small" color={colors.muted} />
        </View>
      ) : notFound ? (
        <View style={styles.card}>
          <Text style={styles.empty}>{t('feedback.notFound')}</Text>
        </View>
      ) : q.isError || !item ? (
        <View style={styles.card}>
          <Text style={styles.empty}>{t('feedback.loadFailed')}</Text>
        </View>
      ) : (
        <>
          <View style={styles.card}>
            <View style={styles.detailHead}>
              <Text style={styles.catTag}>{t(categoryLabelKey(item.category))}</Text>
              <View
                style={[styles.statusPill, {backgroundColor: `${TONE[statusTone(item.status)]}1f`}]}
              >
                <View style={[styles.dot, {backgroundColor: TONE[statusTone(item.status)]}]} />
                <Text style={[styles.statusTxt, {color: TONE[statusTone(item.status)]}]}>
                  {t(statusLabelKey(item.status))}
                </Text>
              </View>
              <View style={styles.flex} />
              <Text style={styles.rowTime}>{feedbackTime(item.created_at)}</Text>
            </View>
            {item.reporter && item.reporter !== user?.username ? (
              <Text style={styles.meta}>
                {t('feedback.reporter', {name: item.reporter_name || item.reporter})}
              </Text>
            ) : null}
            {item.description.trim() ? (
              <Text style={styles.desc} selectable>
                {item.description}
              </Text>
            ) : null}
            {item.attachments.length ? (
              <View style={styles.shots}>
                {item.attachments.map((a) => (
                  <Pressable
                    key={a.file_id || a.url}
                    onPress={() =>
                      setLightbox({
                        url: a.url,
                        name: a.name,
                        mime: a.mime || 'image/png',
                        fileId: a.file_id,
                      })
                    }
                    accessibilityRole="imagebutton"
                    style={styles.thumbLg}
                  >
                    <Image
                      source={{uri: apiUrl(a.url)}}
                      style={styles.thumbImg}
                      resizeMode="cover"
                    />
                  </Pressable>
                ))}
              </View>
            ) : null}
            {canHandle ? <ContextLine ctx={item.context} /> : null}
          </View>

          <Text style={styles.cap}>{t('feedback.reply')}</Text>
          <View style={styles.card}>
            {item.reply.trim() ? (
              <>
                <Text style={styles.desc} selectable>
                  {item.reply}
                </Text>
                {item.handled_by ? (
                  <Text style={styles.meta}>
                    {t('feedback.repliedBy', {name: item.handled_by})}
                  </Text>
                ) : null}
              </>
            ) : (
              <Text style={styles.emptyInline}>{t('feedback.noReply')}</Text>
            )}
          </View>

          {canHandle ? (
            <HandlePanel
              key={item.id}
              item={item}
              onSaved={(next) => {
                qc.setQueryData(['feedback', id], {item: next, canHandle: true});
                void qc.invalidateQueries({queryKey: ['feedback-list']});
              }}
            />
          ) : null}
        </>
      )}
      {lightbox ? <Lightbox item={lightbox} onClose={() => setLightbox(null)} /> : null}
    </View>
  );
}
function ContextLine({ctx}: {ctx: Record<string, string>}) {
  const parts = [
    ctx.platform,
    ctx.app_version && `v${ctx.app_version}${ctx.app_build ? ` (${ctx.app_build})` : ''}`,
    ctx.os_version,
    ctx.device,
    ctx.page,
    ctx.locale,
    ctx.screen,
  ].filter(Boolean);
  if (!parts.length) return null;
  return (
    <Text style={styles.ctx} selectable>
      {parts.join(' · ')}
    </Text>
  );
}
function HandlePanel({item, onSaved}: {item: FeedbackItem; onSaved: (next: FeedbackItem) => void}) {
  const {t} = useI18n();
  const [status, setStatus] = useState<FeedbackStatus>(item.status);
  const [reply, setReply] = useState(item.reply);
  const [err, setErr] = useState('');
  const [flash, setFlash] = useState('');
  const body = feedbackPatch(item, {status, reply});
  const save = useMutation({
    mutationFn: () => patchFeedback(item.id, body || {}),
    onSuccess: (r) => {
      const next = parseFeedbackItem(r?.item) || {...item, ...(body || {})};
      setErr('');
      setFlash(t('feedback.saved'));
      onSaved(next);
    },
    onError: (e: unknown) => {
      setFlash('');
      setErr(t('feedback.saveFailed', {msg: friendlyError(e, t, 'feedback:patch')}));
    },
  });
  return (
    <>
      <Text style={styles.cap}>{t('feedback.handle')}</Text>
      <View style={styles.card}>
        <Segmented
          options={FEEDBACK_STATUSES.map((s) => ({key: s, label: t(statusLabelKey(s))}))}
          value={status}
          onChange={(s) => {
            setStatus(s);
            setFlash('');
          }}
        />
        <TextInput
          style={[styles.textarea, styles.replyInput]}
          value={reply}
          onChangeText={(v) => {
            setReply(v);
            setFlash('');
            setErr('');
          }}
          placeholder={t('feedback.replyPlaceholder')}
          placeholderTextColor={colors.muted}
          multiline
          maxLength={FEEDBACK_REPLY_MAX}
          textAlignVertical="top"
        />
        <View style={styles.footer}>
          <View style={styles.footerMsg}>
            {err ? (
              <Text style={styles.err}>{err}</Text>
            ) : flash ? (
              <Text style={styles.flash}>{flash}</Text>
            ) : null}
          </View>
          <Pressable
            onPress={() => body && save.mutate()}
            disabled={!body || save.isPending}
            accessibilityRole="button"
            style={({pressed}) => [
              styles.primaryBtn,
              (!body || save.isPending) && styles.disabled,
              pressed && styles.primaryPressed,
            ]}
          >
            <Text style={styles.primaryTxt}>
              {save.isPending ? t('mine.updating') : t('feedback.save')}
            </Text>
          </Pressable>
        </View>
      </View>
    </>
  );
}
const styles = StyleSheet.create({
  wrap: {gap: 12},
  flex: {flex: 1},
  center: {alignItems: 'center', justifyContent: 'center', minHeight: 80},
  header: {flexDirection: 'row', alignItems: 'center', gap: 10, minHeight: 32},
  backBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 2,
    paddingVertical: 4,
    paddingRight: 8,
    paddingLeft: 2,
    borderRadius: radii.control,
  },
  backTxt: {
    fontSize: typography.body.fontSize,
    lineHeight: typography.body.lineHeight,
    color: colors.text2,
  },
  headerTitle: {
    flex: 1,
    fontSize: typography.bodyLg.fontSize,
    lineHeight: typography.bodyLg.lineHeight,
    fontWeight: typography.weight.bold,
    color: colors.text,
  },
  pressed: {backgroundColor: colors.surface2},
  disabled: {opacity: 0.45},
  card: {
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    padding: 14,
    gap: 12,
  },
  seg: {
    flexDirection: 'row',
    alignSelf: 'flex-start',
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    padding: 3,
    gap: 2,
  },
  segItem: {paddingHorizontal: 14, paddingVertical: 5, borderRadius: 9},
  segItemOn: {
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  segTxt: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.text2,
  },
  segTxtOn: {color: colors.text, fontWeight: typography.weight.bold},
  textarea: {
    minHeight: 120,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 10,
    fontSize: typography.body.fontSize,
    lineHeight: typography.body.lineHeight,
    color: colors.text,
    backgroundColor: colors.surface2,
  },
  replyInput: {minHeight: 84},
  counter: {
    position: 'absolute',
    right: 10,
    bottom: 6,
    fontSize: typography.caption.fontSize,
    lineHeight: typography.caption.lineHeight,
    color: colors.muted,
  },
  shots: {flexDirection: 'row', flexWrap: 'wrap', gap: 8},
  thumb: {
    width: 72,
    height: 72,
    borderRadius: 10,
    overflow: 'hidden',
    backgroundColor: colors.surface3,
  },
  thumbLg: {
    width: 96,
    height: 96,
    borderRadius: 10,
    overflow: 'hidden',
    backgroundColor: colors.surface3,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  thumbImg: {width: '100%', height: '100%'},
  thumbVeil: {
    position: 'absolute',
    top: 0,
    left: 0,
    right: 0,
    bottom: 0,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: 'rgba(15,23,42,0.35)',
  },
  thumbFailed: {backgroundColor: 'rgba(239,68,68,0.55)'},
  thumbX: {
    position: 'absolute',
    top: 4,
    right: 4,
    width: 18,
    height: 18,
    borderRadius: 9,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: 'rgba(15,23,42,0.6)',
  },
  addTile: {
    width: 72,
    height: 72,
    borderRadius: 10,
    borderWidth: 1,
    borderStyle: 'dashed',
    borderColor: colors.border,
    alignItems: 'center',
    justifyContent: 'center',
    gap: 4,
    paddingHorizontal: 4,
  },
  addTxt: {
    fontSize: typography.caption.fontSize,
    lineHeight: typography.caption.lineHeight,
    color: colors.text2,
  },
  hint: {
    fontSize: typography.caption.fontSize,
    lineHeight: typography.caption.lineHeight,
    color: colors.muted,
    marginTop: -4,
  },
  footer: {flexDirection: 'row', alignItems: 'center', gap: 12},
  footerMsg: {flex: 1, minWidth: 0},
  err: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.red,
  },
  flash: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.green,
    fontWeight: typography.weight.medium,
  },
  primaryBtn: {
    backgroundColor: colors.text,
    borderRadius: radii.pill,
    paddingHorizontal: 22,
    paddingVertical: 9,
  },
  primaryPressed: {opacity: 0.85},
  primaryTxt: {
    fontSize: typography.body.fontSize,
    lineHeight: typography.body.lineHeight,
    color: '#fff',
    fontWeight: typography.weight.bold,
  },
  listWrap: {gap: 12, marginTop: 4},
  capRow: {flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between', gap: 12},
  cap: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.muted,
    paddingHorizontal: 14,
    marginBottom: -4,
  },
  group: {
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    overflow: 'hidden',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 14,
    paddingVertical: 12,
    minHeight: 46,
  },
  rowDivider: {borderTopWidth: StyleSheet.hairlineWidth, borderTopColor: colors.border},
  dot: {width: 8, height: 8, borderRadius: 4},
  rowCat: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.text2,
    fontWeight: typography.weight.medium,
    minWidth: 34,
  },
  rowText: {
    flex: 1,
    minWidth: 0,
    fontSize: typography.body.fontSize,
    lineHeight: typography.body.lineHeight,
    color: colors.text,
  },
  rowTextMuted: {color: colors.muted},
  rowTime: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.muted,
  },
  empty: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.muted,
    paddingHorizontal: 14,
    paddingVertical: 16,
  },
  emptyRow: {paddingVertical: 16, alignItems: 'center'},
  emptyInline: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.muted,
  },
  detailHead: {flexDirection: 'row', alignItems: 'center', gap: 8},
  catTag: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.text2,
    fontWeight: typography.weight.bold,
    backgroundColor: colors.surface2,
    borderRadius: radii.pill,
    paddingHorizontal: 9,
    paddingVertical: 2,
    overflow: 'hidden',
  },
  statusPill: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    borderRadius: radii.pill,
    paddingHorizontal: 9,
    paddingVertical: 2,
  },
  statusTxt: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    fontWeight: typography.weight.medium,
  },
  meta: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.muted,
  },
  desc: {fontSize: typography.body.fontSize, lineHeight: 22, color: colors.text},
  ctx: {
    fontSize: typography.caption.fontSize,
    lineHeight: typography.caption.lineHeight,
    color: colors.muted,
    paddingTop: 8,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
});
