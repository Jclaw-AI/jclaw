import React, {useMemo, useState} from 'react';
import {Pressable, ScrollView, StyleSheet, Text, useWindowDimensions, View} from 'react-native';
import {useQuery} from '@tanstack/react-query';
import {colors, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {MarkdownPreview} from '../../components/MarkdownPreview.web';
import {useI18n} from '../../i18n';
import {
  getAnnouncement,
  listAnnouncements,
  type AnnouncementItem,
} from '../../shared/api/endpoints';
function fmt(value?: string | null) {
  if (!value) return '';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return String(value);
  return new Intl.DateTimeFormat('zh-CN', {
    timeZone: 'Asia/Tokyo',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(d);
}
export function AnnouncementsScreen({
  unreadIds,
  onRead,
  initialId = '',
}: {
  unreadIds: Record<string, string>;
  onRead: (notifId: string) => void;
  initialId?: string;
}) {
  const {t} = useI18n();
  const {width} = useWindowDimensions();
  const narrow = width < 760;
  const [selected, setSelected] = useState(initialId);
  const list = useQuery({
    queryKey: ['announcements'],
    queryFn: () => listAnnouncements(),
    retry: 1,
  });
  const items: AnnouncementItem[] = useMemo(
    () => ((list.data as any)?.items || []) as AnnouncementItem[],
    [list.data],
  );
  const detail = useQuery({
    queryKey: ['announcement', selected],
    queryFn: () => getAnnouncement(selected),
    enabled: Boolean(selected),
    retry: false,
  });
  function open(id: string) {
    setSelected(id);
    const notifId = unreadIds[id];
    if (notifId) onRead(notifId);
  }
  const current = (detail.data as any)?.announcement as AnnouncementItem | undefined;
  const detailGone = Boolean(selected) && !detail.isLoading && !current;
  return (
    <View style={styles.wrap}>
      <View
        style={{
          ...styles.listPane,
          ...(narrow
            ? {width: '100%', flex: 1, maxWidth: '100%', display: selected ? 'none' : 'flex'}
            : {}),
        }}
      >
        <Text style={styles.paneTitle}>{t('nav.announcements')}</Text>
        {list.isLoading ? (
          <Text style={styles.hint}>{t('common.loading')}</Text>
        ) : list.isError ? (
          <Text style={styles.hint}>{t('ann.loadFailed')}</Text>
        ) : items.length === 0 ? (
          <Text style={styles.hint}>{t('ann.empty')}</Text>
        ) : (
          <ScrollView>
            {items.map((item) => {
              const unread = Boolean(unreadIds[String(item.id)]);
              const on = selected === String(item.id);
              return (
                <Pressable
                  key={String(item.id)}
                  onPress={() => open(String(item.id))}
                  style={[styles.row, on && styles.rowOn]}
                >
                  <View style={[styles.dot, !unread && styles.dotRead]} />
                  <View style={styles.rowMain}>
                    <Text numberOfLines={2} style={styles.rowTitle}>
                      {item.pinned ? '📌 ' : ''}
                      {String(item.title || '')}
                    </Text>
                    <Text style={styles.rowMeta}>{fmt(item.publish_at)}</Text>
                  </View>
                </Pressable>
              );
            })}
          </ScrollView>
        )}
      </View>

      <View
        style={{
          ...styles.detailPane,
          minWidth: 0,
          ...(narrow && !selected ? {display: 'none'} : {}),
        }}
      >
        {narrow ? (
          <Pressable
            onPress={() => setSelected('')}
            style={{paddingVertical: 10}}
            accessibilityRole="button"
          >
            <Text style={{color: colors.brand}}>{t('common.back')}</Text>
          </Pressable>
        ) : null}
        {!selected ? (
          <View style={styles.placeholder}>
            <Icon name="megaphone" size={28} color={colors.muted} />
            <Text style={styles.hint}>{t('ann.pickOne')}</Text>
          </View>
        ) : detail.isLoading ? (
          <Text style={styles.hint}>{t('common.loading')}</Text>
        ) : detailGone ? (
          <View style={styles.placeholder}>
            <Text style={styles.detailTitle}>{t('ann.gone')}</Text>
            <Text style={styles.hint}>{t('ann.goneHint')}</Text>
          </View>
        ) : (
          <ScrollView>
            <Text style={styles.detailTitle}>{String(current?.title || '')}</Text>
            <Text style={styles.detailMeta}>{fmt(current?.publish_at)}</Text>
            <MarkdownPreview content={String(current?.content_md || '')} />
          </ScrollView>
        )}
      </View>
    </View>
  );
}
const styles = StyleSheet.create({
  wrap: {flex: 1, flexDirection: 'row'},
  listPane: {width: 320, borderRightWidth: 1, borderRightColor: colors.border, padding: 16},
  detailPane: {flex: 1, padding: 24},
  paneTitle: {...typography.title, marginBottom: 12},
  hint: {...typography.body, color: colors.muted},
  row: {
    flexDirection: 'row',
    gap: 10,
    paddingVertical: 12,
    borderBottomWidth: 1,
    borderBottomColor: colors.border,
  },
  rowOn: {backgroundColor: colors.bg},
  dot: {width: 8, height: 8, borderRadius: 4, marginTop: 6, backgroundColor: colors.red},
  dotRead: {backgroundColor: 'transparent'},
  rowMain: {flex: 1, minWidth: 0},
  rowTitle: {...typography.body, fontWeight: '600'},
  rowMeta: {...typography.caption, color: colors.muted, marginTop: 3},
  placeholder: {alignItems: 'center', justifyContent: 'center', flex: 1, gap: 8},
  detailTitle: {...typography.title, marginBottom: 6},
  detailMeta: {...typography.caption, color: colors.muted, marginBottom: 14},
});
