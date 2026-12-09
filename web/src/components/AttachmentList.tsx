import React, {useState} from 'react';
import {Image, Pressable, StyleSheet, Text, View} from 'react-native';
import {colors, radii} from '../theme/tokens';
import {useI18n} from '../i18n';
import {Icon} from './Icon';
import {Lightbox, LightboxItem, isImageAttachment} from './Lightbox';
import {
  formatTransferBytes,
  formatTransferEta,
  formatTransferSpeed,
  type ChatAttachmentTransferPhase,
} from '../shared/api/chatAttachmentTransfer';
export type AttachmentListItem = {
  file_id?: string;
  id?: string;
  name?: string;
  mime?: string;
  mime_type?: string;
  url?: string;
  uploadStatus?: 'queued' | 'uploading' | 'failed';
  uploadLoaded?: number;
  uploadTotal?: number;
  uploadPercent?: number;
  uploadSpeed?: number;
  uploadEta?: number;
  uploadPhase?: ChatAttachmentTransferPhase;
};
function toItem(a: AttachmentListItem): LightboxItem {
  const id = a.file_id || a.id;
  const url = a.url || (id ? '/api/resources/files/' + id : '');
  return {url, downloadUrl: url, name: a.name, mime: a.mime || a.mime_type};
}
export function AttachmentList({
  items,
  size = 88,
  onRemove,
  onCancel,
  onRetry,
}: {
  items?: AttachmentListItem[];
  size?: number;
  onRemove?: (a: AttachmentListItem) => void;
  onCancel?: (a: AttachmentListItem) => void;
  onRetry?: (a: AttachmentListItem) => void;
}) {
  const {t} = useI18n();
  const [box, setBox] = useState<LightboxItem | null>(null);
  const list = Array.isArray(items)
    ? items.filter((a) => a && (a.file_id || a.id || a.url || a.uploadStatus))
    : [];
  if (!list.length) return null;
  return (
    <View style={styles.grid}>
      {list.map((a, i) => {
        const it = toItem(a);
        const isImg = isImageAttachment(it) && !!it.url;
        const isUploading = a.uploadStatus === 'queued' || a.uploadStatus === 'uploading';
        const uploadFailed = a.uploadStatus === 'failed';
        const composerFile = !!onRemove && !isImg && !isUploading && !uploadFailed;
        return (
          <View key={a.file_id || a.id || i} style={styles.item}>
            {isUploading || uploadFailed ? (
              <View style={styles.transferRow}>
                <View
                  style={[styles.transferFileIcon, uploadFailed && styles.transferFileIconFailed]}
                >
                  <Icon
                    name={uploadFailed ? 'alertTriangle' : 'paperclip'}
                    size={16}
                    color={uploadFailed ? colors.red : colors.text2}
                  />
                </View>
                <View style={styles.transferCopy}>
                  <Text
                    style={[styles.transferName, uploadFailed && styles.failedText]}
                    numberOfLines={1}
                  >
                    {a.name || t('common.attachment')}
                  </Text>
                  <Text
                    style={[styles.transferMetaText, uploadFailed && styles.failedText]}
                    numberOfLines={1}
                  >
                    {uploadFailed
                      ? t('common.uploadFailed')
                      : `${a.uploadPhase ? `${t(`chat.attachmentTransfer.${a.uploadPhase}`)} · ` : ''}${a.uploadSpeed ? formatTransferSpeed(a.uploadSpeed) : formatTransferBytes(a.uploadLoaded || 0)}${a.uploadEta != null ? ` · ${formatTransferEta(a.uploadEta)}` : ''}`}
                  </Text>
                </View>
                {isUploading ? (
                  <View
                    style={[
                      styles.transferRing,
                      {
                        background: `conic-gradient(${colors.brand} ${Math.max(0, Math.min(100, a.uploadPercent || 0)) * 3.6}deg, ${colors.border} 0deg)`,
                      } as any,
                    ]}
                  >
                    <View style={styles.transferRingInner}>
                      <Text style={styles.transferPercent}>
                        {Math.round(a.uploadPercent || 0)}%
                      </Text>
                    </View>
                  </View>
                ) : onRetry ? (
                  <Pressable
                    style={styles.retryButton}
                    onPress={() => onRetry(a)}
                    accessibilityLabel={t('common.retry')}
                  >
                    <Text style={styles.retryText}>{t('common.retry')}</Text>
                  </Pressable>
                ) : null}
                {isUploading && onCancel ? (
                  <Pressable
                    style={styles.cancelButton}
                    onPress={() => onCancel(a)}
                    accessibilityLabel={t('common.cancel')}
                  >
                    <Icon name="close" size={14} color={colors.muted} />
                  </Pressable>
                ) : null}
              </View>
            ) : isImg ? (
              <Pressable onPress={() => setBox(it)}>
                <Image
                  source={{uri: it.url}}
                  style={[styles.thumb, {width: size, height: size}]}
                  resizeMode="cover"
                />
              </Pressable>
            ) : (
              <Pressable
                style={composerFile ? styles.pendingFileRow : styles.chip}
                onPress={() => setBox(it)}
              >
                <View style={composerFile ? styles.pendingFileIcon : undefined}>
                  <Icon name="paperclip" size={composerFile ? 16 : 13} color={colors.text2} />
                </View>
                <Text
                  style={composerFile ? styles.pendingFileName : styles.chipText}
                  numberOfLines={1}
                >
                  {a.name || t('common.attachment')}
                </Text>
                {composerFile ? (
                  <Pressable
                    style={styles.pendingFileRemove}
                    onPress={(event) => {
                      (event as any)?.stopPropagation?.();
                      onRemove?.(a);
                    }}
                    accessibilityLabel={t('common.close')}
                  >
                    <Icon name="close" size={14} color={colors.muted} />
                  </Pressable>
                ) : null}
              </Pressable>
            )}
            {onRemove && !isUploading && !composerFile ? (
              <Pressable style={styles.remove} onPress={() => onRemove(a)} hitSlop={6}>
                <Text style={styles.removeText}>✕</Text>
              </Pressable>
            ) : null}
          </View>
        );
      })}
      {box ? <Lightbox item={box} onClose={() => setBox(null)} /> : null}
    </View>
  );
}
const styles = StyleSheet.create({
  grid: {flexDirection: 'row', flexWrap: 'wrap', gap: 8},
  item: {position: 'relative'},
  thumb: {borderRadius: radii.card, backgroundColor: colors.surface2},
  chip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 7,
    maxWidth: 200,
  },
  chipText: {fontSize: 12.5, color: colors.text2},
  pendingFileRow: {
    width: 276,
    minHeight: 50,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
    paddingVertical: 6,
  },
  pendingFileIcon: {
    width: 34,
    height: 34,
    borderRadius: 7,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  pendingFileName: {flex: 1, minWidth: 0, fontSize: 12.5, fontWeight: '600', color: colors.text},
  pendingFileRemove: {width: 30, height: 34, alignItems: 'center', justifyContent: 'center'},
  failedText: {color: colors.red},
  transferRow: {
    width: 276,
    minHeight: 58,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
    paddingVertical: 8,
  },
  transferFileIcon: {
    width: 34,
    height: 34,
    borderRadius: 7,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  transferFileIconFailed: {backgroundColor: 'rgba(220,38,38,0.08)'},
  transferCopy: {flex: 1, minWidth: 0},
  transferName: {fontSize: 12.5, fontWeight: '600', color: colors.text},
  transferPercent: {
    fontSize: 9,
    fontVariant: ['tabular-nums'],
    color: colors.text2,
    fontWeight: '600',
  },
  transferMetaText: {fontSize: 10.5, color: colors.muted, fontVariant: ['tabular-nums']},
  transferRing: {
    width: 38,
    height: 38,
    borderRadius: 19,
    padding: 3,
    alignItems: 'center',
    justifyContent: 'center',
  },
  transferRingInner: {
    width: 32,
    height: 32,
    borderRadius: 16,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface,
  },
  retryButton: {
    minHeight: 32,
    paddingHorizontal: 8,
    alignItems: 'center',
    justifyContent: 'center',
  },
  retryText: {fontSize: 11.5, color: colors.brand, fontWeight: '600'},
  cancelButton: {width: 28, height: 32, alignItems: 'center', justifyContent: 'center'},
  remove: {
    position: 'absolute',
    top: -6,
    right: -6,
    width: 20,
    height: 20,
    borderRadius: 10,
    backgroundColor: 'rgba(0,0,0,0.6)',
    alignItems: 'center',
    justifyContent: 'center',
  },
  removeText: {color: '#fff', fontSize: 11, lineHeight: 13},
});
