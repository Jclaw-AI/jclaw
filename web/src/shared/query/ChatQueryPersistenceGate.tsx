import React, {useEffect, useMemo, useRef, useState} from 'react';
import {useQueryClient} from '@tanstack/react-query';
import {attachChatQueryPersist, restoreChatQueryCache} from '../storage/chatQueryPersist';
type Props = {
  enabled: boolean;
  username?: string;
  fallback?: React.ReactNode;
  children: React.ReactNode;
};
function normalizedUsername(value: unknown): string {
  return String(value || '')
    .trim()
    .toLowerCase();
}
export function ChatQueryPersistenceGate({enabled, username, fallback, children}: Props) {
  const queryClient = useQueryClient();
  const userKey = useMemo(() => normalizedUsername(username), [username]);
  const activeUserRef = useRef('');
  const detachRef = useRef<() => void>(() => undefined);
  const [readyUserKey, setReadyUserKey] = useState(enabled && userKey ? '' : 'disabled');
  useEffect(() => {
    let alive = true;
    detachRef.current();
    detachRef.current = () => undefined;
    if (!enabled || !userKey) {
      if (activeUserRef.current) queryClient.clear();
      activeUserRef.current = '';
      setReadyUserKey('disabled');
      return () => {
        alive = false;
      };
    }
    if (activeUserRef.current !== userKey) {
      queryClient.clear();
      activeUserRef.current = userKey;
    }
    setReadyUserKey('');
    restoreChatQueryCache(queryClient, userKey)
      .catch(() => false)
      .finally(() => {
        if (!alive) return;
        detachRef.current = attachChatQueryPersist(queryClient, userKey);
        setReadyUserKey(userKey);
      });
    return () => {
      alive = false;
      detachRef.current();
      detachRef.current = () => undefined;
    };
  }, [enabled, queryClient, userKey]);
  if (enabled && userKey && readyUserKey !== userKey) return <>{fallback ?? null}</>;
  return <>{children}</>;
}
