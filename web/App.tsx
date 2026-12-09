import React, {useEffect} from 'react';
import {ActivityIndicator, SafeAreaView, StatusBar, StyleSheet, View} from 'react-native';
import {QueryClientProvider} from '@tanstack/react-query';
import {DesktopShell} from './src/shell/DesktopShell';
import {AuthProvider, useAuth} from './src/features/auth/AuthProvider';
import {LoginScreen} from './src/features/auth/LoginScreen';
import {safeLoginNextPath} from './src/features/auth/loginNavigation';
import {I18nProvider, t} from './src/i18n';
import {ErrorBoundary} from './src/components/ErrorBoundary';
import {ChatQueryPersistenceGate} from './src/shared/query/ChatQueryPersistenceGate';
import {queryClient} from './src/shared/query/client';
import {colors} from './src/theme/tokens';
function SignedInGate(): React.JSX.Element {
  const next = safeLoginNextPath(globalThis.location?.search || '');
  useEffect(() => {
    if (next) globalThis.location?.replace(next);
  }, [next]);
  if (next) {
    return (
      <View style={styles.center}>
        <ActivityIndicator color={colors.brand} />
      </View>
    );
  }
  return <DesktopShell />;
}
function Gate(): React.JSX.Element {
  const {user, loading} = useAuth();
  if (loading) {
    return (
      <View style={styles.center}>
        <ActivityIndicator color={colors.brand} />
      </View>
    );
  }
  return user ? <SignedInGate /> : <LoginScreen />;
}
function PersistedGate(): React.JSX.Element {
  const {user, loading, demo} = useAuth();
  const fallback = (
    <View style={styles.center}>
      <ActivityIndicator color={colors.brand} />
    </View>
  );
  return (
    <ChatQueryPersistenceGate
      enabled={!demo && !loading && !!user}
      username={user?.username}
      fallback={fallback}
    >
      <Gate />
    </ChatQueryPersistenceGate>
  );
}
function App(): React.JSX.Element {
  return (
    <QueryClientProvider client={queryClient}>
      <I18nProvider>
        <AuthProvider>
          <SafeAreaView style={styles.root}>
            <StatusBar barStyle="dark-content" />

            <ErrorBoundary
              name="App"
              title={t('shell.renderFailed')}
              retryLabel={t('common.retry')}
            >
              <PersistedGate />
            </ErrorBoundary>
          </SafeAreaView>
        </AuthProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
}
const styles = StyleSheet.create({
  root: {flex: 1, backgroundColor: colors.bg},
  center: {flex: 1, alignItems: 'center', justifyContent: 'center'},
});
export default App;
