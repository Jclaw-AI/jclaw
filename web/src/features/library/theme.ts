import {colors as appColors, radii as appRadii, typography} from '../../theme/tokens';
export const colors = {
  ...appColors,
  brand: '#0E7A6C',
  brandStrong: '#0A5A50',
  brandSoft: '#E3F1EE',
  green: '#166534',
  orange: '#B45309',
  red: '#B3261E',
  blue: '#0B6E9E',
  bg: '#F5F7F6',
  surface: '#FFFFFF',
  surface2: '#EDF1EF',
  surface3: '#E4E9E7',
  text: '#1A2421',
  text2: '#4A5652',
  muted: '#71807A',
  border: '#DDE4E1',
} as const;
export const radii = {...appRadii, control: 8, card: 10, sheet: 14} as const;
export {typography};
