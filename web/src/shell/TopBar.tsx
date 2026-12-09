import React, {useEffect, useMemo, useRef, useState} from 'react';
import {
  AccessibilityInfo,
  Animated,
  AppState,
  Easing,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  useWindowDimensions,
  View,
} from 'react-native';
import {colors, radii, typography} from '../theme/tokens';
import {Icon, IconName} from '../components/Icon';
import {Logo} from '../components/Logo';
import {useI18n} from '../i18n';
export type TopAction = {
  label: string;
  icon?: IconName;
  onPress?: () => void;
};
const CONTROL_HEIGHT = 48;
export function TopBar({
  onAnnouncements,
  announcementText,
  announcementTitles = [],
  primary,
  secondary = [],
}: {
  onAnnouncements?: () => void;
  announcementText: string;
  announcementTitles?: string[];
  primary?: TopAction;
  secondary?: TopAction[];
}) {
  const {t} = useI18n();
  const {width} = useWindowDimensions();
  const narrow = width < 760;
  const titleKey = JSON.stringify(announcementTitles.filter(Boolean));
  const titles = useMemo<string[]>(() => JSON.parse(titleKey), [titleKey]);
  const [index, setIndex] = useState(0),
    [paused, setPaused] = useState(false),
    [reduceMotion, setReduceMotion] = useState(false);
  const [active, setActive] = useState(AppState.currentState !== 'background');
  const phase = useRef(new Animated.Value(0)).current,
    enter = useRef(new Animated.Value(1)).current;
  const shownIndex = titles.length ? index % titles.length : 0,
    title = titles[shownIndex] || announcementText;
  const moving = active && !paused && !reduceMotion && titles.length > 0;
  useEffect(() => {
    let alive = true;
    AccessibilityInfo.isReduceMotionEnabled()
      .then((v) => {
        if (alive) setReduceMotion(v);
      })
      .catch(() => {});
    const motion = AccessibilityInfo.addEventListener('reduceMotionChanged', setReduceMotion);
    const visibility = AppState.addEventListener('change', (v) => setActive(v === 'active'));
    return () => {
      alive = false;
      motion.remove();
      visibility.remove();
    };
  }, []);
  useEffect(() => {
    setIndex(0);
  }, [titleKey]);
  useEffect(() => {
    if (!moving || titles.length < 2) return;
    const timer = setInterval(() => setIndex((v) => (v + 1) % titles.length), 4800);
    return () => clearInterval(timer);
  }, [moving, titles]);
  useEffect(() => {
    phase.setValue(0);
    if (!moving) return;
    const loop = Animated.loop(
      Animated.timing(phase, {
        toValue: 1,
        duration: 2400,
        easing: Easing.linear,
        useNativeDriver: false,
      }),
    );
    loop.start();
    return () => loop.stop();
  }, [moving, phase]);
  useEffect(() => {
    enter.setValue(reduceMotion ? 1 : 0);
    if (reduceMotion) return;
    const animation = Animated.timing(enter, {
      toValue: 1,
      duration: 220,
      easing: Easing.out(Easing.cubic),
      useNativeDriver: false,
    });
    animation.start();
    return () => animation.stop();
  }, [title, reduceMotion, enter]);
  const pauseEvents =
    Platform.OS === 'web'
      ? {
          onMouseEnter: () => setPaused(true),
          onMouseLeave: () => setPaused(false),
          onFocus: () => setPaused(true),
          onBlur: () => setPaused(false),
        }
      : {};
  return (
    <View style={[styles.bar, narrow && styles.barNarrow]}>
      <View style={styles.mainRow}>
        <View style={styles.brand}>
          <Logo size={34} radius={11} />
          {width >= 440 ? <Text style={styles.wordmark}>JClaw</Text> : null}
        </View>
        <View style={[styles.control, styles.notice]} {...pauseEvents}>
          <Pressable
            style={styles.noticeMain}
            onPress={onAnnouncements}
            accessibilityRole="button"
            accessibilityLabel={`${t('nav.announcements')}: ${title}`}
          >
            <View style={styles.speaker} pointerEvents="none">
              {moving ? (
                <>
                  <Animated.View
                    style={[
                      styles.wave,
                      {
                        opacity: phase.interpolate({inputRange: [0, 1], outputRange: [0.5, 0]}),
                        transform: [
                          {scale: phase.interpolate({inputRange: [0, 1], outputRange: [1, 1.4]})},
                        ],
                      },
                    ]}
                  />
                  <Animated.View
                    style={[
                      styles.wave,
                      {
                        opacity: phase.interpolate({
                          inputRange: [0, 0.4, 1],
                          outputRange: [0, 0.3, 0],
                        }),
                        transform: [
                          {
                            scale: phase.interpolate({
                              inputRange: [0, 1],
                              outputRange: [0.9, 1.25],
                            }),
                          },
                        ],
                      },
                    ]}
                  />
                </>
              ) : null}
              <Animated.View
                style={{
                  transform: [
                    {
                      rotate: phase.interpolate({
                        inputRange: [0, 0.05, 0.1, 0.15, 0.2, 1],
                        outputRange: ['0deg', '-9deg', '6deg', '-5deg', '0deg', '0deg'],
                      }),
                    },
                  ],
                }}
              >
                <Icon name="megaphone" size={19} color={colors.brand} />
              </Animated.View>
            </View>
            <View style={styles.noticeCopy}>
              {width >= 1000 ? (
                <Text style={styles.noticeLabel} numberOfLines={1}>
                  {t('topbar.companyAnnouncements')}
                </Text>
              ) : null}
              <Animated.View
                style={{
                  flex: 1,
                  minWidth: 0,
                  opacity: enter,
                  transform: [
                    {translateY: enter.interpolate({inputRange: [0, 1], outputRange: [9, 0]})},
                  ],
                }}
              >
                <Text style={styles.noticeTitle} numberOfLines={1}>
                  {title}
                </Text>
              </Animated.View>
            </View>
            {width >= 1200 ? (
              <Text style={styles.allLabel}>{t('topbar.allAnnouncements')}</Text>
            ) : null}
            <Icon name="chevronRight" size={15} color={colors.brand} />
          </Pressable>
          {titles.length > 1 ? (
            <Pressable
              style={styles.nextNotice}
              onPress={() => setIndex((v) => (v + 1) % titles.length)}
              accessibilityRole="button"
              accessibilityLabel={t('topbar.nextAnnouncement')}
            >
              <Text style={styles.noticeCount}>
                {shownIndex + 1}/{titles.length}
              </Text>
              <Icon name="chevronDown" size={14} color={colors.brand} />
            </Pressable>
          ) : null}
        </View>
      </View>
      <View style={[styles.actions, narrow && styles.actionsNarrow]}>
        {secondary.map((a) => (
          <Pressable
            key={a.label}
            style={[styles.control, styles.ghost]}
            onPress={a.onPress}
            accessibilityRole="button"
            accessibilityLabel={a.label}
          >
            {a.icon ? <Icon name={a.icon} size={16} color={colors.text2} /> : null}
            <Text style={styles.ghostText} numberOfLines={1}>
              {a.label}
            </Text>
          </Pressable>
        ))}
        {primary ? (
          <Pressable
            style={[styles.control, styles.action]}
            onPress={primary.onPress}
            accessibilityRole="button"
            accessibilityLabel={primary.label}
          >
            {primary.icon ? <Icon name={primary.icon} size={17} color="#fff" /> : null}
            <Text style={styles.actionText} numberOfLines={1}>
              {primary.label}
            </Text>
          </Pressable>
        ) : null}
      </View>
    </View>
  );
}
const styles = StyleSheet.create({
  control: {height: CONTROL_HEIGHT, borderRadius: 12, flexShrink: 0, justifyContent: 'center'},
  bar: {
    minHeight: CONTROL_HEIGHT + 24,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 24,
    paddingVertical: 14,
    backgroundColor: colors.surface,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  barNarrow: {flexDirection: 'column', alignItems: 'stretch', gap: 8, paddingHorizontal: 12},
  mainRow: {flex: 1, minWidth: 0, flexDirection: 'row', alignItems: 'center', gap: 18},
  brand: {flexDirection: 'row', alignItems: 'center', gap: 10, flexShrink: 0, paddingRight: 8},
  wordmark: {
    fontSize: 19,
    fontWeight: typography.weight.bold,
    color: colors.text,
    letterSpacing: -0.3,
  },
  notice: {
    flex: 1,
    minWidth: 0,
    flexShrink: 1,
    flexDirection: 'row',
    alignItems: 'stretch',
    backgroundColor: '#fff5ef',
    borderWidth: 0,
  },
  noticeMain: {
    flex: 1,
    minWidth: 0,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 14,
  },
  speaker: {
    width: 32,
    height: 32,
    flexShrink: 0,
    borderRadius: 10,
    backgroundColor: '#ffe4d7',
    alignItems: 'center',
    justifyContent: 'center',
  },
  wave: {
    position: 'absolute',
    width: 36,
    height: 36,
    borderWidth: 1,
    borderColor: colors.brand,
    borderRadius: 14,
  },
  noticeCopy: {
    flex: 1,
    minWidth: 0,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    overflow: 'hidden',
  },
  noticeLabel: {
    fontSize: 12,
    lineHeight: 18,
    color: '#b45332',
    fontWeight: typography.weight.medium,
    flexShrink: 0,
  },
  noticeTitle: {
    fontSize: 14,
    lineHeight: 20,
    fontWeight: typography.weight.medium,
    color: colors.text,
  },
  allLabel: {fontSize: 12, color: colors.brandStrong, flexShrink: 0},
  nextNotice: {
    width: 36,
    flexShrink: 0,
    alignItems: 'center',
    justifyContent: 'center',
    gap: 3,
    borderLeftWidth: 1,
    borderLeftColor: '#ffe4d7',
  },
  noticeCount: {fontSize: 11, lineHeight: 15, color: colors.brandStrong},
  actions: {flexDirection: 'row', alignItems: 'center', gap: 8, flexShrink: 0, paddingLeft: 0},
  actionsNarrow: {justifyContent: 'flex-end', flexWrap: 'wrap', borderLeftWidth: 0, paddingLeft: 0},
  action: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    paddingHorizontal: 14,
    backgroundColor: colors.brand,
  },
  actionText: {color: '#fff', fontSize: 13.5, fontWeight: typography.weight.bold},
  ghost: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 12,
    backgroundColor: '#f4f6f9',
  },
  ghostText: {color: colors.text2, fontSize: 13.5, fontWeight: typography.weight.medium},
});
