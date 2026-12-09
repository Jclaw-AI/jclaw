import {sha256} from '@noble/hashes/sha256';
const hasher = sha256.create();
self.onmessage = (event) => {
  try {
    if (event.data?.type === 'chunk') {
      hasher.update(new Uint8Array(event.data.chunk));
      self.postMessage({type: 'chunk'});
    } else if (event.data?.type === 'digest') {
      const hash = hasher
        .digest()
        .reduce((hex, value) => hex + value.toString(16).padStart(2, '0'), '');
      self.postMessage({type: 'digest', hash});
    }
  } catch (error) {
    self.postMessage({
      type: 'error',
      message: error instanceof Error ? error.message : String(error),
    });
  }
};
self.postMessage({type: 'ready'});
