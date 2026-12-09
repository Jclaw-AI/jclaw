export type Withheld = {
  count: number;
  byType: Record<string, number>;
};
export function parseWithheld(raw: unknown): Withheld | null {
  if (!raw || typeof raw !== 'object') return null;
  const o = raw as Record<string, unknown>;
  if (typeof o.withheld_count !== 'number' || !Number.isFinite(o.withheld_count)) return null;
  const count = Math.max(0, Math.trunc(o.withheld_count));
  const byType: Record<string, number> = {};
  const src = o.withheld_by_type;
  if (src && typeof src === 'object' && !Array.isArray(src)) {
    for (const [k, v] of Object.entries(src as Record<string, unknown>)) {
      if (typeof v === 'number' && Number.isFinite(v) && v > 0) byType[k] = Math.trunc(v);
    }
  }
  return {count, byType};
}
export function canShowWithheld(opts: {searching: boolean; folderId: string}): boolean {
  return opts.searching || !opts.folderId;
}
export function withheldForType(w: Withheld | null, type: string): number {
  if (!w) return 0;
  const n = w.byType[type];
  return typeof n === 'number' && n > 0 ? n : 0;
}
export function withheldTotal(w: Withheld | null): number {
  return w ? w.count : 0;
}
