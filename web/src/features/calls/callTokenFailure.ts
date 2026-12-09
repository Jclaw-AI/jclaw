export type CallTokenFailureKind = 'network' | 'retryable' | 'busy' | 'business';
export type CallTokenFailure = {
  kind: CallTokenFailureKind;
  autoRetry: boolean;
  terminal: boolean;
  serverMessage?: string;
};
export const CALL_TOKEN_RETRY_DELAYS_MS = [1000, 3000];
function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' ? (value as Record<string, unknown>) : null;
}
export function classifyCallTokenFailure(
  payload: unknown,
  httpStatus: number,
  threw: boolean,
): CallTokenFailure | null {
  const body = asRecord(payload);
  if (body?.busy === true) {
    return {kind: 'busy', autoRetry: false, terminal: true, serverMessage: strOrUndef(body.error)};
  }
  if (threw) {
    if (httpStatus === 0 || httpStatus >= 500) {
      return {
        kind: 'network',
        autoRetry: true,
        terminal: false,
        serverMessage: strOrUndef(body?.error),
      };
    }
    return {
      kind: 'business',
      autoRetry: false,
      terminal: true,
      serverMessage: strOrUndef(body?.error),
    };
  }
  const errorText = strOrUndef(body?.error);
  if (errorText) {
    if (body?.retryable === true) {
      return {kind: 'retryable', autoRetry: true, terminal: false, serverMessage: errorText};
    }
    return {kind: 'business', autoRetry: false, terminal: true, serverMessage: errorText};
  }
  if (body?.ok === false) {
    return {kind: 'business', autoRetry: false, terminal: true, serverMessage: undefined};
  }
  return null;
}
function strOrUndef(value: unknown): string | undefined {
  const text = typeof value === 'string' ? value.trim() : '';
  return text ? text : undefined;
}
export function shouldEndSessionOnTokenFailure(): boolean {
  return false;
}
