export function toCssTextStyle(
  flat: Record<string, unknown> | null | undefined,
): Record<string, unknown> {
  if (!flat) return {};
  const out: Record<string, unknown> = {...flat};
  if (typeof out.lineHeight === 'number') out.lineHeight = `${out.lineHeight}px`;
  return out;
}
