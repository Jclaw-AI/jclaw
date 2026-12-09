import React, {useMemo, useState} from 'react';
import {
  Modal,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import {colors, radii, typography} from './theme';
import {Icon} from '../../components/Icon';
import {MarkdownPreview} from '../../components/MarkdownPreview';
import {useI18n} from '../../i18n';
import {ResItem, Visibility} from '../../data/more';
import {createResource, updateResource} from '../../shared/api/endpoints';
import {PeoplePicker} from './LibraryScreen';
function autoSummary(md: string): string {
  return md
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/[#>*`\-|[\]()!]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 120);
}
const VIS_KEYS: Visibility[] = ['inherit', 'private', 'team', 'company'];
export function ArticleEditorModal({
  demo,
  me,
  record,
  folderId,
  onClose,
  onSaved,
}: {
  demo: boolean;
  me?: string;
  record?: ResItem;
  folderId?: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const {t} = useI18n();
  const p0: any = record?.payload || {};
  const [title, setTitle] = useState(record?.title || '');
  const [content, setContent] = useState(String(p0.content_md || p0.content || ''));
  const [sourceUrl, setSourceUrl] = useState(String(p0.source_url || record?.url || ''));
  const [tags, setTags] = useState((record?.tags || []).join(', '));
  const inFolder = !!folderId || !!record?.folder_id;
  const [visibility, setVisibility] = useState<Visibility>(
    record?.visibility || (inFolder ? 'inherit' : 'private'),
  );
  const [sharedWith, setSharedWith] = useState<string[]>(
    Array.isArray(p0.shared_with) ? p0.shared_with.map(String) : [],
  );
  const [showPreview, setShowPreview] = useState(true);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const wordCount = useMemo(() => content.replace(/\s/g, '').length, [content]);
  async function save() {
    if (!title.trim()) {
      setErr(t('lib.errTitleRequired'));
      return;
    }
    if (!content.trim()) {
      setErr(t('lib.errContentRequired'));
      return;
    }
    const body: Record<string, any> = {
      title: title.trim(),
      type: 'article',
      summary: autoSummary(content),
      visibility,
      tags: tags
        .split(/[,、，]/)
        .map((s) => s.trim())
        .filter(Boolean),
      payload: {
        format: 'markdown',
        content_md: content,
        ...(sourceUrl.trim() ? {source_url: sourceUrl.trim()} : {}),
        shared_with: sharedWith,
      },
      acl: {users: sharedWith},
    };
    if (!record && folderId) body.folder_id = folderId;
    setBusy(true);
    setErr('');
    try {
      if (demo) {
        onSaved();
        return;
      }
      const r: any = record ? await updateResource(record.id, body) : await createResource(body);
      if (r?.error) {
        setErr(String(r.error));
        return;
      }
      onSaved();
    } catch (e: any) {
      setErr(e?.message || t('ds.saveFailed'));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <View style={a.backdrop}>
        <View style={a.sheet}>
          <View style={a.head}>
            <TextInput
              style={a.titleInput}
              placeholder={t('lib.docTitlePlaceholder')}
              placeholderTextColor={colors.muted}
              value={title}
              onChangeText={setTitle}
            />
            <Pressable style={a.ghostBtn} onPress={() => setShowPreview((v) => !v)}>
              <Icon name="eye" size={14} color={showPreview ? colors.brand : colors.text2} />
              <Text style={[a.ghostText, showPreview && {color: colors.brand}]}>
                {t('lib.preview')}
              </Text>
            </Pressable>
            <Pressable style={a.ghostBtn} onPress={onClose}>
              <Text style={a.ghostText}>{t('common.cancel')}</Text>
            </Pressable>
            <Pressable style={[a.priBtn, busy && {opacity: 0.5}]} disabled={busy} onPress={save}>
              <Text style={a.priText}>{busy ? t('ds.saving') : t('common.save')}</Text>
            </Pressable>
          </View>

          <View style={a.body}>
            <TextInput
              style={[a.editor, !showPreview && {flex: 1}]}
              multiline
              placeholder={t('lib.docBodyPlaceholder')}
              placeholderTextColor={colors.muted}
              value={content}
              onChangeText={setContent}
              textAlignVertical="top"
            />
            {showPreview ? (
              <ScrollView style={a.previewPane} contentContainerStyle={{padding: 16}}>
                <MarkdownPreview content={content} emptyText={t('lib.noContent')} />
              </ScrollView>
            ) : null}
          </View>

          <View style={a.foot}>
            <View style={a.visRow}>
              {VIS_KEYS.filter((v) => v !== 'inherit' || inFolder).map((v) => (
                <Pressable
                  key={v}
                  style={[a.visPill, visibility === v && a.visPillOn]}
                  onPress={() => setVisibility(v)}
                >
                  <Text style={[a.visPillText, visibility === v && a.visPillTextOn]}>
                    {t(`lib.vis.${v}`)}
                  </Text>
                </Pressable>
              ))}
            </View>
            <View style={{minWidth: 180, flexShrink: 1}}>
              <PeoplePicker demo={demo} selected={sharedWith} onChange={setSharedWith} me={me} />
            </View>
            <TextInput
              style={a.smallInput}
              placeholder={t('lib.tagsPlaceholder')}
              placeholderTextColor={colors.muted}
              value={tags}
              onChangeText={setTags}
            />
            <TextInput
              style={[a.smallInput, {minWidth: 170}]}
              placeholder={t('lib.sourceUrlPlaceholder')}
              placeholderTextColor={colors.muted}
              value={sourceUrl}
              onChangeText={setSourceUrl}
              autoCapitalize="none"
            />
            <View style={{flex: 1}} />
            <Text style={a.count}>{t('lib.wordCount', {count: wordCount})}</Text>
          </View>
          {err ? <Text style={a.err}>{err}</Text> : null}
        </View>
      </View>
    </Modal>
  );
}
const a = StyleSheet.create({
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(10,18,15,0.42)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 20,
  },
  sheet: {
    width: 960,
    maxWidth: '100%',
    height: '88%' as any,
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 18,
    gap: 12,
  },
  head: {flexDirection: 'row', alignItems: 'center', gap: 10},
  titleInput: {
    flex: 1,
    fontSize: 19,
    fontWeight: typography.weight.bold,
    color: colors.text,
    paddingVertical: 6,
    borderBottomWidth: 1,
    borderBottomColor: colors.border,
  },
  body: {flex: 1, flexDirection: 'row', gap: 12, minHeight: 0},
  editor: {
    flex: 1,
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.card,
    padding: 14,
    fontSize: 13.5,
    lineHeight: 21,
    color: colors.text,
    backgroundColor: colors.bg,
    fontFamily: Platform.OS === 'web' ? ('ui-monospace, Menlo, monospace' as any) : undefined,
  },
  previewPane: {
    flex: 1,
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.card,
    backgroundColor: colors.surface,
  },
  foot: {flexDirection: 'row', alignItems: 'center', gap: 10, flexWrap: 'wrap'},
  visRow: {flexDirection: 'row', gap: 6},
  visPill: {
    paddingHorizontal: 12,
    paddingVertical: 6,
    borderRadius: radii.pill,
    borderWidth: 1,
    borderColor: colors.border,
    backgroundColor: colors.surface,
  },
  visPillOn: {borderColor: colors.brand, backgroundColor: colors.brandSoft},
  visPillText: {fontSize: 12.5, color: colors.text2},
  visPillTextOn: {color: colors.brand, fontWeight: typography.weight.medium},
  smallInput: {
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 7,
    fontSize: 12.5,
    color: colors.text,
    minWidth: 130,
    flexShrink: 1,
  },
  count: {fontSize: 12, color: colors.muted},
  ghostBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 7,
  },
  ghostText: {fontSize: 13, color: colors.text2},
  priBtn: {
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 16,
    paddingVertical: 8,
  },
  priText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.medium},
  err: {fontSize: 12.5, color: colors.red},
});
