import React, {useEffect, useState} from 'react';
import {ActivityIndicator, Modal, Pressable, StyleSheet, Text, TextInput, View} from 'react-native';
import {useQueryClient} from '@tanstack/react-query';
import {patchTask} from '../shared/api/endpoints';
import {useI18n} from '../i18n';
import {friendlyError} from '../data/friendlyError';
import {taskTagText} from '../data/model';
import {colors, radii, typography} from '../theme/tokens';
export type MiniTaskTarget = {
  id: string;
  title: string;
  tag?: {
    label: string;
    fg: string;
    bg: string;
  };
};
export function MiniTaskEditor({
  target,
  onClose,
}: {
  target: MiniTaskTarget | null;
  onClose: () => void;
}) {
  const {t} = useI18n();
  const queryClient = useQueryClient();
  const [title, setTitle] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useEffect(() => {
    setTitle(target?.title || '');
    setError('');
  }, [target]);
  async function save() {
    if (!target || busy) return;
    const next = title.trim();
    if (!next) return;
    setBusy(true);
    setError('');
    try {
      const res: any = await patchTask(target.id, {message: next});
      if (res && (res.error || res.ok === false)) {
        setError(res.error ? friendlyError(res.error, t, 'task/mini:save') : t('task.pleaseRetry'));
        return;
      }
      await Promise.all([
        queryClient.invalidateQueries({queryKey: ['tasks']}),
        queryClient.invalidateQueries({queryKey: ['task-pool']}),
        queryClient.invalidateQueries({queryKey: ['chat-msgs']}),
      ]);
      onClose();
    } catch (e: any) {
      setError(friendlyError(e, t, 'task/mini:save'));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal
      visible={!!target}
      transparent
      animationType="fade"
      onRequestClose={() => !busy && onClose()}
    >
      <Pressable style={styles.backdrop} onPress={() => !busy && onClose()}>
        <Pressable style={styles.sheet} onPress={(e) => (e as any).stopPropagation?.()}>
          <View style={styles.headRow}>
            <Text style={styles.title}>{t('task.edit')}</Text>
            {target?.tag ? (
              <View style={[styles.tag, {backgroundColor: target.tag.bg}]}>
                <Text style={[styles.tagText, {color: target.tag.fg}]}>
                  {taskTagText(target.tag.label, t)}
                </Text>
              </View>
            ) : null}
          </View>
          <Text style={styles.fieldLabel}>{t('pool.fieldTitle')}</Text>
          <TextInput
            value={title}
            onChangeText={setTitle}
            placeholder={t('task.titlePlaceholder')}
            placeholderTextColor={colors.muted}
            style={styles.input}
            editable={!busy}
            onSubmitEditing={save}
          />
          {error ? <Text style={styles.err}>{error}</Text> : null}
          <View style={styles.foot}>
            <Pressable style={styles.cancel} disabled={busy} onPress={onClose}>
              <Text style={styles.cancelText}>{t('common.cancel')}</Text>
            </Pressable>
            <Pressable
              style={[styles.submit, (!title.trim() || busy) && {opacity: 0.48}]}
              disabled={!title.trim() || busy}
              onPress={save}
            >
              {busy ? <ActivityIndicator size="small" color="#fff" /> : null}
              <Text style={styles.submitText}>{t('plan.save')}</Text>
            </Pressable>
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
const styles = StyleSheet.create({
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  sheet: {
    width: '100%',
    maxWidth: 420,
    backgroundColor: colors.surface,
    borderRadius: 14,
    padding: 18,
    gap: 10,
  },
  headRow: {flexDirection: 'row', alignItems: 'center', gap: 10},
  title: {fontSize: 15.5, fontWeight: typography.weight.bold, color: colors.text},
  tag: {paddingHorizontal: 8, paddingVertical: 3, borderRadius: 999},
  tagText: {fontSize: 11.5, fontWeight: typography.weight.medium},
  fieldLabel: {fontSize: 12.5, color: colors.text2},
  input: {
    minHeight: 40,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 9,
    fontSize: 13.5,
    color: colors.text,
    backgroundColor: colors.surface2,
  },
  err: {fontSize: 12.5, color: '#b91c1c'},
  foot: {flexDirection: 'row', justifyContent: 'flex-end', gap: 10, marginTop: 4},
  cancel: {height: 38, justifyContent: 'center', paddingHorizontal: 14},
  cancelText: {fontSize: 13, color: colors.text2},
  submit: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    height: 38,
    paddingHorizontal: 16,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
    justifyContent: 'center',
  },
  submitText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
});
