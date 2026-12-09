const MACHINE_CODE = /^[a-z0-9_]+$/;
export function splitApiError(payload: unknown): {
  code: string;
  message: string;
} {
  const body = payload as {
    error?: unknown;
    message?: unknown;
  } | null;
  const rawError = typeof body?.error === 'string' ? body.error.trim() : '';
  const rawMessage = typeof body?.message === 'string' ? body.message.trim() : '';
  if (rawError && MACHINE_CODE.test(rawError)) {
    return {code: rawError, message: rawMessage || rawError};
  }
  return {code: '', message: rawError || rawMessage};
}
export const CROSS_COMPANY_FORBIDDEN = 'cross_company_forbidden';
