import {useCallback, useRef, useState} from 'react';
import {t} from '../i18n';
import {friendlyError} from './friendlyError';
import {Platform} from 'react-native';
import {transcribeVoice} from '../shared/api/endpoints';
export function useVoiceInput(onText: (text: string) => void) {
  const [recording, setRecording] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const recRef = useRef<any>(null);
  const toggle = useCallback(async () => {
    setErr('');
    if (Platform.OS !== 'web' || typeof navigator === 'undefined' || !navigator.mediaDevices) {
      setErr(t('common.recordNoHttps'));
      return;
    }
    if (recording) {
      recRef.current?.stop();
      return;
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({audio: true});
      const MR = (window as any).MediaRecorder;
      if (!MR) {
        stream.getTracks().forEach((t: any) => t.stop());
        setErr(t('common.recordUnsupported'));
        return;
      }
      const candidates = ['audio/webm;codecs=opus', 'audio/webm', 'audio/mp4', 'audio/ogg'];
      const picked = candidates.find((t) => MR.isTypeSupported?.(t)) || '';
      const rec = picked ? new MR(stream, {mimeType: picked}) : new MR(stream);
      const chunks: BlobPart[] = [];
      rec.ondataavailable = (e: any) => e.data?.size && chunks.push(e.data);
      rec.onstop = async () => {
        stream.getTracks().forEach((t: any) => t.stop());
        setRecording(false);
        const mime = rec.mimeType || picked || 'audio/webm';
        const ext = /mp4/.test(mime) ? 'm4a' : /ogg/.test(mime) ? 'ogg' : 'webm';
        if (!chunks.length) return;
        setBusy(true);
        try {
          const r: any = await transcribeVoice(
            new Blob(chunks, {type: mime}),
            mime,
            `voice.${ext}`,
          );
          const clean = r?.text
            ? String(r.text)
                .replace(/(^|\n)\s*speaker[_\s]*\d+\s*[:：]\s*/gi, '$1')
                .trim()
            : '';
          if (clean) onText(clean);
          else setErr(t('common.transcribeEmpty'));
        } catch (e: any) {
          setErr(`${t('common.transcribeFailed')}：${friendlyError(e, t, 'voiceInput')}`);
        } finally {
          setBusy(false);
        }
      };
      recRef.current = rec;
      rec.start();
      setRecording(true);
    } catch {
      setErr(t('common.micUnavailable'));
      setRecording(false);
    }
  }, [recording, onText]);
  return {recording, busy, err, toggle};
}
