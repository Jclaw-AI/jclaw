import {build} from 'esbuild';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
const dir = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(dir, '..');
const watch = process.argv.includes('--watch');
const productionBundleLimitBytes = 1600000;
const LAZY_LOCALES = ['zh-CN', 'zh-TW', 'en-US'];
async function emitLocaleAssets() {
  const fs = await import('node:fs/promises');
  const {createHash} = await import('node:crypto');
  const assets = {};
  for (const key of LAZY_LOCALES) {
    const src = path.join(root, 'src/i18n/locales', key + '.json');
    const raw = await fs.readFile(src);
    const compact = Buffer.from(JSON.stringify(JSON.parse(raw.toString('utf8'))), 'utf8');
    const hash = createHash('sha256').update(compact).digest('hex').slice(0, 10);
    const name = `locale-${key}-${hash}.json`;
    await fs.writeFile(path.join(dir, name), compact);
    assets[key] = name;
  }
  const keep = new Set(Object.values(assets));
  for (const f of await fs.readdir(dir)) {
    if (/^locale-.*\.json$/.test(f) && !keep.has(f)) await fs.unlink(path.join(dir, f));
  }
  return assets;
}
const config = {
  entryPoints: [path.join(root, 'index.web.tsx')],
  bundle: true,
  outfile: path.join(dir, 'bundle.web.js'),
  platform: 'browser',
  format: 'iife',
  target: ['es2020'],
  minify: !watch,
  jsx: 'automatic',
  loader: {'.js': 'jsx', '.png': 'dataurl', '.ttf': 'dataurl'},
  resolveExtensions: [
    '.web.tsx',
    '.web.ts',
    '.web.jsx',
    '.web.js',
    '.tsx',
    '.ts',
    '.jsx',
    '.js',
    '.json',
  ],
  mainFields: ['browser', 'module', 'main'],
  alias: {
    'react-native': 'react-native-web',
    'react-native-webview': path.join(dir, 'rnw-webview-shim.tsx'),
  },
  define: {
    'process.env.NODE_ENV': '"production"',
    __DEV__: 'false',
    global: 'window',
    __LOCALE_ASSETS__: JSON.stringify(JSON.stringify(await emitLocaleAssets())),
  },
  logLevel: 'info',
};
const workerConfig = {
  entryPoints: [path.join(root, 'src/shared/api/chatAttachmentHashWorker.ts')],
  bundle: true,
  outfile: path.join(dir, 'chat-attachment-hash.worker.js'),
  platform: 'browser',
  format: 'iife',
  target: ['es2020'],
  minify: !watch,
  logLevel: 'info',
};
const livekitConfig = {
  entryPoints: [path.join(root, 'src/features/calls/livekitClientEntry.ts')],
  bundle: true,
  outfile: path.join(dir, 'livekit-client.js'),
  platform: 'browser',
  format: 'iife',
  globalName: 'LivekitClient',
  target: ['es2020'],
  minify: !watch,
  logLevel: 'info',
};
if (watch) {
  const ctx = await (await import('esbuild')).context(config);
  const workerCtx = await (await import('esbuild')).context(workerConfig);
  const livekitCtx = await (await import('esbuild')).context(livekitConfig);
  await ctx.watch();
  await workerCtx.watch();
  await livekitCtx.watch();
  console.log('[web] watching…');
} else {
  await build(config);
  await build(workerConfig);
  await build(livekitConfig);
  const bundlePath = path.join(dir, 'bundle.web.js');
  const {size} = await (await import('node:fs/promises')).stat(bundlePath);
  if (size > productionBundleLimitBytes) {
    throw new Error(
      `[web] production bundle ${size} bytes exceeds ${productionBundleLimitBytes} byte limit`,
    );
  }
  console.log(`[web] built web/bundle.web.js (${size} bytes)`);
  await stampIndexHtml(bundlePath);
}
async function stampIndexHtml(bundle) {
  const fs = await import('node:fs/promises');
  const {createHash} = await import('node:crypto');
  const hash = createHash('sha256')
    .update(await fs.readFile(bundle))
    .digest('hex')
    .slice(0, 10);
  const indexPath = path.join(dir, 'index.html');
  const html = await fs.readFile(indexPath, 'utf8');
  const markers = html.match(/^(<<<<<<< |>>>>>>> |=======$)/gm);
  if (markers) {
    throw new Error(`[web] ${indexPath} 里有 ${markers.length} 行合并冲突标记,先解冲突再构建`);
  }
  const tags = html.match(/<script src="\.\/bundle\.web\.js(\?v=[0-9a-f]+)?"><\/script>/g) || [];
  if (tags.length !== 1) {
    throw new Error(`[web] ${indexPath} 里有 ${tags.length} 个 bundle script 标签,应当正好 1 个`);
  }
  const next = html.replace(
    /<script src="\.\/bundle\.web\.js(\?v=[0-9a-f]+)?"><\/script>/,
    `<script src="./bundle.web.js?v=${hash}"></script>`,
  );
  if (next !== html) await fs.writeFile(indexPath, next);
}
