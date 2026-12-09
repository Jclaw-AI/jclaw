import {useCallback, useEffect, useRef, useState} from 'react';
import {
  bottomGap,
  countUnseenTail,
  isFarFromBottom,
  shouldShowJumpToLatest,
  type JumpToLatestMetrics,
} from './jumpToLatest';
export type JumpToLatestUi = {
  visible: boolean;
  pending: number;
};
type Options<
  T extends {
    id: string;
  },
> = {
  channelId: string;
  items: ReadonlyArray<T>;
  isOwn: (item: T) => boolean;
  nearThreshold: number;
  scrollToEnd: () => void;
};
export function useJumpToLatest<
  T extends {
    id: string;
  },
>(options: Options<T>) {
  const {channelId, items, isOwn, nearThreshold, scrollToEnd} = options;
  const [ui, setUi] = useState<JumpToLatestUi>({visible: false, pending: 0});
  const nearRef = useRef(true);
  const farRef = useRef(false);
  const pendingRef = useRef(0);
  const lastSeenIdRef = useRef('');
  const itemsRef = useRef(items);
  const isOwnRef = useRef(isOwn);
  const scrollToEndRef = useRef(scrollToEnd);
  itemsRef.current = items;
  isOwnRef.current = isOwn;
  scrollToEndRef.current = scrollToEnd;
  const publish = useCallback(() => {
    const visible = shouldShowJumpToLatest({
      far: farRef.current,
      near: nearRef.current,
      pending: pendingRef.current,
    });
    const pending = visible ? pendingRef.current : 0;
    setUi((prev) =>
      prev.visible === visible && prev.pending === pending ? prev : {visible, pending},
    );
  }, []);
  const markLatestSeen = useCallback(() => {
    const list = itemsRef.current;
    lastSeenIdRef.current = list.length ? list[list.length - 1].id : '';
    pendingRef.current = 0;
  }, []);
  const onScrollMetrics = useCallback(
    (metrics: JumpToLatestMetrics) => {
      nearRef.current = bottomGap(metrics) < nearThreshold;
      farRef.current = isFarFromBottom(metrics);
      if (nearRef.current) markLatestSeen();
      publish();
    },
    [markLatestSeen, nearThreshold, publish],
  );
  const onJump = useCallback(() => {
    nearRef.current = true;
    farRef.current = false;
    markLatestSeen();
    publish();
    scrollToEndRef.current();
  }, [markLatestSeen, publish]);
  const reset = useCallback(() => {
    nearRef.current = true;
    farRef.current = false;
    markLatestSeen();
    publish();
  }, [markLatestSeen, publish]);
  const prevChannelRef = useRef(channelId);
  useEffect(() => {
    if (prevChannelRef.current !== channelId) {
      prevChannelRef.current = channelId;
      reset();
      return;
    }
    if (nearRef.current || !lastSeenIdRef.current) {
      markLatestSeen();
    } else {
      pendingRef.current = countUnseenTail(items, lastSeenIdRef.current, isOwnRef.current);
    }
    publish();
  }, [channelId, items, markLatestSeen, publish, reset]);
  return {visible: ui.visible, pending: ui.pending, onScrollMetrics, onJump, reset};
}
