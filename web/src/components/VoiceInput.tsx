import React, {useRef} from 'react';
import {Pressable, StyleSheet, Text, TextInput, View} from 'react-native';
import {colors, radii, typography} from '../theme/tokens';
import {Icon} from './Icon';
import {AutoGrowInput} from './AutoGrowInput';
import {useI18n} from '../i18n';
import {useVoiceInput} from '../data/voiceInput';
export function VoiceInput({
  value,
  onChange,
  placeholder,
  multiline,
  minHeight,
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
  multiline?: boolean;
  minHeight?: number;
}) {
  const {t} = useI18n();
  const ref = useRef(value);
  ref.current = value;
  const voice = useVoiceInput((text) => onChange((ref.current ? ref.current + ' ' : '') + text));
  return (
    <View>
      <View style={{position: 'relative'}}>
        {multiline ? (
          <AutoGrowInput
            style={[styles.input, {textAlignVertical: 'top', paddingRight: 38}]}
            minHeight={minHeight || 56}
            maxHeight={220}
            placeholder={placeholder}
            placeholderTextColor={colors.muted}
            value={value}
            onChangeText={onChange}
          />
        ) : (
          <TextInput
            style={[styles.input, {paddingRight: 38}]}
            placeholder={placeholder}
            placeholderTextColor={colors.muted}
            value={value}
            onChangeText={onChange}
          />
        )}
        <Pressable
          style={[styles.mic, voice.recording && styles.micOn]}
          onPress={voice.toggle}
          hitSlop={4}
          accessibilityLabel="voice"
        >
          <Icon
            name="mic"
            size={15}
            color={voice.recording ? '#fff' : voice.busy ? colors.brand : colors.muted}
          />
        </Pressable>
      </View>
      {voice.recording || voice.busy ? (
        <Text style={styles.hint}>
          {voice.busy ? t('chat.transcribing') : t('chat.recordingTapToStop')}
        </Text>
      ) : null}
      {voice.err ? <Text style={[styles.hint, {color: '#b91c1c'}]}>{voice.err}</Text> : null}
    </View>
  );
}
const styles = StyleSheet.create({
  input: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 10,
    fontSize: 14,
    color: colors.text,
    backgroundColor: colors.surface,
  },
  mic: {
    position: 'absolute',
    right: 7,
    top: 7,
    width: 26,
    height: 26,
    borderRadius: 7,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  micOn: {backgroundColor: colors.red},
  hint: {fontSize: 11, color: colors.text2, marginTop: 4},
});
