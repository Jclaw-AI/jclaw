import React, {useEffect, useState} from 'react';
import {
  ActivityIndicator,
  Image,
  Modal,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import {colors, radii, typography} from '../theme/tokens';
import {Icon} from '../components/Icon';
import {useI18n} from '../i18n';
import {MarkdownPreview} from './MarkdownPreview';
import {
  ApiError,
  applyRenewedSessionFromHeaders,
  applySessionHeaders,
  fetchWithTimeout,
} from '../shared/api/http';
type TransferFailure = '' | 'noAccess' | 'session' | 'other';
function transferFailure(error: unknown): TransferFailure {
  const status = error instanceof ApiError ? error.status : 0;
  if (status === 403 || status === 404) return 'noAccess';
  if (status === 401) return 'session';
  return 'other';
}
import {
  downloadChatAttachment,
  formatTransferBytes,
  formatTransferEta,
  formatTransferSpeed,
  prefetchChatAttachment,
  reportChatAttachmentPlaybackFallback,
  resolveChatAttachmentPlayback,
  type TransferProgress,
} from '../shared/api/chatAttachmentTransfer';
export type LightboxItem = {
  url?: string;
  downloadUrl?: string;
  name?: string;
  mime?: string;
  kind?: string;
  resourceId?: string;
  fileId?: string;
  channelId?: string;
  etag?: string;
  hash?: string;
  prepared?: boolean;
  preparedBlob?: Blob;
  sizeBytes?: number;
  thumbnailUrl?: string;
  originPostId?: string;
};
function absUrl(raw?: string): string {
  const v = (raw || '').trim();
  if (!v) return '';
  if (Platform.OS === 'web' && typeof window !== 'undefined') {
    try {
      return new URL(v, window.location.origin).toString();
    } catch {
      return v;
    }
  }
  return v;
}
function extTest(
  a: {
    name?: string;
    url?: string;
  },
  re: RegExp,
): boolean {
  return re.test((a.name || '').toLowerCase()) || re.test((a.url || '').toLowerCase());
}
export function isImageAttachment(a: {
  mime?: string;
  kind?: string;
  name?: string;
  url?: string;
}): boolean {
  if (a.kind === 'image') return true;
  if (a.mime && a.mime.startsWith('image/')) return true;
  return extTest(a, /\.(png|jpe?g|gif|webp|bmp|svg|heic|heif)(\?|$)/);
}
function isVideoAttachment(a: LightboxItem): boolean {
  if (a.kind === 'video') return true;
  if (a.mime && a.mime.startsWith('video/')) return true;
  return extTest(a, /\.(mp4|webm|mov|m4v|ogv|mkv)(\?|$)/);
}
function isAudioAttachment(a: LightboxItem): boolean {
  if (a.kind === 'audio') return true;
  if (a.mime && a.mime.startsWith('audio/')) return true;
  return extTest(a, /\.(mp3|wav|m4a|ogg|aac|flac)(\?|$)/);
}
function isPdfAttachment(a: LightboxItem): boolean {
  if (a.mime === 'application/pdf') return true;
  return extTest(a, /\.pdf(\?|$)/);
}
function isMarkdownAttachment(a: LightboxItem): boolean {
  const mime = (a.mime || '').toLowerCase();
  if (mime === 'text/markdown' || mime === 'text/x-markdown') return true;
  return extTest(a, /\.(md|markdown)(\?|$)/);
}
function isTextAttachment(a: LightboxItem): boolean {
  if (
    a.mime &&
    (a.mime.startsWith('text/') || a.mime === 'application/json' || a.mime === 'application/xml')
  )
    return true;
  return extTest(a, /\.(txt|log|md|markdown|csv|tsv|json|xml|ya?ml|ini|conf|html?|css|tex)(\?|$)/);
}
function directDownload(url: string, name?: string) {
  if (Platform.OS !== 'web' || typeof document === 'undefined') return;
  const a = document.createElement('a');
  a.href = url;
  a.download = name || '';
  a.rel = 'noopener';
  a.style.display = 'none';
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
}
function parseContentDispositionFilename(header = ''): string {
  const raw = String(header || '').trim();
  if (!raw) return '';
  const utf8Match = raw.match(/filename\*\s*=\s*UTF-8''([^;]+)/i);
  if (utf8Match && utf8Match[1]) {
    const encoded = utf8Match[1].trim().replace(/^"(.*)"$/, '$1');
    try {
      return decodeURIComponent(encoded);
    } catch {
      return encoded;
    }
  }
  const plainMatch = raw.match(/filename\s*=\s*([^;]+)/i);
  if (!plainMatch || !plainMatch[1]) return '';
  return plainMatch[1].trim().replace(/^"(.*)"$/, '$1');
}
function sanitizeDownloadFilename(value = '', fallbackName = 'attachment'): string {
  const base = String(value || fallbackName || 'attachment')
    .replace(/[\\/:*?\x22<>|\u0000-\u001f]+/g, '_')
    .replace(/^\.+/, '')
    .trim();
  return base || String(fallbackName || 'attachment').trim() || 'attachment';
}
async function saveToLocal(rawUrl: string, name?: string) {
  if (Platform.OS !== 'web' || typeof document === 'undefined') return;
  const url = absUrl(rawUrl);
  if (!url) return;
  try {
    const headers = new Headers();
    const sameOrigin =
      typeof window === 'undefined' ||
      new URL(url, window.location.origin).origin === window.location.origin;
    if (sameOrigin) applySessionHeaders(headers);
    const response = await fetchWithTimeout(
      url,
      {
        credentials: sameOrigin ? 'include' : 'omit',
        headers,
      },
      180000,
    );
    if (sameOrigin) applyRenewedSessionFromHeaders(response.headers);
    if (response.status === 401 || response.status === 403 || response.status === 404) return;
    if (!response.ok) {
      throw new Error('download failed: HTTP ' + response.status);
    }
    const blob = await response.blob();
    const filename = sanitizeDownloadFilename(
      parseContentDispositionFilename(response.headers?.get?.('content-disposition') || ''),
      name || 'attachment',
    );
    const objectUrl = URL.createObjectURL(blob);
    directDownload(objectUrl, filename);
    setTimeout(() => URL.revokeObjectURL(objectUrl), 30 * 1000);
    return;
  } catch {
    directDownload(url, name);
  }
}
type LightboxProps =
  | {
      items: LightboxItem[];
      index: number;
      onIndexChange(index: number): void;
      onClose: () => void;
      item?: never;
    }
  | {
      item: LightboxItem;
      onClose: () => void;
      items?: never;
      index?: never;
      onIndexChange?: never;
    };
export function Lightbox(props: LightboxProps) {
  const {t} = useI18n();
  const items = props.items || [props.item];
  const index = props.index || 0;
  const onIndexChange = props.onIndexChange || (() => undefined);
  const onClose = props.onClose;
  const item = items[index];
  const [scale, setScale] = useState(1);
  const url = absUrl(item.url || item.downloadUrl);
  const saveUrl = absUrl(item.downloadUrl || item.url);
  const image = isImageAttachment(item);
  const video = !image && isVideoAttachment(item);
  const audio = !image && !video && isAudioAttachment(item);
  const pdf = !image && !video && !audio && isPdfAttachment(item);
  const markdown = !image && !video && !audio && !pdf && isMarkdownAttachment(item);
  const text = !image && !video && !audio && !pdf && !markdown && isTextAttachment(item);
  const web = Platform.OS === 'web';
  const streamingMedia = web && (image || video || audio);
  const [markdownState, setMarkdownState] = useState<'idle' | 'loading' | 'ready' | 'error'>(
    'idle',
  );
  const [markdownContent, setMarkdownContent] = useState('');
  const [transferAttempt, setTransferAttempt] = useState(0);
  const [transferState, setTransferState] = useState<'idle' | 'loading' | 'ready' | 'error'>(
    'idle',
  );
  const [failure, setFailure] = useState<TransferFailure>('');
  const [transferProgress, setTransferProgress] = useState<TransferProgress>({
    loaded: 0,
    total: 0,
    bytesPerSecond: 0,
  });
  const [contentUrl, setContentUrl] = useState('');
  const [contentBlob, setContentBlob] = useState<Blob | null>(null);
  const [mediaFallbackUrl, setMediaFallbackUrl] = useState('');
  useEffect(() => {
    if (!web || !url) return;
    if (item.prepared) {
      setContentUrl(url);
      setContentBlob(item.preparedBlob || null);
      setTransferState('ready');
      if (markdown && item.preparedBlob) {
        setMarkdownState('loading');
        item.preparedBlob
          .text()
          .then((content) => {
            setMarkdownContent(content);
            setMarkdownState('ready');
          })
          .catch(() => setMarkdownState('error'));
      }
      return;
    }
    const controller = new AbortController();
    let objectUrl = '';
    let active = true;
    setTransferState('loading');
    setTransferProgress({loaded: 0, total: 0, bytesPerSecond: 0});
    setContentBlob(null);
    setContentUrl('');
    setMediaFallbackUrl('');
    const identity = {
      url,
      fileId: item.fileId,
      channelId: item.channelId,
      etag: item.etag,
      hash: item.hash,
    };
    const transfer = streamingMedia
      ? resolveChatAttachmentPlayback(identity, controller.signal).then((result) => {
          if (!active) return;
          if (result.blob) {
            objectUrl = URL.createObjectURL(result.blob);
            setContentBlob(result.blob);
            setContentUrl(objectUrl);
          } else {
            setContentUrl(absUrl(result.url));
            setMediaFallbackUrl(absUrl(result.fallbackUrl));
          }
          setTransferState('ready');
        })
      : downloadChatAttachment(identity, {
          signal: controller.signal,
          onProgress: (progress) => active && setTransferProgress(progress),
        }).then(async (result) => {
          if (!active) return;
          objectUrl = URL.createObjectURL(result.blob);
          setContentBlob(result.blob);
          setContentUrl(objectUrl);
          if (markdown) {
            setMarkdownState('loading');
            setMarkdownContent(await result.blob.text());
            setMarkdownState('ready');
          }
          setTransferState('ready');
        });
    transfer.catch((error) => {
      if (!active || error?.name === 'AbortError') return;
      setTransferState('error');
      setFailure(transferFailure(error));
      if (markdown) setMarkdownState('error');
    });
    return () => {
      active = false;
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [
    web,
    url,
    item.fileId,
    item.channelId,
    item.etag,
    item.hash,
    item.prepared,
    item.preparedBlob,
    markdown,
    streamingMedia,
    transferAttempt,
  ]);
  const previewUrl = contentUrl || url;
  const saveCurrent = () =>
    contentBlob && contentUrl
      ? directDownload(contentUrl, item.name)
      : saveToLocal(contentUrl || saveUrl, item.name);
  const useMediaFallback = () => {
    if (!mediaFallbackUrl || contentUrl === mediaFallbackUrl) return;
    reportChatAttachmentPlaybackFallback(mediaFallbackUrl);
    setContentUrl(mediaFallbackUrl);
  };
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose();
      if (event.key === 'ArrowLeft' && index > 0) onIndexChange(index - 1);
      if (event.key === 'ArrowRight' && index < items.length - 1) onIndexChange(index + 1);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [index, items.length, onClose, onIndexChange]);
  useEffect(() => {
    setScale(1);
  }, [index]);
  useEffect(() => {
    for (const neighbor of [items[index - 1], items[index + 1]]) {
      if (!neighbor) continue;
      const neighborUrl = absUrl(neighbor.url || neighbor.downloadUrl);
      if (!neighborUrl) continue;
      prefetchChatAttachment(
        {
          url: neighborUrl,
          fileId: neighbor.fileId,
          channelId: neighbor.channelId,
          etag: neighbor.etag,
          hash: neighbor.hash,
        },
        neighbor.sizeBytes,
      );
    }
  }, [index, items]);
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <View style={[styles.root, video && styles.rootVideo]}>
        <View style={[styles.bar, !video && styles.barDocument]}>
          <Text style={[styles.name, !video && styles.nameDocument]} numberOfLines={1}>
            {item.name || t('lightbox.attachment')}
          </Text>
          {items.length > 1 ? (
            <Text style={[styles.counter, !video && styles.counterDocument]}>
              {index + 1} / {items.length}
            </Text>
          ) : null}
          <View style={{flex: 1}} />
          {image ? (
            <>
              <Pressable
                style={[styles.barBtn, styles.barBtnDocument]}
                onPress={() => setScale((s) => Math.max(0.25, +(s - 0.25).toFixed(2)))}
              >
                <Text style={[styles.barBtnText, styles.barBtnTextDocument]}>－</Text>
              </Pressable>
              <Pressable style={[styles.barBtn, styles.barBtnDocument]} onPress={() => setScale(1)}>
                <Text style={[styles.barBtnText, styles.barBtnTextDocument]}>
                  {Math.round(scale * 100)}%
                </Text>
              </Pressable>
              <Pressable
                style={[styles.barBtn, styles.barBtnDocument]}
                onPress={() => setScale((s) => Math.min(4, +(s + 0.25).toFixed(2)))}
              >
                <Text style={[styles.barBtnText, styles.barBtnTextDocument]}>＋</Text>
              </Pressable>
            </>
          ) : null}
          <Pressable style={[styles.barBtn, !video && styles.barBtnDocument]} onPress={saveCurrent}>
            <Icon name="download" size={15} color={video ? '#fff' : colors.text2} />
            <Text style={[styles.barBtnText, !video && styles.barBtnTextDocument]}>
              {t('common.save')}
            </Text>
          </Pressable>
          <Pressable
            style={[styles.barBtn, !video && styles.barBtnDocument]}
            onPress={onClose}
            accessibilityLabel={t('common.close')}
          >
            <Icon name="close" size={16} color={video ? '#fff' : colors.text2} />
          </Pressable>
        </View>
        <Pressable style={styles.body} onPress={onClose}>
          {web && transferState !== 'ready' ? (
            <Pressable
              onPress={(e) => (e as any).stopPropagation?.()}
              style={styles.transferInline}
            >
              <View style={styles.transferIcon}>
                <Icon
                  name="download"
                  size={23}
                  color={transferState === 'error' ? colors.red : colors.brand}
                />
              </View>
              <Text style={styles.transferTitle}>
                {transferState === 'error'
                  ? t('lightbox.downloadFailed')
                  : t('lightbox.downloading')}
              </Text>
              {transferState === 'error' && (failure === 'noAccess' || failure === 'session') ? (
                <Text style={styles.transferMeta}>
                  {t(failure === 'noAccess' ? 'lightbox.noAccess' : 'lightbox.sessionExpired')}
                </Text>
              ) : null}
              {transferState === 'loading' ? (
                <>
                  <Text style={styles.transferPercent}>
                    {transferProgress.percent != null
                      ? `${Math.round(transferProgress.percent)}%`
                      : formatTransferBytes(transferProgress.loaded)}
                  </Text>
                  <View style={styles.transferTrack}>
                    <View
                      style={[
                        styles.transferFill,
                        {width: `${Math.max(2, Math.min(100, transferProgress.percent || 0))}%`},
                      ]}
                    />
                  </View>
                  <View style={styles.transferMetaRow}>
                    <Text style={styles.transferMeta}>
                      {formatTransferBytes(transferProgress.loaded)}
                      {transferProgress.total
                        ? ` / ${formatTransferBytes(transferProgress.total)}`
                        : ''}
                    </Text>
                    <Text style={styles.transferMeta}>
                      {transferProgress.bytesPerSecond
                        ? formatTransferSpeed(transferProgress.bytesPerSecond)
                        : ''}
                      {transferProgress.etaSeconds != null
                        ? ` · ${formatTransferEta(transferProgress.etaSeconds)}`
                        : ''}
                    </Text>
                  </View>
                  <Pressable style={styles.transferGhostButton} onPress={onClose}>
                    <Text style={styles.transferGhostText}>{t('common.cancel')}</Text>
                  </Pressable>
                </>
              ) : failure === 'noAccess' ? (
                <Pressable style={styles.transferGhostButton} onPress={onClose}>
                  <Text style={styles.transferGhostText}>{t('common.close')}</Text>
                </Pressable>
              ) : (
                <Pressable
                  style={styles.primary}
                  onPress={() => {
                    setFailure('');
                    setTransferAttempt((value) => value + 1);
                  }}
                >
                  <Text style={styles.primaryText}>{t('common.retry')}</Text>
                </Pressable>
              )}
            </Pressable>
          ) : image ? (
            <ScrollView
              style={{flex: 1, width: '100%'}}
              contentContainerStyle={styles.scrollInner}
              maximumZoomScale={4}
              minimumZoomScale={1}
              horizontal={false}
            >
              <Pressable onPress={(e) => (e as any).stopPropagation?.()}>
                <Image
                  source={{uri: previewUrl}}
                  style={{width: 720 * scale, height: 540 * scale, maxWidth: '100%'}}
                  resizeMode="contain"
                  onError={useMediaFallback}
                />
              </Pressable>
            </ScrollView>
          ) : web && video ? (
            <Pressable onPress={(e) => (e as any).stopPropagation?.()} style={styles.mediaWrap}>
              {React.createElement('video', {
                src: previewUrl,
                controls: true,
                autoPlay: true,
                playsInline: true,
                onError: useMediaFallback,
                style: {
                  maxWidth: '92vw',
                  maxHeight: '82vh',
                  borderRadius: 10,
                  background: '#000',
                  outline: 'none',
                },
              })}
            </Pressable>
          ) : web && audio ? (
            <Pressable onPress={(e) => (e as any).stopPropagation?.()} style={styles.fileCard}>
              <Icon name="mic" size={28} color={colors.text2} />
              <Text style={styles.fileName}>{item.name || t('lightbox.audio')}</Text>
              {React.createElement('audio', {
                src: previewUrl,
                controls: true,
                autoPlay: true,
                onError: useMediaFallback,
                style: {width: 280},
              })}
            </Pressable>
          ) : web && markdown && markdownState !== 'error' ? (
            <Pressable onPress={(e) => (e as any).stopPropagation?.()} style={styles.markdownWrap}>
              {markdownState === 'ready' ? (
                <ScrollView
                  style={styles.markdownScroll}
                  contentContainerStyle={styles.markdownInner}
                >
                  <MarkdownPreview content={markdownContent} emptyText={t('lib.noContent')} />
                </ScrollView>
              ) : (
                <ActivityIndicator color={colors.brand} />
              )}
            </Pressable>
          ) : web && (pdf || text) ? (
            <Pressable onPress={(e) => (e as any).stopPropagation?.()} style={styles.docWrap}>
              {React.createElement('iframe', {
                src: previewUrl,
                title: item.name || (pdf ? 'PDF' : 'document'),
                sandbox: text ? '' : undefined,
                style: {
                  width: '90vw',
                  height: '85vh',
                  border: 'none',
                  borderRadius: 10,
                  background: '#fff',
                },
              })}
            </Pressable>
          ) : (
            <Pressable style={styles.fileCard} onPress={(e) => (e as any).stopPropagation?.()}>
              <Icon name="paperclip" size={28} color={colors.text2} />
              <Text style={styles.fileName}>{item.name || t('lightbox.attachment')}</Text>
              <Text style={styles.fileMime}>{item.mime || ''}</Text>
              <Text style={styles.fileHint}>{t('lightbox.noPreviewHint')}</Text>
              <Pressable style={styles.primary} onPress={saveCurrent}>
                <Text style={styles.primaryText}>{t('lightbox.saveToLocal')}</Text>
              </Pressable>
            </Pressable>
          )}
          {index > 0 ? (
            <Pressable
              style={[styles.stepButton, !video && styles.stepButtonLight, styles.stepLeft]}
              onPress={(e) => {
                (e as any).stopPropagation?.();
                onIndexChange(index - 1);
              }}
            >
              <Icon name="chevronLeft" size={25} color={video ? '#fff' : colors.text2} />
            </Pressable>
          ) : null}
          {index < items.length - 1 ? (
            <Pressable
              style={[styles.stepButton, !video && styles.stepButtonLight, styles.stepRight]}
              onPress={(e) => {
                (e as any).stopPropagation?.();
                onIndexChange(index + 1);
              }}
            >
              <Icon name="chevronRight" size={25} color={video ? '#fff' : colors.text2} />
            </Pressable>
          ) : null}
        </Pressable>
        {items.length > 1 ? (
          <View style={[styles.filmstrip, !video && styles.filmstripDocument]}>
            {items.slice(Math.max(0, index - 3), index + 4).map((entry, offset) => {
              const actual = Math.max(0, index - 3) + offset;
              const thumb = entry.thumbnailUrl || (isImageAttachment(entry) ? entry.url : '');
              return (
                <Pressable
                  key={`${attachmentIdentity(entry)}-${actual}`}
                  onPress={() => onIndexChange(actual)}
                  style={[styles.filmItem, actual === index && styles.filmItemOn]}
                >
                  {thumb ? (
                    <Image
                      source={{uri: absUrl(thumb)}}
                      style={styles.filmImage}
                      resizeMode="cover"
                    />
                  ) : (
                    <Icon
                      name={isVideoAttachment(entry) ? 'video' : 'paperclip'}
                      size={17}
                      color={actual === index ? colors.brand : colors.muted}
                    />
                  )}
                </Pressable>
              );
            })}
          </View>
        ) : null}
      </View>
    </Modal>
  );
}
const styles = StyleSheet.create({
  root: {flex: 1, backgroundColor: '#f6f7f9'},
  rootVideo: {backgroundColor: '#111318'},
  bar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 16,
    paddingVertical: 12,
  },
  barDocument: {
    backgroundColor: '#fff',
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  name: {color: '#fff', fontSize: 13, fontWeight: typography.weight.medium, maxWidth: 280},
  nameDocument: {color: colors.text},
  counter: {color: 'rgba(255,255,255,0.62)', fontSize: 12},
  counterDocument: {color: colors.muted},
  barBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    backgroundColor: 'rgba(255,255,255,0.16)',
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 6,
  },
  barBtnText: {color: '#fff', fontSize: 13, fontWeight: typography.weight.medium},
  barBtnDocument: {backgroundColor: colors.surface2},
  barBtnTextDocument: {color: colors.text2},
  body: {flex: 1, alignItems: 'center', justifyContent: 'center', padding: 12},
  scrollInner: {
    alignItems: 'center',
    justifyContent: 'center',
    minHeight: '100%',
    paddingVertical: 12,
  },
  fileCard: {
    alignItems: 'center',
    gap: 10,
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 30,
    minWidth: 260,
    maxWidth: 360,
  },
  fileName: {
    fontSize: 15,
    fontWeight: typography.weight.bold,
    color: colors.text,
    textAlign: 'center',
  },
  fileMime: {fontSize: 12, color: colors.muted},
  fileHint: {fontSize: 12, color: colors.muted, textAlign: 'center'},
  transferInline: {
    width: 390,
    maxWidth: '86%',
    backgroundColor: '#fff',
    borderRadius: 8,
    paddingHorizontal: 24,
    paddingVertical: 22,
    alignItems: 'center',
    gap: 11,
  },
  transferIcon: {
    width: 44,
    height: 44,
    borderRadius: 22,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  transferTitle: {fontSize: 14, fontWeight: typography.weight.bold, color: colors.text},
  transferPercent: {
    fontSize: 26,
    fontWeight: typography.weight.bold,
    fontVariant: ['tabular-nums'],
    color: colors.text,
  },
  transferTrack: {
    width: '100%',
    height: 6,
    borderRadius: 3,
    overflow: 'hidden',
    backgroundColor: colors.surface2,
  },
  transferFill: {height: 6, borderRadius: 3, backgroundColor: colors.brand},
  transferMetaRow: {width: '100%', flexDirection: 'row', justifyContent: 'space-between', gap: 10},
  transferMeta: {fontSize: 11.5, color: colors.muted, fontVariant: ['tabular-nums']},
  transferGhostButton: {paddingHorizontal: 14, paddingVertical: 7},
  transferGhostText: {fontSize: 12.5, color: colors.text2, fontWeight: typography.weight.medium},
  mediaWrap: {alignItems: 'center', justifyContent: 'center'},
  docWrap: {alignItems: 'center', justifyContent: 'center', width: '100%'},
  markdownWrap: {
    width: '90%',
    height: '85%',
    borderRadius: 10,
    overflow: 'hidden',
    backgroundColor: '#fff',
    alignItems: 'stretch',
    justifyContent: 'center',
  },
  markdownScroll: {flex: 1},
  markdownInner: {padding: 24},
  primary: {
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 20,
    paddingVertical: 10,
    marginTop: 6,
  },
  primaryText: {color: '#fff', fontSize: 13, fontWeight: typography.weight.bold},
  ghost: {
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 18,
    paddingVertical: 10,
    marginTop: 6,
  },
  ghostText: {color: colors.text, fontSize: 13, fontWeight: typography.weight.medium},
  stepButton: {
    position: 'absolute',
    top: '50%',
    marginTop: -22,
    width: 44,
    height: 44,
    borderRadius: 22,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: 'rgba(255,255,255,0.14)',
  },
  stepButtonLight: {
    backgroundColor: 'rgba(255,255,255,0.96)',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  stepLeft: {left: 18},
  stepRight: {right: 18},
  filmstrip: {
    height: 76,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 8,
    paddingHorizontal: 16,
    backgroundColor: 'rgba(0,0,0,0.2)',
  },
  filmstripDocument: {
    backgroundColor: '#fff',
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  filmItem: {
    width: 52,
    height: 52,
    borderRadius: 6,
    borderWidth: 2,
    borderColor: 'transparent',
    backgroundColor: colors.surface2,
    overflow: 'hidden',
    alignItems: 'center',
    justifyContent: 'center',
  },
  filmItemOn: {borderColor: colors.brand},
  filmImage: {width: '100%', height: '100%'},
});
function attachmentIdentity(item: LightboxItem) {
  return item.fileId || item.hash || item.url || item.name || 'attachment';
}
