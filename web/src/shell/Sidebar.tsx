import React from 'react';
import {Pressable, ScrollView, StyleSheet, Text, View} from 'react-native';
import {colors, typography} from '../theme/tokens';
import {Icon, IconName} from '../components/Icon';
import {Avatar} from '../components/Avatar';
import {useI18n} from '../i18n';
type NavKey =
  'workdesk' | 'chat' | 'taskPool' | 'library' | 'notifications' | 'announcements' | 'mine';
const DAILY: {
  key: NavKey;
  tkey: string;
  icon: IconName;
}[] = [
  {key: 'workdesk', tkey: 'nav.workdesk', icon: 'home'},
  {key: 'taskPool', tkey: 'nav.taskPool', icon: 'table'},
  {key: 'chat', tkey: 'nav.chat', icon: 'message'},
];
const OCCASIONAL: {
  key: NavKey;
  tkey: string;
  icon: IconName;
}[] = [{key: 'library', tkey: 'nav.library', icon: 'folder'}];
export function Sidebar({
  active,
  onSelect,
  userName,
  username,
  roleTitle,
  chatBadge = 0,
  notifBadge = 0,
  annBadge = 0,
}: {
  active: string;
  onSelect: (key: NavKey) => void;
  userName: string;
  username?: string;
  roleTitle?: string;
  chatBadge?: number;
  notifBadge?: number;
  annBadge?: number;
}) {
  const {t} = useI18n();
  return (
    <ScrollView
      style={styles.railScroll}
      contentContainerStyle={styles.rail}
      showsVerticalScrollIndicator={false}
    >
      <Pressable
        onPress={() => onSelect('mine')}
        style={[styles.railAvatar, active === 'mine' && styles.railAvatarOn]}
      >
        <Avatar name={userName} username={username} size={36} />
        {roleTitle ? <Text style={styles.roleTag}>{roleTitle}</Text> : null}
      </Pressable>

      {DAILY.map((item) => (
        <RailItem
          key={item.key}
          icon={item.icon}
          label={t(item.tkey)}
          on={item.key === active}
          badge={item.key === 'chat' ? chatBadge : 0}
          onPress={() => onSelect(item.key)}
        />
      ))}

      <View style={styles.divider} />

      {OCCASIONAL.map((item) => (
        <RailItem
          key={item.key}
          icon={item.icon}
          label={t(item.tkey)}
          on={item.key === active}
          onPress={() => onSelect(item.key)}
        />
      ))}

      <View style={styles.spacer} />

      <RailItem
        icon="megaphone"
        label={t('nav.announcements')}
        on={active === 'announcements'}
        badge={annBadge}
        onPress={() => onSelect('announcements')}
      />
      <RailItem
        icon="bell"
        label={t('nav.notifications')}
        on={active === 'notifications'}
        badge={notifBadge}
        onPress={() => onSelect('notifications')}
      />
      <RailItem
        icon="user"
        label={t('nav.mine')}
        on={active === 'mine'}
        onPress={() => onSelect('mine')}
      />
    </ScrollView>
  );
}
function RailItem({
  icon,
  label,
  on,
  badge = 0,
  onPress,
}: {
  icon: IconName;
  label: string;
  on: boolean;
  badge?: number;
  onPress: () => void;
}) {
  return (
    <Pressable onPress={onPress} style={[styles.ra, on && styles.raOn]}>
      <Icon
        name={icon}
        size={20}
        color={on ? colors.brand : colors.muted}
        strokeWidth={on ? 2 : 1.75}
      />
      <Text style={[styles.raLabel, on && styles.raLabelOn]} numberOfLines={1}>
        {label}
      </Text>
      {badge > 0 ? (
        <View style={styles.bdg}>
          <Text style={styles.bdgText}>{badge}</Text>
        </View>
      ) : null}
    </Pressable>
  );
}
const styles = StyleSheet.create({
  railScroll: {width: 62, flexGrow: 0, flexShrink: 0},
  rail: {
    flexGrow: 1,
    backgroundColor: colors.surface,
    borderRightWidth: StyleSheet.hairlineWidth,
    borderRightColor: colors.border,
    alignItems: 'center',
    paddingVertical: 14,
    gap: 6,
  },
  railAvatar: {marginBottom: 8, alignItems: 'center', gap: 3, paddingVertical: 4, borderRadius: 10},
  railAvatarOn: {backgroundColor: colors.surface2},
  divider: {
    height: StyleSheet.hairlineWidth,
    backgroundColor: colors.border,
    alignSelf: 'stretch',
    marginVertical: 6,
    marginHorizontal: 12,
  },
  roleTag: {
    fontSize: 9,
    color: colors.brand,
    fontWeight: typography.weight.bold,
    backgroundColor: colors.brandSoft,
    borderRadius: 4,
    paddingHorizontal: 5,
    paddingVertical: 1,
    overflow: 'hidden',
  },
  ra: {
    width: 52,
    height: 52,
    borderRadius: 13,
    alignItems: 'center',
    justifyContent: 'center',
    gap: 4,
  },
  raOn: {backgroundColor: colors.brandSoft},
  raLabel: {fontSize: 10.5, color: colors.muted, lineHeight: 13},
  raLabelOn: {color: colors.brand, fontWeight: typography.weight.bold},
  spacer: {flex: 1},
  bdg: {
    position: 'absolute',
    top: 2,
    right: 4,
    minWidth: 16,
    height: 16,
    borderRadius: 8,
    backgroundColor: colors.red,
    borderWidth: 1.5,
    borderColor: colors.surface,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 3,
  },
  bdgText: {color: '#fff', fontSize: 9, fontWeight: typography.weight.bold, lineHeight: 11},
});
