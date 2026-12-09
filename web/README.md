# JClaw web UI

The web UI of the JClaw community edition. Components are written with React Native and built for the browser with **react-native-web** and esbuild.

## Build

Requires Node.js 22.6 or later (tests load `.ts` files directly with `--experimental-strip-types`) and pnpm.

```bash
pnpm install
pnpm build              # → web/bundle.web.js, web/chat-attachment-hash.worker.js, web/livekit-client.js, web/locale-*.json
pnpm watch              # incremental build while developing
pnpm typecheck          # tsconfig.web.json
pnpm test               # src/**/*.test.mjs
pnpm i18n:check         # all four locales have the same keys; no untranslated UI text
```

`react-dom` must have exactly the same version as `react`, or the page renders blank at runtime.

Build aliases (see `web/build-web.mjs`): `react-native → react-native-web`, `react-native-webview → web/rnw-webview-shim.tsx`. The main bundle has a size limit; the build fails if it is exceeded.

## Serving

The Docker image copies the built files to `/opt/jclaw/web`, and the `core` service serves them at `/app/` on the same origin as the API (cookies, sessions and fetch are all same-origin).

## Languages

Japanese is the default and is bundled into the main script. English, Simplified Chinese and Traditional Chinese are loaded on demand from `locale-*.json`. The initial language follows the browser and can be changed in Settings. Translations live in `src/i18n/locales/`.
