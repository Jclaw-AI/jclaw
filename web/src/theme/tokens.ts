export const colors = {
  brand: '#ff3b30',
  brandStrong: '#d70015',
  brandSoft: 'rgba(255,59,48,0.08)',
  hero: '#d70015',
  primary: '#5b21b6',
  primarySoft: '#ede9fe',
  green: '#16a34a',
  orange: '#f59e0b',
  red: '#ef4444',
  blue: '#2563eb',
  bg: '#fafbfd',
  surface: '#ffffff',
  surface2: '#f5f6fa',
  surface3: '#ebedf2',
  text: '#0f172a',
  text2: '#334155',
  muted: '#94a3b8',
  border: '#e2e8f0',
  surfaceCall: '#12161f',
  surfaceCallRaised: '#232a38',
  onCall: '#ffffff',
  onCallMuted: 'rgba(255,255,255,0.62)',
  callDivider: 'rgba(255,255,255,0.10)',
} as const;
export const brandGradient = ['#ff3b30', '#d70015'] as const;
export const wechat = {
  bg: '#f5f6f8',
  bubbleIn: '#ffffff',
  bubbleOut: '#d2f3c4',
  bubbleText: '#111111',
  green: '#07c160',
} as const;
export const radii = {
  badge: 9,
  pill: 999,
  control: 12,
  card: 14,
  bubble: 16,
  composer: 20,
  hero: 18,
  sheet: 22,
  avatar: 11,
} as const;
export const spacing = {
  xs: 4,
  sm: 8,
  md: 12,
  lg: 16,
  xl: 20,
  xxl: 24,
} as const;
export const typography = {
  caption: {fontSize: 11, lineHeight: 14},
  small: {fontSize: 12.5, lineHeight: 17},
  body: {fontSize: 14, lineHeight: 20},
  bodyLg: {fontSize: 15, lineHeight: 21},
  title: {fontSize: 17, lineHeight: 22},
  stat: {fontSize: 22, lineHeight: 26},
  weight: {
    light: '300' as const,
    regular: '400' as const,
    medium: '500' as const,
    semibold: '500' as const,
    bold: '600' as const,
    heavy: '600' as const,
  },
} as const;
export const shadows = {
  sm: {
    shadowColor: '#0f172a',
    shadowOffset: {width: 0, height: 1},
    shadowOpacity: 0.05,
    shadowRadius: 2,
  },
  md: {
    shadowColor: '#0f172a',
    shadowOffset: {width: 0, height: 2},
    shadowOpacity: 0.08,
    shadowRadius: 8,
  },
} as const;
const avatarGradients: ReadonlyArray<readonly [string, string]> = [
  ['#ff3b30', '#ff6961'],
  ['#f59e0b', '#fcd34d'],
  ['#16a34a', '#4ade80'],
  ['#2563eb', '#60a5fa'],
  ['#8b5cf6', '#c084fc'],
  ['#ec4899', '#f9a8d4'],
];
export function avatarColorsFor(seed: string): readonly [string, string] {
  let hash = 0;
  for (let i = 0; i < (seed ? seed.length : 0); i += 1) {
    hash = (hash * 31 + seed.charCodeAt(i)) % 2147483647;
  }
  return avatarGradients[Math.abs(hash) % avatarGradients.length];
}
