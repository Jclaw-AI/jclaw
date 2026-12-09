import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
const source = fs.readFileSync(new URL('./ChatScreen.tsx', import.meta.url), 'utf8');
test('new conversations ignore pre-position scroll events until the latest message is visible', () => {
  assert.match(source, /const initialScrollPendingRef = useRef\(true\)/);
  assert.match(
    source,
    /if \(initialScrollPendingRef\.current\) \{\s*atBottomRef\.current = true;\s*return;/,
  );
  assert.match(source, /initialScrollPendingRef\.current = !opensSearchTarget/);
  assert.match(source, /onScrollBeginDrag=\{onMsgsScrollBeginDrag\}/);
  assert.match(
    source,
    /setTimeout\(\(\) => \{\s*jump\(\);\s*initialScrollPendingRef\.current = false;\s*\}, 500\)/,
  );
});
test('ordinary content growth follows only while the user remains near the bottom', () => {
  assert.match(
    source,
    /if \(initialScrollPendingRef\.current \|\| atBottomRef\.current\) scrollThreadToEnd\(\)/,
  );
  assert.match(source, /atBottomRef\.current = gap < 80/);
  assert.match(source, /historyAnchorRef\.current/);
});
