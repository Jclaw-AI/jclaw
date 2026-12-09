export type DynamicTextLanguage = 'zh' | 'ja' | 'en' | 'unknown';
export function dynamicTextLanguage(value: string): DynamicTextLanguage {
  const text = value.trim();
  if (!text) return 'unknown';
  const kana = (text.match(/[\u3040-\u30ff]/g) || []).length;
  const han = (text.match(/[\u3400-\u9fff]/g) || []).length;
  const latin = (text.match(/[A-Za-z]/g) || []).length;
  if (kana > 0) {
    if (han >= 8 && han > kana * 3) return 'zh';
    return 'ja';
  }
  if (han > 0) return 'zh';
  if (latin >= 3) return 'en';
  return 'unknown';
}
