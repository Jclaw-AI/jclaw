import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdirSync} from 'node:fs';
import {fileURLToPath, pathToFileURL} from 'node:url';
import {dirname, join} from 'node:path';
import {build} from 'esbuild';
const here = dirname(fileURLToPath(import.meta.url));
const pkgRoot = join(here, '..', '..');
async function loadModules() {
  const entry = [
    `export {QueryClient, QueryObserver} from '@tanstack/react-query';`,
    `export {loadMonthPlan, planWeekQueryKey, weekOfDate, normWeek} from ${JSON.stringify(join(here, 'plan.ts'))};`,
    `export {getPlanWeek} from ${JSON.stringify(join(here, '..', 'shared', 'api', 'endpoints.ts'))};`,
  ].join('\n');
  const outDir = join(pkgRoot, 'node_modules', '.cache', 'startup-dedupe-test');
  mkdirSync(outDir, {recursive: true});
  const out = join(outDir, `bundle-${process.pid}.cjs`);
  await build({
    stdin: {contents: entry, resolveDir: here, loader: 'ts'},
    bundle: true,
    platform: 'node',
    format: 'cjs',
    outfile: out,
    logLevel: 'silent',
    packages: 'external',
    alias: {'react-native': 'react-native-web'},
    loader: {'.ttf': 'empty', '.png': 'empty'},
  });
  return import(pathToFileURL(out).href);
}
const hits = new Map();
let delayMs = 0;
function count(path) {
  return hits.get(path) || 0;
}
function resetHits() {
  hits.clear();
  delayMs = 0;
}
globalThis.fetch = async (input, init) => {
  const url = new URL(typeof input === 'string' ? input : input.url, 'https://jclaw.test');
  hits.set(url.pathname, count(url.pathname) + 1);
  if (delayMs) await new Promise((resolve) => setTimeout(resolve, delayMs));
  if (init?.signal?.aborted) throw Object.assign(new Error('aborted'), {name: 'AbortError'});
  let body = {};
  if (url.pathname === '/api/plan/week')
    body = {ok: true, week_of: url.searchParams.get('week_of'), items: []};
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: {'Content-Type': 'application/json'},
  });
};
const modsP = loadModules();
function newClient(QueryClient) {
  return new QueryClient({
    defaultOptions: {queries: {retry: 1, staleTime: 30000, refetchOnWindowFocus: false}},
  });
}
test('月视图与周计划共用 [plan-week, w, me]:本周不再重复请求', async () => {
  const m = await modsP;
  resetHits();
  const qc = newClient(m.QueryClient);
  const thisWeek = m.weekOfDate('2026-11-06');
  const week = new m.QueryObserver(qc, {
    queryKey: m.planWeekQueryKey(thisWeek),
    queryFn: () => m.getPlanWeek(thisWeek).then(m.normWeek),
  });
  const off = week.subscribe(() => {});
  try {
    const month = await m.loadMonthPlan(qc, 2026, 11);
    assert.ok(month && typeof month.byDate === 'object');
    assert.equal(count('/api/plan/week'), 6, '6 个周各一次,本周不重复');
    assert.deepEqual(m.planWeekQueryKey(thisWeek), ['plan-week', thisWeek, 'me']);
  } finally {
    off();
    qc.clear();
  }
});
test('共享的周请求被别处 cancelQueries 取消时,月视图退回直接请求,不失败', async () => {
  const m = await modsP;
  resetHits();
  delayMs = 20;
  const qc = newClient(m.QueryClient);
  const pending = m.loadMonthPlan(qc, 2026, 11);
  await new Promise((resolve) => setTimeout(resolve, 5));
  await qc.cancelQueries({queryKey: ['plan-week']});
  const month = await pending;
  assert.ok(month && typeof month.byDate === 'object');
  qc.clear();
});
