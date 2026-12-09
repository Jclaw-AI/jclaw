import React from 'react';
import Svg, {Defs, LinearGradient, Path, Rect, Stop} from 'react-native-svg';
const J_PATH = 'M346 136 V286 A90 90 0 0 1 166 286';
export function Logo({size = 30, radius}: {size?: number; radius?: number}) {
  const rx = radius != null ? (radius / size) * 432 : 116;
  return (
    <Svg width={size} height={size} viewBox="0 0 512 512">
      <Defs>
        <LinearGradient
          id="jclawBrand"
          x1="40"
          y1="40"
          x2="472"
          y2="472"
          gradientUnits="userSpaceOnUse"
        >
          <Stop offset="0" stopColor="#ff3b30" />
          <Stop offset="1" stopColor="#d70015" />
        </LinearGradient>
      </Defs>
      <Rect x="40" y="40" width="432" height="432" rx={rx} fill="url(#jclawBrand)" />
      <Path d={J_PATH} stroke="#ffffff" strokeWidth={86} strokeLinecap="round" fill="none" />
    </Svg>
  );
}
export function JMark({size = 22, color = '#ffffff'}: {size?: number; color?: string}) {
  return (
    <Svg width={size} height={size} viewBox="0 0 512 512">
      <Path d={J_PATH} stroke={color} strokeWidth={86} strokeLinecap="round" fill="none" />
    </Svg>
  );
}
