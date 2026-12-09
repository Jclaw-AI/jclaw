type QueuedJob = () => void;
export function createTranslationScheduler(maxConcurrent: number) {
  const limit = Math.max(1, Math.floor(maxConcurrent));
  const queued: QueuedJob[] = [];
  let active = 0;
  const pump = () => {
    while (active < limit && queued.length > 0) {
      const job = queued.shift();
      job?.();
    }
  };
  return function schedule<T>(work: () => Promise<T>): Promise<T> {
    return new Promise<T>((resolve, reject) => {
      queued.push(() => {
        active += 1;
        work()
          .then(resolve, reject)
          .finally(() => {
            active -= 1;
            pump();
          });
      });
      pump();
    });
  };
}
export const scheduleDynamicTranslation = createTranslationScheduler(2);
