export type SessionProbeResult = 'valid' | 'invalid' | 'unknown';
export function classifySessionProbe(status: number | null, payload: unknown): SessionProbeResult {
  if (status == null) return 'unknown';
  if (status === 401) return 'invalid';
  if (status < 200 || status >= 300) return 'unknown';
  const body = payload as {
    authenticated?: unknown;
    need_relogin?: unknown;
  } | null;
  if (!body || typeof body !== 'object') return 'unknown';
  if (body.authenticated === false || body.need_relogin === true) return 'invalid';
  return 'valid';
}
export type SessionRecheckGate = {
  check: () => Promise<SessionProbeResult>;
  noteUnauthorized: (result: SessionProbeResult, at?: number) => SessionProbeResult;
  reset: () => void;
};
export function createSessionRecheckGate({
  probe,
  validTtlMs = 30000,
  persistentValidMs = 8 * 60000,
  streakGapMs = 2 * 60000,
  now = () => Date.now(),
}: {
  probe: () => Promise<SessionProbeResult>;
  validTtlMs?: number;
  persistentValidMs?: number;
  streakGapMs?: number;
  now?: () => number;
}): SessionRecheckGate {
  let inflight: Promise<SessionProbeResult> | null = null;
  let lastValidAt = -Infinity;
  let generation = 0;
  let streakStart: number | null = null;
  let lastUnauthorizedAt = -Infinity;
  const noteUnauthorized = (result: SessionProbeResult, at = now()): SessionProbeResult => {
    const prevAt = lastUnauthorizedAt;
    lastUnauthorizedAt = Math.max(prevAt, at);
    if (result !== 'valid') {
      if (result === 'invalid') streakStart = null;
      return result;
    }
    if (streakStart == null || at - prevAt > streakGapMs) streakStart = at;
    if (at - streakStart >= persistentValidMs) {
      streakStart = null;
      return 'invalid';
    }
    return 'valid';
  };
  const check = () => {
    if (now() - lastValidAt < validTtlMs) return Promise.resolve<SessionProbeResult>('valid');
    if (inflight) return inflight;
    const gen = generation;
    const run = (async (): Promise<SessionProbeResult> => {
      let result: SessionProbeResult;
      try {
        result = await probe();
      } catch {
        result = 'unknown';
      }
      if (gen === generation && result === 'valid') lastValidAt = now();
      return result;
    })();
    inflight = run;
    void run.finally(() => {
      if (inflight === run) inflight = null;
    });
    return run;
  };
  const reset = () => {
    generation += 1;
    lastValidAt = -Infinity;
    inflight = null;
    streakStart = null;
    lastUnauthorizedAt = -Infinity;
  };
  return {check, noteUnauthorized, reset};
}
export function createReloginGuard<T>({
  gate,
  onConfirmedInvalid,
  now = () => Date.now(),
}: {
  gate: SessionRecheckGate;
  onConfirmedInvalid: (input: T) => void;
  now?: () => number;
}) {
  return async (input: T): Promise<SessionProbeResult> => {
    const at = now();
    const result = gate.noteUnauthorized(await gate.check(), at);
    if (result === 'invalid') onConfirmedInvalid(input);
    return result;
  };
}
