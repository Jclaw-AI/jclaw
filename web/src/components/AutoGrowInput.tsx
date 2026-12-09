import React, {useLayoutEffect, useRef, useState} from 'react';
import {Platform, TextInput, TextInputProps} from 'react-native';
export function AutoGrowInput({
  style,
  minHeight = 44,
  maxHeight = 220,
  onEnterSubmit,
  ...props
}: TextInputProps & {
  minHeight?: number;
  maxHeight?: number;
  onEnterSubmit?: () => void;
}) {
  const [h, setH] = useState(minHeight);
  const inputRef = useRef<any>(null);
  const submitRef = useRef(onEnterSubmit);
  submitRef.current = onEnterSubmit;
  useLayoutEffect(() => {
    if (Platform.OS !== 'web' || !onEnterSubmit) return;
    const node = inputRef.current as unknown as HTMLTextAreaElement | null;
    if (!node || typeof node.addEventListener !== 'function') return;
    const onKeyDown = (e: any) => {
      if (e.key !== 'Enter') return;
      if (e.isComposing || e.keyCode === 229) return;
      if (e.shiftKey || e.altKey || e.ctrlKey || e.metaKey) return;
      e.preventDefault();
      submitRef.current?.();
    };
    node.addEventListener('keydown', onKeyDown);
    return () => node.removeEventListener('keydown', onKeyDown);
  }, [!!onEnterSubmit]);
  useLayoutEffect(() => {
    if (Platform.OS !== 'web') return;
    const node = inputRef.current;
    if (!node || !node.style || typeof node.scrollHeight !== 'number') return;
    if (node.tagName === 'TEXTAREA' && node.rows !== 1) node.rows = 1;
    node.style.height = 'auto';
    const next = Math.min(Math.max(minHeight, node.scrollHeight), maxHeight);
    node.style.height = `${next}px`;
    node.style.overflowY = node.scrollHeight > maxHeight ? 'auto' : 'hidden';
  }, [maxHeight, minHeight, props.value]);
  return (
    <TextInput
      ref={inputRef}
      {...props}
      multiline
      onContentSizeChange={(e) => {
        if (Platform.OS === 'web') {
          props.onContentSizeChange?.(e);
          return;
        }
        setH((prev) => {
          const next = Math.min(Math.max(minHeight, e.nativeEvent.contentSize.height), maxHeight);
          return Math.abs(prev - next) >= 1 ? next : prev;
        });
        props.onContentSizeChange?.(e);
      }}
      style={[
        style,
        Platform.OS === 'web'
          ? {minHeight, maxHeight}
          : {height: Math.min(Math.max(minHeight, h), maxHeight)},
      ]}
    />
  );
}
