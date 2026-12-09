import React from 'react';
import {Pressable, Text, View} from 'react-native';
import {colors} from '../theme/tokens';
type Props = {
  children: React.ReactNode;
  title: string;
  retryLabel: string;
  onRetry?: () => void;
  resetKeys?: unknown[];
  name?: string;
};
type State = {
  error: Error | null;
};
function keysChanged(a?: unknown[], b?: unknown[]): boolean {
  if (!a || !b) return a !== b;
  if (a.length !== b.length) return true;
  return a.some((v, i) => !Object.is(v, b[i]));
}
export class ErrorBoundary extends React.Component<Props, State> {
  state: State = {error: null};
  static getDerivedStateFromError(error: Error): State {
    return {error};
  }
  componentDidCatch(
    error: Error,
    info: {
      componentStack?: string;
    },
  ) {
    console.error(
      `[workbench] ${this.props.name || 'section'} render error:`,
      error?.message,
      info?.componentStack,
    );
  }
  componentDidUpdate(prev: Props) {
    if (this.state.error && keysChanged(prev.resetKeys, this.props.resetKeys))
      this.setState({error: null});
  }
  reset = () => {
    this.setState({error: null});
    this.props.onRetry?.();
  };
  render() {
    const err = this.state.error;
    if (!err) return this.props.children as React.JSX.Element;
    return (
      <View style={{padding: 16, gap: 8, alignItems: 'center'}} testID="error-boundary-fallback">
        <Text style={{fontSize: 13, color: colors.text, fontWeight: '600'}}>
          {this.props.title}
        </Text>
        <Text selectable style={{fontSize: 11.5, color: colors.muted}} numberOfLines={3}>
          {String(err?.message || err)}
        </Text>
        <Pressable
          onPress={this.reset}
          accessibilityRole="button"
          style={{
            paddingVertical: 6,
            paddingHorizontal: 14,
            borderRadius: 6,
            backgroundColor: colors.brand,
          }}
        >
          <Text style={{fontSize: 12, color: '#fff', fontWeight: '600'}}>
            {this.props.retryLabel}
          </Text>
        </Pressable>
      </View>
    );
  }
}
