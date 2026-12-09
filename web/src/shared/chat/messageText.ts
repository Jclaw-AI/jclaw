export function cleanVisibleChatMessage(value: unknown): string {
  return String(value ?? '')
    .replace(/\r\n?/g, '\n')
    .replace(/&nbsp;/gi, ' ')
    .replace(/[\u00AD\u034F\u061C\u180E\u200B-\u200D\u2060-\u206F\uFEFF]/g, '')
    .trim();
}
