import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
const src = readFileSync(new URL('./DesktopShell.tsx', import.meta.url), 'utf8');
function styleBody(name) {
  const m = src.match(new RegExp(`\\n  ${name}: (\\{[^\\n]*\\}),\\n`));
  return m ? m[1] : '';
}
test('the shell root and window fill the viewport so panes scroll instead of growing the page', () => {
  for (const name of ['root', 'win', 'body', 'main']) {
    const body = styleBody(name);
    assert.match(body, /flex: 1/, `${name} must have flex: 1 (got ${body || 'nothing'})`);
    assert.match(body, /minHeight: 0/, `${name} must have minHeight: 0`);
  }
});
