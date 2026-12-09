import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {dirname, join} from 'node:path';
const SRC = join(dirname(fileURLToPath(import.meta.url)), 'index.tsx');
export function stripCommentsAndStrings(code) {
  let out = '';
  let i = 0;
  const n = code.length;
  while (i < n) {
    const c = code[i];
    const d = code[i + 1];
    if (c === '/' && d === '/') {
      while (i < n && code[i] !== '\n') i += 1;
    } else if (c === '/' && d === '*') {
      i += 2;
      while (i < n && !(code[i] === '*' && code[i + 1] === '/')) i += 1;
      i += 2;
    } else if (c === '"' || c === "'" || c === '`') {
      const q = c;
      i += 1;
      while (i < n && code[i] !== q) i += code[i] === '\\' ? 2 : 1;
      i += 1;
      out += '""';
    } else {
      out += c;
      i += 1;
    }
  }
  return out;
}
test('剥离器本身可信：注释与字符串里的名字必须被吃掉', () => {
  assert.equal(stripCommentsAndStrings('a // dictVersion\nb').includes('dictVersion'), false);
  assert.equal(stripCommentsAndStrings('a /* dictVersion */ b').includes('dictVersion'), false);
  assert.equal(stripCommentsAndStrings('const s = "dictVersion";').includes('dictVersion'), false);
  assert.equal(
    stripCommentsAndStrings('const s = `x dictVersion y`;').includes('dictVersion'),
    false,
  );
  assert.equal(stripCommentsAndStrings('const dictVersion = 0;').includes('dictVersion'), true);
});
test('字典到货后必须能触发重渲染：t 的依赖里有字典版本号', () => {
  const code = stripCommentsAndStrings(readFileSync(SRC, 'utf8'));
  assert.match(code, /\[\s*dictVersion\s*,\s*bump\s*\]\s*=\s*useState/, '字典版本号必须是 state');
  const deps = code.match(/\[\s*locale\s*,\s*dictVersion\s*,?\s*\]\s*,?\s*\)\s*;/);
  assert.ok(deps, 't 的 useCallback 依赖里必须同时有 locale 和 dictVersion');
});
