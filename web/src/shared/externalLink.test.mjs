import assert from 'node:assert/strict';
import test from 'node:test';
import {safeExternalUrl} from './externalLink.ts';
test('web, mail and phone links open as-is', () => {
  for (const url of [
    'https://example.com/a?b=1',
    'http://intranet.local/x',
    'mailto:a@b.co',
    'tel:+81-3-1234',
  ]) {
    assert.equal(safeExternalUrl(url), url);
  }
  assert.equal(safeExternalUrl('  https://example.com  '), 'https://example.com');
});
test('script and data links are refused, including obfuscated spellings', () => {
  for (const url of [
    'javascript:alert(1)',
    'JavaScript:alert(1)',
    ' javascript:alert(1)',
    'java\tscript:alert(1)',
    'java\nscript:alert(1)',
    'data:text/html,<script>alert(1)</script>',
    'vbscript:msgbox(1)',
    'file:///etc/passwd',
  ]) {
    assert.equal(safeExternalUrl(url), '', url);
  }
});
test('same-site relative paths stay; protocol-relative hosts do not', () => {
  assert.equal(
    safeExternalUrl('/api/resources/files/f1?download=1'),
    '/api/resources/files/f1?download=1',
  );
  assert.equal(safeExternalUrl('//evil.example.com/x'), '');
  assert.equal(safeExternalUrl('/\\evil.example.com'), '');
});
test('bare host names get https; junk and empty values do nothing', () => {
  assert.equal(safeExternalUrl('www.example.com/path'), 'https://www.example.com/path');
  assert.equal(safeExternalUrl('example.co.jp'), 'https://example.co.jp');
  for (const v of ['', null, undefined, 'not a link', '备注文字'])
    assert.equal(safeExternalUrl(v), '');
});
