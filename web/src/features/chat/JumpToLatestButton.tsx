import React from 'react';
import {Platform, Pressable, StyleSheet, Text, View} from 'react-native';
import {Icon} from '../../components/Icon';
import {colors, typography} from '../../theme/tokens';
import {formatJumpBadge} from './jumpToLatest';
type Props = {
  visible: boolean;
  pending: number;
  onPress: () => void;
  label: string;
  pendingLabel: string;
  bottom?: number;
  right?: number;
};
export function JumpToLatestButton({
  visible,
  pending,
  onPress,
  label,
  pendingLabel,
  bottom = 16,
  right = 16,
}: Props) {
  if (!visible) return null;
  const hasBadge = pending > 0;
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={hasBadge ? pendingLabel : label}
      testID="chat-jump-to-latest"
      onPress={onPress}
      style={({pressed}) => [styles.wrap, {bottom, right}, pressed && styles.pressed]}
    >
      <View style={[styles.circle, hasBadge && styles.circleActive]}>
        <Icon name="chevronDown" size={18} color={hasBadge ? colors.brand : colors.text2} />
      </View>
      {hasBadge ? (
        <View style={styles.badge}>
          <Text style={styles.badgeText} numberOfLines={1}>
            {formatJumpBadge(pending)}
          </Text>
        </View>
      ) : null}
    </Pressable>
  );
}
const styles = StyleSheet.create({
  wrap: {
    position: 'absolute',
    zIndex: 20,
    ...(Platform.OS === 'web' ? ({cursor: 'pointer'} as any) : null),
  },
  pressed: {opacity: 0.8},
  circle: {
    width: 36,
    height: 36,
    borderRadius: 18,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    alignItems: 'center',
    justifyContent: 'center',
    shadowColor: colors.text,
    shadowOpacity: 0.12,
    shadowRadius: 8,
    shadowOffset: {width: 0, height: 2},
    elevation: 3,
  },
  circleActive: {borderColor: colors.brandSoft},
  badge: {
    position: 'absolute',
    top: -6,
    right: -4,
    minWidth: 18,
    height: 18,
    borderRadius: 9,
    paddingHorizontal: 5,
    backgroundColor: colors.brand,
    borderWidth: 1.5,
    borderColor: colors.surface,
    alignItems: 'center',
    justifyContent: 'center',
  },
  badgeText: {
    color: colors.surface,
    fontSize: 10.5,
    lineHeight: 13,
    fontWeight: typography.weight.bold,
  },
});
