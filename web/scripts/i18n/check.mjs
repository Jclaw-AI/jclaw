#!/usr/bin/env node
import {readFileSync, readdirSync, statSync} from 'fs';
import {join, dirname} from 'path';
import {fileURLToPath} from 'url';
const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..', '..');
const LOCALE_DIR = join(ROOT, 'src/i18n/locales');
const LOCALES = ['zh-CN', 'zh-TW', 'ja-JP', 'en-US'];
const SRC = join(ROOT, 'src');
const SKIP_DIRS = ['node_modules', '__tests__', 'dist'];
const SKIP_PATHS = [
  'src/data/appRealtime.ts',
  'src/data/chat.ts',
  'src/data/live.ts',
  'src/data/model.ts',
  'src/data/more.ts',
  'src/data/plan.ts',
  'src/data/seed.ts',
];
const SKIP_PATH_PREFIXES = [];
const EMPTY_OK = new Set(['meet.people']);
const CN = /[一-鿿]/;
const args = process.argv.slice(2);
const onlyKeys = args.includes('--keys');
const onlyBare = args.includes('--bare');
let failed = false;
function checkKeys() {
  const dicts = {};
  for (const loc of LOCALES) {
    try {
      dicts[loc] = JSON.parse(readFileSync(join(LOCALE_DIR, `${loc}.json`), 'utf8'));
    } catch (e) {
      console.error(`✗ 无法读取/解析 ${loc}.json: ${e.message}`);
      failed = true;
      return;
    }
  }
  const baseKeys = new Set(Object.keys(dicts['zh-CN']));
  console.log(`i18n: zh-CN 基准 ${baseKeys.size} 个 key`);
  for (const loc of LOCALES) {
    const keys = new Set(Object.keys(dicts[loc]));
    const missing = [...baseKeys].filter((k) => !keys.has(k));
    const extra = [...keys].filter((k) => !baseKeys.has(k));
    const empty = Object.entries(dicts[loc])
      .filter(([k, v]) => (typeof v !== 'string' || v.trim() === '') && !EMPTY_OK.has(k))
      .map(([k]) => k);
    if (missing.length || extra.length || empty.length) {
      failed = true;
      console.error(`✗ ${loc}: 缺 ${missing.length} / 多 ${extra.length} / 空值 ${empty.length}`);
      if (missing.length)
        console.error(
          `   缺: ${missing.slice(0, 20).join(', ')}${missing.length > 20 ? ' …' : ''}`,
        );
      if (extra.length)
        console.error(`   多: ${extra.slice(0, 20).join(', ')}${extra.length > 20 ? ' …' : ''}`);
      if (empty.length)
        console.error(`   空值: ${empty.slice(0, 20).join(', ')}${empty.length > 20 ? ' …' : ''}`);
    } else {
      console.log(`✓ ${loc}: ${keys.size} 个 key，齐全无空值`);
    }
  }
  if (failed) console.error('\n→ 修复：运行 `npm run i18n:fill` 自动补齐缺失语言。');
}
function walk(d, out = []) {
  for (const e of readdirSync(d)) {
    const p = join(d, e);
    const s = statSync(p);
    if (s.isDirectory()) {
      if (SKIP_DIRS.includes(e)) continue;
      walk(p, out);
    } else if (/\.(tsx?)$/.test(e) && !p.includes('/i18n/') && !/\.test\.tsx?$/.test(e)) {
      out.push(p);
    }
  }
  return out;
}
function stripComments(lines) {
  const out = [];
  let inBlock = false;
  for (const L of lines) {
    let s = L;
    if (inBlock) {
      if (s.includes('*/')) {
        s = s.slice(s.indexOf('*/') + 2);
        inBlock = false;
      } else {
        out.push('');
        continue;
      }
    }
    s = s.replace(/\{?\/\*[^]*?\*\/\}?/g, '');
    const open = s.search(/\{?\/\*/);
    if (open !== -1) {
      s = s.slice(0, open);
      inBlock = true;
    }
    s = s.replace(/\/\/.*$/, '');
    out.push(s);
  }
  return out;
}
const strLit = /(['"`])[^'"`\n]*[一-鿿][^'"`\n]*\1/;
const jsxText = />[^<>{}]*[一-鿿][^<>{}]*</;
function checkBare() {
  const files = walk(SRC);
  const hits = [];
  for (const f of files) {
    const rel = f.slice(ROOT.length + 1);
    if (SKIP_PATH_PREFIXES.some((p) => rel.startsWith(p))) continue;
    if (SKIP_PATHS.includes(rel)) continue;
    const raw = readFileSync(f, 'utf8');
    if (raw.includes('i18n-ignore-file')) continue;
    const lines = raw.split('\n');
    const code = stripComments(lines);
    for (let i = 0; i < code.length; i++) {
      const c = code[i];
      if (!CN.test(c)) continue;
      if (lines[i].includes('i18n-ignore')) continue;
      if (!strLit.test(c) && !jsxText.test(c)) continue;
      hits.push(`${rel}:${i + 1}  ${lines[i].trim().slice(0, 90)}`);
    }
  }
  if (hits.length) {
    failed = true;
    console.error(
      `\n✗ 发现 ${hits.length} 处裸中文（应改用 t('key')；确属数据请加 // i18n-ignore）：`,
    );
    hits.slice(0, 60).forEach((h) => console.error('   ' + h));
    if (hits.length > 60) console.error(`   … 还有 ${hits.length - 60} 处`);
  } else {
    console.log('✓ 无裸中文');
  }
}
if (!onlyBare) checkKeys();
if (!onlyKeys) checkBare();
process.exit(failed ? 1 : 0);
