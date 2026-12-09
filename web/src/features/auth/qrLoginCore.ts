export type QrChallengeStatus =
  'PENDING' | 'SCANNED' | 'APPROVED' | 'CONSUMED' | 'DENIED' | 'CANCELLED' | 'EXPIRED';
export function qrChallengeExpired(
  challenge: {
    status: QrChallengeStatus;
    expiresAt: string;
  },
  now = Date.now(),
) {
  if (['EXPIRED', 'CANCELLED', 'DENIED', 'CONSUMED'].includes(challenge.status)) return true;
  const expires = Date.parse(challenge.expiresAt);
  return Number.isFinite(expires) && expires <= now;
}
export function qrPollDelay(status: QrChallengeStatus) {
  return status === 'SCANNED' ? 800 : status === 'PENDING' ? 1500 : 0;
}
