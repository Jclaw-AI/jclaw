import assert from 'node:assert/strict';
import test from 'node:test';
import {qrChallengeExpired, qrPollDelay} from './qrLoginCore.ts';
test('QR polling accelerates after scan and stops on terminal status', () => {
  assert.equal(qrPollDelay('PENDING'), 1500);
  assert.equal(qrPollDelay('SCANNED'), 800);
  assert.equal(qrPollDelay('APPROVED'), 0);
  assert.equal(qrPollDelay('EXPIRED'), 0);
});
test('QR expiry honors both terminal status and server expiry time', () => {
  assert.equal(
    qrChallengeExpired(
      {status: 'PENDING', expiresAt: '2026-09-10T10:00:00Z'},
      Date.parse('2026-09-10T09:59:59Z'),
    ),
    false,
  );
  assert.equal(
    qrChallengeExpired(
      {status: 'PENDING', expiresAt: '2026-09-10T10:00:00Z'},
      Date.parse('2026-09-10T10:00:00Z'),
    ),
    true,
  );
  assert.equal(qrChallengeExpired({status: 'DENIED', expiresAt: '2099-01-01T00:00:00Z'}), true);
});
