export function isSameUsername(left: string | undefined, right: string | undefined) {
  return (
    String(left || '')
      .trim()
      .toLowerCase() ===
    String(right || '')
      .trim()
      .toLowerCase()
  );
}
