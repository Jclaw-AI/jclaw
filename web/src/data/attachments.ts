import {useRef, useState} from 'react';
import {t} from '../i18n';
import {friendlyError} from './friendlyError';
import {Platform} from 'react-native';
import {uploadFile} from '../shared/api/endpoints';
import type {FileAttachment} from '../shared/api/types';
import type {AttachmentListItem} from '../components/AttachmentList';
let uploadSequence = 0;
function uploadId() {
  uploadSequence += 1;
  return `upload-${Date.now()}-${uploadSequence}`;
}
type PickerInput = HTMLInputElement & {
  showPicker?: () => void;
};
export type AttachmentDraft = {
  items: FileAttachment[];
  uploads: AttachmentListItem[];
  error: string;
};
function pickFile(): Promise<File | null> {
  return new Promise((resolve) => {
    if (Platform.OS !== 'web' || typeof document === 'undefined') return resolve(null);
    const input = document.createElement('input') as PickerInput;
    input.type = 'file';
    input.accept = '*/*';
    input.tabIndex = -1;
    input.setAttribute('aria-hidden', 'true');
    input.style.position = 'fixed';
    input.style.left = '-9999px';
    input.style.top = '0';
    input.style.opacity = '0';
    let settled = false;
    let focusTimer: number | null = null;
    const finish = (file: File | null) => {
      if (settled) return;
      settled = true;
      if (focusTimer) window.clearTimeout(focusTimer);
      window.removeEventListener('focus', onWindowFocus, true);
      input.onchange = null;
      input.remove();
      resolve(file);
    };
    input.addEventListener('change', () => finish(input.files?.[0] || null), {once: true});
    input.addEventListener('cancel', () => finish(null), {once: true});
    const onWindowFocus = () => {
      if (focusTimer) window.clearTimeout(focusTimer);
      focusTimer = window.setTimeout(() => finish(input.files?.[0] || null), 500);
    };
    document.body.appendChild(input);
    window.setTimeout(() => window.addEventListener('focus', onWindowFocus, true), 0);
    try {
      input.click();
    } catch {
      try {
        if (typeof input.showPicker === 'function') input.showPicker();
        else finish(null);
      } catch {
        finish(null);
      }
    }
  });
}
export function useAttachments(
  scope: 'checkin' | 'reminder' | 'general' | 'task' | 'assistant-attachment' | 'feedback',
) {
  const [items, setItems] = useState<FileAttachment[]>([]);
  const [sizes, setSizes] = useState<Record<string, number>>({});
  const [uploads, setUploads] = useState<AttachmentListItem[]>([]);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const generationRef = useRef(0);
  async function add() {
    const generation = generationRef.current;
    setErr('');
    let f: File | null = null;
    try {
      f = await pickFile();
    } catch (e: any) {
      if (generationRef.current !== generation) return;
      setErr(`${t('common.pickFileFailed')}：${friendlyError(e, t, 'attachments:pick')}`);
      return;
    }
    if (!f || generationRef.current !== generation) return;
    const placeholder: AttachmentListItem = {
      id: uploadId(),
      name: f.name,
      mime: f.type || 'application/octet-stream',
      uploadStatus: 'uploading',
    };
    setUploads((list) => [...list, placeholder]);
    setBusy(true);
    try {
      const r: any = await uploadFile(scope, f, f.name, f.type || 'application/octet-stream');
      if (generationRef.current !== generation) return;
      if (r?.error) {
        setErr(String(r.error));
        setUploads((list) =>
          list.map((item) =>
            item.id === placeholder.id ? {...item, uploadStatus: 'failed'} : item,
          ),
        );
      } else if (r?.file_id || r?.id) {
        const fileId = String(r.file_id || r.id);
        const bytes = Number(r.size) > 0 ? Number(r.size) : f!.size;
        if (bytes > 0) setSizes((map) => ({...map, [fileId]: bytes}));
        setItems((list) => [
          ...list,
          {
            file_id: fileId,
            name: String(r.name || f!.name),
            mime: String(r.mime || f!.type || ''),
            url: String(r.url || ''),
          },
        ]);
        setUploads((list) => list.filter((item) => item.id !== placeholder.id));
      } else {
        setErr(t('common.uploadNoFileId'));
        setUploads((list) =>
          list.map((item) =>
            item.id === placeholder.id ? {...item, uploadStatus: 'failed'} : item,
          ),
        );
      }
    } catch (e: any) {
      if (generationRef.current !== generation) return;
      setErr(`${t('common.uploadFailed')}：${friendlyError(e, t, 'attachments:upload')}`);
      setUploads((list) =>
        list.map((item) => (item.id === placeholder.id ? {...item, uploadStatus: 'failed'} : item)),
      );
    } finally {
      if (generationRef.current === generation) setBusy(false);
    }
  }
  function remove(fileId: string) {
    setItems((list) => list.filter((a) => a.file_id !== fileId));
    setUploads((list) => list.filter((a) => a.id !== fileId));
  }
  function clear() {
    generationRef.current += 1;
    setItems([]);
    setSizes({});
    setUploads([]);
    setErr('');
    setBusy(false);
  }
  function restore(draft: AttachmentDraft) {
    generationRef.current += 1;
    setItems([...draft.items]);
    setUploads([...draft.uploads]);
    setErr(draft.error);
    setBusy(false);
  }
  const displayItems: AttachmentListItem[] = [...items, ...uploads];
  return {items, sizes, uploads, displayItems, busy, err, add, remove, clear, restore};
}
