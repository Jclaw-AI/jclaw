import React, {useMemo} from 'react';
import {Linking, StyleProp, StyleSheet, Text, TextStyle} from 'react-native';
import {colors, typography} from '../theme/tokens';
type Segment = {
  text: string;
  url?: string;
};
const URL_RE = /(https?:\/\/[^\s]+)/g;
const TRAILING_PUNCT_RE = /[),.，。！？；：、】【」』》〉〕）]+$/;
function splitSegments(text: string): Segment[] {
  const segments: Segment[] = [];
  let lastIndex = 0;
  for (const match of text.matchAll(URL_RE)) {
    const full = match[0];
    const index = match.index ?? 0;
    if (index > lastIndex) segments.push({text: text.slice(lastIndex, index)});
    const trimmed = full.replace(TRAILING_PUNCT_RE, '');
    const trailing = full.slice(trimmed.length);
    segments.push({text: trimmed, url: trimmed});
    if (trailing) segments.push({text: trailing});
    lastIndex = index + full.length;
  }
  if (lastIndex < text.length) segments.push({text: text.slice(lastIndex)});
  return segments.length ? segments : [{text}];
}
async function openUrl(url: string) {
  try {
    await Linking.openURL(url);
  } catch {
    if (typeof window !== 'undefined' && typeof window.open === 'function')
      window.open(url, '_blank', 'noopener');
  }
}
export function LinkifiedText({
  children,
  style,
  linkStyle,
  numberOfLines,
  selectable = true,
}: {
  children?: string | null;
  style?: StyleProp<TextStyle>;
  linkStyle?: StyleProp<TextStyle>;
  numberOfLines?: number;
  selectable?: boolean;
}) {
  const text = children || '';
  const segments = useMemo(() => splitSegments(text), [text]);
  return (
    <Text selectable={selectable} style={style} numberOfLines={numberOfLines}>
      {segments.map((segment, index) =>
        segment.url ? (
          <Text key={index} style={[styles.link, linkStyle]} onPress={() => openUrl(segment.url!)}>
            {segment.text}
          </Text>
        ) : (
          <React.Fragment key={index}>{segment.text}</React.Fragment>
        ),
      )}
    </Text>
  );
}
const styles = StyleSheet.create({
  link: {
    color: colors.brand,
    textDecorationLine: 'underline',
    fontWeight: typography.weight.medium,
  },
});
