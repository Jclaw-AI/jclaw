import React, {useState} from 'react';
import {Pressable, StyleSheet, Text, View} from 'react-native';
import {useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {Avatar} from '../../components/Avatar';
import {AttachmentList} from '../../components/AttachmentList';
import {AutoGrowInput} from '../../components/AutoGrowInput';
import {LinkifiedText} from '../../components/LinkifiedText';
import {useI18n} from '../../i18n';
import {useAttachments} from '../../data/attachments';
import {listTaskComments, postTaskComment} from '../../shared/api/endpoints';
const fmt = (s?: string) => {
  if (!s) return '';
  try {
    return new Date(s).toLocaleString('zh-CN', {
      timeZone: 'Asia/Tokyo',
      month: 'numeric',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
    });
  } catch {
    return s.slice(5, 16).replace('T', ' ');
  }
};
export function PlanComments({taskId, demo}: {taskId: string; demo?: boolean}) {
  const {t} = useI18n();
  const qc = useQueryClient();
  const att = useAttachments('task');
  const [text, setText] = useState('');
  const q = useQuery({
    queryKey: ['task-comments', taskId],
    queryFn: () => listTaskComments(taskId),
    enabled: !demo && !!taskId,
  });
  const post = useMutation({
    mutationFn: () =>
      postTaskComment(taskId, text.trim(), att.items.length ? att.items : undefined),
    onSuccess: () => {
      setText('');
      att.clear();
      qc.invalidateQueries({queryKey: ['task-comments', taskId]});
    },
  });
  const comments = (q.data?.comments || []) as any[];
  if (demo) return null;
  return (
    <View style={styles.wrap}>
      <Text style={styles.head}>{t('plan.opinions')}</Text>
      {comments.length === 0 ? <Text style={styles.empty}>{t('plan.opinionEmpty')}</Text> : null}
      {comments.map((c, i) => (
        <View key={i} style={styles.cmt}>
          <View style={styles.cmtTop}>
            <Avatar
              name={c.author_display || c.author_username || t('task.anonymous')}
              username={c.author_username}
              size={20}
            />
            <Text style={styles.author}>
              {c.author_display || c.author_username || t('task.anonymous')}
            </Text>
            <Text style={styles.time}>{fmt(c.created_at)}</Text>
          </View>
          {c.body ? <LinkifiedText style={styles.body}>{c.body}</LinkifiedText> : null}
          {Array.isArray(c.attachments) && c.attachments.length ? (
            <AttachmentList items={c.attachments} size={52} />
          ) : null}
        </View>
      ))}
      {att.displayItems.length ? (
        <AttachmentList
          items={att.displayItems}
          size={52}
          onRemove={(a) => att.remove(a.file_id || a.id || '')}
        />
      ) : null}
      {att.err ? <Text style={styles.err}>{att.err}</Text> : null}
      <View style={styles.composer}>
        <Pressable style={styles.attBtn} onPress={att.add} disabled={att.busy}>
          <Icon name="paperclip" size={16} color={att.busy ? colors.brand : colors.text2} />
        </Pressable>
        <AutoGrowInput
          style={styles.input}
          minHeight={36}
          maxHeight={120}
          placeholder={t('plan.opinionPlaceholder')}
          placeholderTextColor={colors.muted}
          value={text}
          onChangeText={setText}
        />
        <Pressable
          style={[
            styles.send,
            ((!text.trim() && att.items.length === 0) || att.busy) && {opacity: 0.4},
          ]}
          disabled={(!text.trim() && att.items.length === 0) || att.busy || post.isPending}
          onPress={() => post.mutate()}
        >
          <Text style={styles.sendTxt}>{t('chat.send')}</Text>
        </Pressable>
      </View>
    </View>
  );
}
const styles = StyleSheet.create({
  wrap: {
    gap: 8,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
    paddingTop: 12,
    marginTop: 4,
  },
  head: {fontSize: 13, fontWeight: typography.weight.medium, color: colors.text},
  empty: {fontSize: 12, color: colors.muted},
  cmt: {gap: 4, backgroundColor: colors.surface2, borderRadius: radii.control, padding: 9},
  cmtTop: {flexDirection: 'row', alignItems: 'center', gap: 6},
  author: {fontSize: 12.5, fontWeight: typography.weight.medium, color: colors.text},
  time: {fontSize: 11, color: colors.muted},
  body: {fontSize: 13, color: colors.text},
  err: {fontSize: 12, color: '#b91c1c'},
  composer: {flexDirection: 'row', alignItems: 'flex-end', gap: 8},
  attBtn: {padding: 8, borderRadius: radii.control, backgroundColor: colors.surface2},
  input: {
    flex: 1,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 8,
    fontSize: 13.5,
    color: colors.text,
    backgroundColor: colors.surface,
  },
  send: {
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    paddingVertical: 9,
  },
  sendTxt: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
});
