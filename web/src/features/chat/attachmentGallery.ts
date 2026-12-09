import type {ChatAttachment, ChatPostUI} from '../../data/chat';
import type {LightboxItem} from '../../components/Lightbox';
import {chatAttachmentReadUrl} from '../../shared/api/chatAttachmentTransfer';
import {attachmentGalleryKey} from './attachmentGalleryCore';
export {attachmentGalleryKey, stepGalleryIndex} from './attachmentGalleryCore';
export type AttachmentGallerySession = {
  items: LightboxItem[];
  index: number;
  originPostId?: string;
};
export function attachmentToGalleryItem(
  attachment: ChatAttachment,
  channelId: string,
  postId?: string,
): LightboxItem {
  const fallback = attachment.fileId ? chatAttachmentReadUrl(attachment.fileId) : '';
  return {
    url: attachment.url || attachment.downloadUrl || fallback,
    downloadUrl: attachment.downloadUrl || attachment.url || fallback,
    name: attachment.name,
    mime: attachment.mimeType,
    kind: attachment.kind,
    fileId: attachment.fileId,
    channelId,
    etag: attachment.etag,
    hash: attachment.hash,
    sizeBytes: attachment.sizeBytes,
    thumbnailUrl: attachment.thumbnailUrl,
    originPostId: postId,
  };
}
export function collectAttachmentGallery(posts: ChatPostUI[], channelId: string): LightboxItem[] {
  const seen = new Set<string>();
  const items: LightboxItem[] = [];
  posts.forEach((post) =>
    (post.attachments || []).forEach((attachment) => {
      if (attachment.kind === 'audio') return;
      const item = attachmentToGalleryItem(attachment, channelId, post.id);
      const key = attachmentGalleryKey(item);
      if (!key || seen.has(key)) return;
      seen.add(key);
      items.push(item);
    }),
  );
  return items;
}
export function openAttachmentGallery(
  items: LightboxItem[],
  target: LightboxItem,
): AttachmentGallerySession {
  const key = attachmentGalleryKey(target);
  const index = items.findIndex((item) => attachmentGalleryKey(item) === key);
  if (index >= 0) return {items, index, originPostId: target.originPostId};
  return {items: [...items, target], index: items.length, originPostId: target.originPostId};
}
