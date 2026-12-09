export const SSE_DEGRADE_AFTER_FAILURES = 5;
export const SSE_FALLBACK_POLL_MS = 12000;
export const SSE_WATCHDOG_MS = 40000;
const BACKOFF_LADDER_MS = [1000, 2000, 4000, 8000, 15000, 30000, 60000];
const JITTER_RATIO = 0.3;
export type SseRetryPlan = {
  delayMs: number;
  degraded: boolean;
};
export function sseRetryPlan(
  failureCount: number,
  random: () => number = Math.random,
): SseRetryPlan {
  const attempt = Math.max(1, Math.floor(failureCount));
  const base = BACKOFF_LADDER_MS[Math.min(attempt - 1, BACKOFF_LADDER_MS.length - 1)];
  const jittered = base * (1 - JITTER_RATIO + random() * JITTER_RATIO * 2);
  return {
    delayMs: Math.max(250, Math.round(jittered)),
    degraded: attempt >= SSE_DEGRADE_AFTER_FAILURES,
  };
}
