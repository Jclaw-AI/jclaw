import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
const source = fs.readFileSync(new URL('./CallView.tsx', import.meta.url), 'utf8');
test('web call content and join requests stay inside the visible viewport', () => {
  assert.match(source, /const FLOATING_WINDOW_MARGIN = 16/);
  assert.match(source, /floatingGroupRef\.current\?\.getBoundingClientRect\(\)/);
  assert.match(source, /new ResizeObserver\(onResize\)/);
  assert.match(source, /maxHeight: 'calc\(100vh - 32px\)'/);
  assert.match(source, /maxHeight: 'calc\(100vh - 90px\)'/);
  assert.match(source, /overflow: 'auto'/);
  assert.match(source, /y: FLOATING_WINDOW_MARGIN/);
});
