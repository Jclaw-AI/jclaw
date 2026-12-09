export type ChatImageSize = {
  width: number;
  height: number;
};
const CHAT_IMAGE_MAX_WIDTH = 220;
const CHAT_IMAGE_MAX_HEIGHT = 260;
const CHAT_IMAGE_MIN_LONG_EDGE = 120;
export const CHAT_IMAGE_FALLBACK_SIZE: ChatImageSize = {width: 180, height: 180};
export function fitChatImageSize(rawWidth?: unknown, rawHeight?: unknown): ChatImageSize {
  const sourceWidth = Number(rawWidth);
  const sourceHeight = Number(rawHeight);
  if (!(sourceWidth > 0) || !(sourceHeight > 0)) return CHAT_IMAGE_FALLBACK_SIZE;
  const maxScale = Math.min(
    CHAT_IMAGE_MAX_WIDTH / sourceWidth,
    CHAT_IMAGE_MAX_HEIGHT / sourceHeight,
  );
  let scale = Math.min(1, maxScale);
  const scaledLongEdge = Math.max(sourceWidth, sourceHeight) * scale;
  if (scaledLongEdge < CHAT_IMAGE_MIN_LONG_EDGE) {
    scale = Math.min(maxScale, CHAT_IMAGE_MIN_LONG_EDGE / Math.max(sourceWidth, sourceHeight));
  }
  return {
    width: Math.max(1, Math.round(sourceWidth * scale)),
    height: Math.max(1, Math.round(sourceHeight * scale)),
  };
}
