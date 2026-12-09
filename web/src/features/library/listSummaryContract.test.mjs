import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8');
test('listResources 带 fields=summary', () => {
  const src = read('../../shared/api/endpoints.ts');
  const body = src.slice(
    src.indexOf('export function listResources('),
    src.indexOf('export function getResourceById('),
  );
  assert.match(body, /p\.set\('fields', 'summary'\)/);
});
test('列表消费方不读被瘦身裁掉的字段', () => {
  for (const rel of ['./LibraryScreen.tsx', '../../data/more.ts', '../settings/MineScreen.tsx']) {
    const src = read(rel);
    for (const key of ['content_base64', 'content_text', '_legacy_updates']) {
      assert.ok(!src.includes(key), `${rel} 读了列表瘦身已裁掉的 ${key}`);
    }
    assert.ok(
      !/\b(item|r|record|res)\??\.details\b/.test(src),
      `${rel} 读了列表瘦身已裁掉的 details`,
    );
  }
});
