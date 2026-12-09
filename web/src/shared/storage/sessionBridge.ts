export const AGENT_CONFIG_RELATIVE = '.jclaw-work-desktop/config.json';
export function buildAgentConfig(
  cookie: string,
  prev: Record<string, unknown> = {},
): Record<string, unknown> {
  return {
    ...prev,
    cookie,
    enableAppUsageTracking: prev.enableAppUsageTracking ?? true,
    enableAccessibilityTracking: prev.enableAccessibilityTracking ?? false,
  };
}
export type FsAdapter = {
  homeDir(): string;
  readFile(path: string): Promise<string>;
  writeFile(path: string, data: string): Promise<void>;
  unlink(path: string): Promise<void>;
};
let fsAdapter: FsAdapter | null = null;
let memoryCookie = '';
export function setFsAdapter(adapter: FsAdapter | null) {
  fsAdapter = adapter;
}
function join(home: string, rel: string) {
  return `${home.replace(/\/+$/, '')}/${rel}`;
}
export async function persistSharedCookie(cookie: string): Promise<void> {
  memoryCookie = cookie;
  if (!fsAdapter) return;
  const file = join(fsAdapter.homeDir(), AGENT_CONFIG_RELATIVE);
  let prev: Record<string, unknown> = {};
  try {
    prev = JSON.parse(await fsAdapter.readFile(file));
  } catch {}
  await fsAdapter.writeFile(file, JSON.stringify(buildAgentConfig(cookie, prev), null, 2));
}
export async function loadSharedCookie(): Promise<string> {
  if (!fsAdapter) return memoryCookie;
  try {
    const file = join(fsAdapter.homeDir(), AGENT_CONFIG_RELATIVE);
    const conf = JSON.parse(await fsAdapter.readFile(file));
    return String(conf?.cookie || '');
  } catch {
    return memoryCookie;
  }
}
export async function clearSharedCookie(): Promise<void> {
  memoryCookie = '';
  if (!fsAdapter) return;
  try {
    const file = join(fsAdapter.homeDir(), AGENT_CONFIG_RELATIVE);
    const conf = JSON.parse(await fsAdapter.readFile(file));
    delete conf.cookie;
    await fsAdapter.writeFile(file, JSON.stringify(conf, null, 2));
  } catch {}
}
