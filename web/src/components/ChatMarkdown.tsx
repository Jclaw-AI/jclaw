import React from 'react';
import {StyleProp, Text, TextStyle} from 'react-native';
export type ChatMarkdownProps = {
  children?: string | null;
  style?: StyleProp<TextStyle>;
  linkStyle?: StyleProp<TextStyle>;
  selectable?: boolean;
  onOpenLink?: (url: string) => void;
};
export function ChatMarkdown({children, style, selectable}: ChatMarkdownProps) {
  return (
    <Text selectable={selectable} style={style}>
      {String(children || '')}
    </Text>
  );
}
