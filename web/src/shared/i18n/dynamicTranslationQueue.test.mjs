import assert from 'node:assert/strict';
import test from 'node:test';
import {createTranslationScheduler} from './dynamicTranslationQueue.ts';
test('translation scheduler bounds concurrent work', async () => {
  const schedule = createTranslationScheduler(2);
  let active = 0;
  let peak = 0;
  const releases = [];
  const jobs = Array.from({length: 5}, (_, index) =>
    schedule(async () => {
      active += 1;
      peak = Math.max(peak, active);
      await new Promise((resolve) => releases.push(resolve));
      active -= 1;
      return index;
    }),
  );
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(active, 2);
  while (active > 0) {
    releases.splice(0).forEach((release) => release());
    await new Promise((resolve) => setImmediate(resolve));
  }
  assert.deepEqual(await Promise.all(jobs), [0, 1, 2, 3, 4]);
  assert.equal(peak, 2);
});
test('translation scheduler continues after a rejected job', async () => {
  const schedule = createTranslationScheduler(1);
  const first = schedule(async () => {
    throw new Error('temporary failure');
  });
  const second = schedule(async () => 'translated');
  await assert.rejects(first, /temporary failure/);
  assert.equal(await second, 'translated');
});
