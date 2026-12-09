import {useEffect, useState} from 'react';
import {jstDayKey, millisecondsUntilNextJstDay} from './dayClock';
export function useCurrentJstDay(): string {
  const [today, setToday] = useState(jstDayKey);
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const schedule = () => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(refreshAndReschedule, millisecondsUntilNextJstDay());
    };
    let latest = jstDayKey();
    const refreshAndReschedule = () => {
      latest = jstDayKey();
      setToday((current) => {
        const next = latest;
        return next === current ? current : next;
      });
      schedule();
    };
    const onVisibilityChange = () => {
      if (typeof document === 'undefined' || document.visibilityState === 'visible')
        refreshAndReschedule();
    };
    schedule();
    const poll = setInterval(() => {
      if (jstDayKey() !== latest) refreshAndReschedule();
    }, 60 * 1000);
    if (typeof window !== 'undefined') window.addEventListener('focus', refreshAndReschedule);
    if (typeof document !== 'undefined')
      document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      if (timer) clearTimeout(timer);
      clearInterval(poll);
      if (typeof window !== 'undefined') window.removeEventListener('focus', refreshAndReschedule);
      if (typeof document !== 'undefined')
        document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, []);
  return today;
}
