import React, {createContext, useCallback, useContext, useEffect, useRef, useState} from 'react';
import {useQueryClient} from '@tanstack/react-query';
import {
  deriveRole,
  desktopLogin,
  fetchSession,
  logoutSession,
  probeSessionStatus,
  type RoleTitleKey,
  SessionUser,
  ViewerRole,
} from '../../shared/api/auth';
import {
  clearSessionCookie,
  setApiReloginHandler,
  setSessionRenewalHandler,
  setSessionCookie,
} from '../../shared/api/http';
import {
  clearSharedCookie,
  loadSharedCookie,
  persistSharedCookie,
} from '../../shared/storage/sessionBridge';
import {
  companyScopeOf,
  shouldResetPeopleCaches,
  serializeScope,
  parseScope,
  COMPANY_SCOPE_STORAGE_KEY,
  PEOPLE_CACHE_LOCAL_KEYS,
  PEOPLE_CACHE_QUERY_HEADS,
} from './companyScope';
import {clearChatQueryCacheStorage} from '../../shared/storage/chatQueryPersist';
import {setChatAttachmentCacheUserScope} from '../../shared/api/chatAttachmentTransfer';
import {endPresenceSession} from '../../shared/presence';
import {clearChatDrafts} from '../chat/chatDrafts';
import {resetDesktopEventStream} from '../../shared/desktopEventStream';
import {setActiveAppChatChannel} from '../../shared/appRealtimeBus';
import {useI18n} from '../../i18n';
import {clearExplicitLogout, hasExplicitLogoutMarker, markExplicitLogout} from './logoutMarker';
import {createReloginGuard, createSessionRecheckGate} from './sessionRecheck';
type AuthState = {
  user: SessionUser | null;
  role: ViewerRole;
  title: string;
  titleKey: RoleTitleKey;
  loading: boolean;
  demo: boolean;
  reloginReason: string;
  login: (loginId: string, password: string) => Promise<void>;
  acceptQrLogin: (result: {cookie: string; user: SessionUser}) => Promise<void>;
  logout: () => Promise<void>;
  refresh: () => Promise<void>;
};
const AuthContext = createContext<AuthState | null>(null);
export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used within AuthProvider');
  return ctx;
}
export function AuthProvider({
  children,
  seedUser,
}: {
  children: React.ReactNode;
  seedUser?: SessionUser;
}) {
  const {t} = useI18n();
  const queryClient = useQueryClient();
  const [user, setUser] = useState<SessionUser | null>(seedUser ?? null);
  const [loading, setLoading] = useState(!seedUser);
  const [reloginReason, setReloginReason] = useState('');
  const userRef = useRef<SessionUser | null>(seedUser ?? null);
  const authEpochRef = useRef(0);
  const acceptRenewalsRef = useRef(true);
  const sessionRecheckRef = useRef(createSessionRecheckGate({probe: probeSessionStatus}));
  const clearLocalSession = useCallback(
    async (username?: string) => {
      resetDesktopEventStream();
      setActiveAppChatChannel();
      setChatAttachmentCacheUserScope();
      clearSessionCookie();
      clearChatDrafts();
      queryClient.clear();
      setUser(null);
      setLoading(false);
      const cleanup = [clearSharedCookie()];
      if (username) cleanup.push(clearChatQueryCacheStorage(username));
      await Promise.allSettled(cleanup);
    },
    [queryClient],
  );
  useEffect(() => {
    userRef.current = user;
    setChatAttachmentCacheUserScope(user?.username);
  }, [user]);
  useEffect(() => {
    const next = companyScopeOf(user);
    if (!next.username) return;
    let prev = null;
    try {
      prev = parseScope(globalThis.localStorage?.getItem(COMPANY_SCOPE_STORAGE_KEY));
    } catch {
      prev = null;
    }
    if (!shouldResetPeopleCaches(prev, next)) return;
    for (const head of PEOPLE_CACHE_QUERY_HEADS) {
      queryClient.removeQueries({queryKey: [head]});
    }
    for (const key of PEOPLE_CACHE_LOCAL_KEYS) {
      try {
        globalThis.localStorage?.removeItem(key);
      } catch {}
    }
    void clearChatQueryCacheStorage(next.username);
    if (prev?.username && prev.username !== next.username) {
      void clearChatQueryCacheStorage(prev.username);
    }
    try {
      globalThis.localStorage?.setItem(COMPANY_SCOPE_STORAGE_KEY, serializeScope(next));
    } catch {}
  }, [user, queryClient]);
  useEffect(() => {
    if (seedUser) return;
    let alive = true;
    const epoch = authEpochRef.current;
    (async () => {
      try {
        if (hasExplicitLogoutMarker()) {
          clearSessionCookie();
          await clearSharedCookie();
          return;
        }
        const cookie = await loadSharedCookie();
        if (cookie && epoch === authEpochRef.current) setSessionCookie(cookie);
        const u = await fetchSession();
        if (alive && epoch === authEpochRef.current && u) setUser(u);
      } finally {
        if (alive && epoch === authEpochRef.current) setLoading(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, []);
  useEffect(() => {
    const guard = createReloginGuard<{
      message: string;
      epoch: number;
    }>({
      gate: sessionRecheckRef.current,
      onConfirmedInvalid: ({message, epoch}) => {
        if (epoch !== authEpochRef.current) return;
        setReloginReason(message || t('auth.sessionExpired'));
        const username = userRef.current?.username;
        markExplicitLogout();
        authEpochRef.current += 1;
        acceptRenewalsRef.current = false;
        void clearLocalSession(username);
      },
    });
    setApiReloginHandler(({message}) => {
      void guard({message, epoch: authEpochRef.current});
    });
    return () => setApiReloginHandler(null);
  }, [clearLocalSession, t]);
  useEffect(() => {
    setSessionRenewalHandler((cookie) => {
      if (!cookie || !acceptRenewalsRef.current) return;
      void persistSharedCookie(cookie);
    });
    return () => setSessionRenewalHandler(null);
  }, []);
  const login = useCallback(async (loginId: string, password: string) => {
    clearExplicitLogout();
    sessionRecheckRef.current.reset();
    const epoch = ++authEpochRef.current;
    acceptRenewalsRef.current = true;
    setReloginReason('');
    const {cookie, user: u} = await desktopLogin(loginId, password);
    if (epoch !== authEpochRef.current) {
      if (!acceptRenewalsRef.current) clearSessionCookie();
      return;
    }
    await persistSharedCookie(cookie);
    if (epoch === authEpochRef.current) setUser(u);
    else if (!acceptRenewalsRef.current) await clearSharedCookie();
  }, []);
  const acceptQrLogin = useCallback(
    async ({cookie, user: nextUser}: {cookie: string; user: SessionUser}) => {
      clearExplicitLogout();
      sessionRecheckRef.current.reset();
      const epoch = ++authEpochRef.current;
      acceptRenewalsRef.current = true;
      setReloginReason('');
      if (cookie && epoch === authEpochRef.current) await persistSharedCookie(cookie);
      if (epoch === authEpochRef.current) setUser(nextUser);
      else if (!acceptRenewalsRef.current) await clearSharedCookie();
    },
    [],
  );
  const logout = useCallback(async () => {
    const username = userRef.current?.username;
    markExplicitLogout();
    sessionRecheckRef.current.reset();
    authEpochRef.current += 1;
    acceptRenewalsRef.current = false;
    const remoteCleanup = Promise.allSettled([
      username ? endPresenceSession() : Promise.resolve(),
      logoutSession(),
    ]);
    await clearLocalSession(username);
    await remoteCleanup;
  }, [clearLocalSession]);
  const refresh = useCallback(async () => {
    if (seedUser) return;
    const epoch = authEpochRef.current;
    try {
      const u = await fetchSession();
      if (epoch === authEpochRef.current && u) setUser(u);
    } catch {}
  }, [seedUser]);
  const {role, title, titleKey} = deriveRole(user);
  return (
    <AuthContext.Provider
      value={{
        user,
        role,
        title,
        titleKey,
        loading,
        demo: !!seedUser,
        reloginReason,
        login,
        acceptQrLogin,
        logout,
        refresh,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
}
