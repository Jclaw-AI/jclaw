import React from 'react';
import {StyleSheet, Text, View} from 'react-native';
import {colors, radii, typography} from '../../theme/tokens';
import {Avatar} from '../../components/Avatar';
export const recordUi = StyleSheet.create({
  card: {
    flexDirection: 'row',
    gap: 10,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    padding: 12,
  },
  cardCol: {
    gap: 4,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    padding: 12,
  },
  pill: {borderRadius: radii.pill, paddingHorizontal: 10, paddingVertical: 4},
  pillText: {fontSize: 12, fontWeight: typography.weight.bold},
  ghost: {
    paddingVertical: 9,
    paddingHorizontal: 16,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  ghostText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  primary: {
    paddingVertical: 9,
    paddingHorizontal: 18,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
  },
  danger: {
    paddingVertical: 9,
    paddingHorizontal: 18,
    borderRadius: radii.control,
    backgroundColor: colors.red,
  },
  primaryText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
  dangerOutline: {
    paddingVertical: 9,
    paddingHorizontal: 16,
    borderRadius: radii.control,
    borderWidth: 1,
    borderColor: 'rgba(239,68,68,.35)',
    backgroundColor: 'rgba(239,68,68,.06)',
  },
  dangerOutlineText: {fontSize: 13, color: '#b91c1c', fontWeight: typography.weight.medium},
  infoBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    alignSelf: 'flex-start',
    paddingHorizontal: 12,
    paddingVertical: 8,
    borderRadius: radii.control,
    borderWidth: 1,
  },
  infoBarWarn: {backgroundColor: 'rgba(245,158,11,.10)', borderColor: 'rgba(245,158,11,.32)'},
  infoBarDanger: {backgroundColor: 'rgba(239,68,68,.08)', borderColor: 'rgba(239,68,68,.30)'},
  infoBarInfo: {backgroundColor: 'rgba(37,99,235,.08)', borderColor: 'rgba(37,99,235,.26)'},
  infoBarPlain: {backgroundColor: colors.surface2, borderColor: colors.border},
  infoBarLabel: {fontSize: 12.5, fontWeight: typography.weight.medium},
  infoBarValue: {fontSize: 14.5, fontWeight: typography.weight.bold},
  metaGrid: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    gap: 18,
    backgroundColor: colors.surface2,
    borderRadius: radii.card,
    padding: 14,
  },
  meta: {gap: 3},
  metaK: {fontSize: 11, color: colors.muted},
  metaV: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  sectionLabel: {
    fontSize: 12,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    letterSpacing: 0.5,
  },
  personChip: {flexDirection: 'row', alignItems: 'center', gap: 6},
  personName: {fontSize: 12.5, color: colors.text, fontWeight: typography.weight.medium},
});
export function StatusPill({label, fg, bg}: {label: string; fg: string; bg: string}) {
  return (
    <View style={[recordUi.pill, {backgroundColor: bg}]}>
      <Text style={[recordUi.pillText, {color: fg}]}>{label}</Text>
    </View>
  );
}
export function PersonChip({
  username,
  name,
  size = 20,
}: {
  username?: string;
  name: string;
  size?: number;
}) {
  return (
    <View style={recordUi.personChip}>
      <Avatar name={name} username={username} size={size} />
      <Text style={recordUi.personName} numberOfLines={1}>
        {name}
      </Text>
    </View>
  );
}
export function StatCell({label, value}: {label: string; value: string}) {
  return (
    <View style={recordUi.meta}>
      <Text style={recordUi.metaK}>{label}</Text>
      <Text style={recordUi.metaV}>{value}</Text>
    </View>
  );
}
