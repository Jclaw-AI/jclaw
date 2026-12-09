export type OptimisticAttachmentInput = {
  fileId?: string;
  name?: string;
  kind?: string;
  url?: string;
  thumbnailUrl?: string;
  downloadUrl?: string;
  mimeType?: string;
};
export type WirePostAttachment = {
  file_id?: string;
  name?: string;
  kind?: string;
  url?: string;
  thumbnail_url?: string;
  download_url?: string;
  mime_type?: string;
};
export function toWireAttachments(
  list: OptimisticAttachmentInput[] | null | undefined,
): WirePostAttachment[] | undefined {
  if (!list || !list.length) return undefined;
  return list.map((attachment) => ({
    ...(attachment.fileId ? {file_id: attachment.fileId} : {}),
    name: attachment.name,
    kind: attachment.kind,
    url: attachment.url,
    thumbnail_url: attachment.thumbnailUrl,
    download_url: attachment.downloadUrl,
    mime_type: attachment.mimeType,
  }));
}
export function mergeSentAttachments(
  serverAttachments: unknown,
  optimistic: OptimisticAttachmentInput[] | null | undefined,
): WirePostAttachment[] | undefined {
  if (Array.isArray(serverAttachments) && serverAttachments.length) {
    return serverAttachments as WirePostAttachment[];
  }
  return toWireAttachments(optimistic);
}
