import React, {useMemo, useState} from 'react';
import {
  ActivityIndicator,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import {Avatar} from '../../components/Avatar';
import {Icon} from '../../components/Icon';
import {colors, radii, typography} from '../../theme/tokens';
import {Member} from '../../data/chat';
import {useI18n} from '../../i18n';
import {isActiveChatContact} from '../../data/chatChannelIdentity';
export function CallMemberPicker({
  visible,
  members,
  directory,
  me,
  loading,
  onClose,
  onStart,
}: {
  visible: boolean;
  members: Member[];
  directory: Member[];
  me: string;
  loading?: boolean;
  onClose: () => void;
  onStart: (usernames: string[]) => Promise<void> | void;
}) {
  const {t} = useI18n();
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [starting, setStarting] = useState(false);
  const people = useMemo(() => {
    const byUsername = new Map(directory.map((member) => [member.username.toLowerCase(), member]));
    const normalized = query.trim().toLocaleLowerCase();
    return members
      .filter(
        (member) =>
          isActiveChatContact(member) &&
          member.username &&
          member.username.toLowerCase() !== me.toLowerCase(),
      )
      .map((member) => ({...byUsername.get(member.username.toLowerCase()), ...member}))
      .filter(
        (member) =>
          !normalized ||
          [member.display_name, member.username, member.department].some((value) =>
            String(value || '')
              .toLocaleLowerCase()
              .includes(normalized),
          ),
      )
      .sort((a, b) => {
        const rank = (value?: string) => (value === 'online' ? 0 : value === 'away' ? 1 : 2);
        return (
          rank(a.presence) - rank(b.presence) ||
          String(a.display_name || a.username).localeCompare(String(b.display_name || b.username))
        );
      });
  }, [directory, me, members, query]);
  const close = () => {
    setQuery('');
    setSelected(new Set());
    onClose();
  };
  const toggle = (username: string) =>
    setSelected((previous) => {
      const next = new Set(previous);
      if (next.has(username)) next.delete(username);
      else next.add(username);
      return next;
    });
  const start = async () => {
    if (!selected.size || starting) return;
    const usernames = [...selected];
    setStarting(true);
    try {
      await onStart(usernames);
      setQuery('');
      setSelected(new Set());
    } catch {
    } finally {
      setStarting(false);
    }
  };
  return (
    <Modal visible={visible} transparent animationType="fade" onRequestClose={close}>
      <Pressable style={s.backdrop} onPress={close}>
        <Pressable style={s.sheet} onPress={(event) => (event as any).stopPropagation?.()}>
          <View style={s.header}>
            <View style={s.titleIcon}>
              <Icon name="phone" size={18} color="#fff" />
            </View>
            <View style={s.heading}>
              <Text style={s.title}>{t('call.groupStartTitle')}</Text>
              <Text style={s.subtitle}>{t('call.groupStartSubtitle')}</Text>
            </View>
            <Pressable
              accessibilityLabel={t('common.close')}
              hitSlop={8}
              style={s.close}
              onPress={close}
            >
              <Icon name="close" size={18} color={colors.text2} />
            </Pressable>
          </View>
          {selected.size ? (
            <ScrollView
              horizontal
              showsHorizontalScrollIndicator={false}
              style={s.selectedStrip}
              contentContainerStyle={s.selectedContent}
            >
              {[...selected].map((username) => {
                const member = people.find((item) => item.username === username);
                return (
                  <Pressable
                    key={username}
                    style={s.selectedPerson}
                    onPress={() => toggle(username)}
                  >
                    <Avatar name={member?.display_name || username} username={username} size={34} />
                    <View style={s.remove}>
                      <Icon name="close" size={9} color="#fff" />
                    </View>
                  </Pressable>
                );
              })}
            </ScrollView>
          ) : null}
          <View style={s.search}>
            <Icon name="search" size={17} color={colors.muted} />
            <TextInput
              value={query}
              onChangeText={setQuery}
              placeholder={t('call.memberSearch')}
              placeholderTextColor={colors.muted}
              style={s.input}
              autoFocus={false}
            />
            {query ? (
              <Pressable onPress={() => setQuery('')}>
                <Icon name="close" size={15} color={colors.muted} />
              </Pressable>
            ) : null}
          </View>
          <ScrollView
            style={s.list}
            contentContainerStyle={s.listContent}
            keyboardShouldPersistTaps="handled"
          >
            {loading ? <ActivityIndicator color={colors.brand} style={s.loading} /> : null}
            {!loading && !people.length ? (
              <Text style={s.empty}>{t('call.noCallableMembers')}</Text>
            ) : null}
            {people.map((member) => {
              const active = selected.has(member.username);
              const presence = member.presence || 'offline';
              return (
                <Pressable
                  key={member.username}
                  style={[s.row, active && s.rowActive]}
                  onPress={() => toggle(member.username)}
                >
                  <View>
                    <Avatar
                      name={member.display_name || member.username}
                      username={member.username}
                      size={40}
                    />
                    <View
                      style={[
                        s.presence,
                        presence === 'online' ? s.online : presence === 'away' ? s.away : s.offline,
                      ]}
                    />
                  </View>
                  <View style={s.personText}>
                    <Text style={s.name} numberOfLines={1}>
                      {member.display_name || member.username}
                    </Text>
                    <Text style={s.meta} numberOfLines={1}>
                      {[member.department, `@${member.username}`].filter(Boolean).join(' · ')}
                    </Text>
                  </View>
                  <View style={[s.checkbox, active && s.checkboxActive]}>
                    {active ? <Icon name="check" size={14} color="#fff" /> : null}
                  </View>
                </Pressable>
              );
            })}
          </ScrollView>
          <View style={s.footer}>
            <Text style={s.count}>
              {selected.size
                ? t('call.selectedMembers', {count: selected.size})
                : t('call.selectMembersPrompt')}
            </Text>
            <Pressable
              disabled={!selected.size || starting}
              style={[s.start, (!selected.size || starting) && s.startDisabled]}
              onPress={start}
            >
              {starting ? (
                <ActivityIndicator size="small" color="#fff" />
              ) : (
                <Icon name="phone" size={16} color="#fff" />
              )}
              <Text style={s.startText}>
                {selected.size
                  ? t('call.callMembers', {count: selected.size})
                  : t('call.startGroupCall')}
              </Text>
            </Pressable>
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
const s = StyleSheet.create({
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(15,23,42,.42)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  sheet: {
    width: 440,
    maxWidth: '100%',
    height: 610,
    maxHeight: '86%',
    backgroundColor: colors.surface,
    borderRadius: 8,
    overflow: 'hidden',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    shadowColor: '#000',
    shadowOpacity: 0.2,
    shadowRadius: 28,
    shadowOffset: {width: 0, height: 14},
  },
  header: {
    height: 76,
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: 20,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  titleIcon: {
    width: 38,
    height: 38,
    borderRadius: 8,
    backgroundColor: '#16a36a',
    alignItems: 'center',
    justifyContent: 'center',
    marginRight: 12,
  },
  heading: {flex: 1},
  title: {fontSize: 17, fontWeight: typography.weight.bold, color: colors.text},
  subtitle: {fontSize: 12.5, color: colors.muted, marginTop: 3},
  close: {
    width: 32,
    height: 32,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  selectedStrip: {
    maxHeight: 58,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  selectedContent: {paddingHorizontal: 18, paddingVertical: 10, gap: 10},
  selectedPerson: {position: 'relative'},
  remove: {
    position: 'absolute',
    right: -4,
    top: -4,
    width: 15,
    height: 15,
    borderRadius: 8,
    backgroundColor: '#475569',
    alignItems: 'center',
    justifyContent: 'center',
    borderWidth: 2,
    borderColor: colors.surface,
  },
  search: {
    height: 40,
    margin: 16,
    marginBottom: 8,
    borderRadius: 6,
    backgroundColor: colors.surface2,
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: 11,
    gap: 8,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  input: {
    flex: 1,
    height: 38,
    paddingVertical: 0,
    color: colors.text,
    fontSize: 13.5,
    outlineStyle: 'none',
  } as any,
  list: {flex: 1},
  listContent: {paddingHorizontal: 12, paddingBottom: 12},
  loading: {marginTop: 36},
  empty: {textAlign: 'center', color: colors.muted, marginTop: 42, fontSize: 13},
  row: {
    height: 62,
    borderRadius: 7,
    paddingHorizontal: 10,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
  },
  rowActive: {backgroundColor: '#ecfdf5'},
  presence: {
    position: 'absolute',
    right: -2,
    bottom: -2,
    width: 11,
    height: 11,
    borderRadius: 6,
    borderWidth: 2,
    borderColor: colors.surface,
  },
  online: {backgroundColor: '#16a36a'},
  away: {backgroundColor: '#f59e0b'},
  offline: {backgroundColor: '#94a3b8'},
  personText: {flex: 1, minWidth: 0},
  name: {fontSize: 14, fontWeight: typography.weight.medium, color: colors.text},
  meta: {fontSize: 11.5, color: colors.muted, marginTop: 3},
  checkbox: {
    width: 22,
    height: 22,
    borderRadius: 6,
    borderWidth: 1.5,
    borderColor: '#cbd5e1',
    alignItems: 'center',
    justifyContent: 'center',
  },
  checkboxActive: {backgroundColor: '#16a36a', borderColor: '#16a36a'},
  footer: {
    height: 70,
    paddingHorizontal: 18,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
    flexDirection: 'row',
    alignItems: 'center',
  },
  count: {flex: 1, color: colors.text2, fontSize: 12.5},
  start: {
    height: 38,
    paddingHorizontal: 18,
    borderRadius: 6,
    backgroundColor: '#16a36a',
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
  },
  startDisabled: {opacity: 0.4},
  startText: {color: '#fff', fontSize: 13.5, fontWeight: typography.weight.bold},
});
