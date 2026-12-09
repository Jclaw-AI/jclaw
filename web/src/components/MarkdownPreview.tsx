import React from 'react';
import {Platform, StyleSheet, Text, View} from 'react-native';
import {colors} from '../theme/tokens';
export function MarkdownPreview({content, emptyText = ''}: {content: string; emptyText?: string}) {
  return (
    <View style={styles.root}>
      <Text selectable style={styles.text}>
        {content.trim() || emptyText}
      </Text>
    </View>
  );
}
const styles = StyleSheet.create({
  root: {backgroundColor: colors.surface2, padding: 12},
  text: {
    color: colors.text,
    fontSize: 13,
    lineHeight: 20,
    fontFamily: Platform.OS === 'web' ? 'monospace' : undefined,
  },
});
