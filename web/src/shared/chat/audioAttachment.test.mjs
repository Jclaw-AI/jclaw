import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {audioAttachmentMimeType, isAudioAttachment} from './audioAttachment.ts';
const chatScreenSource = fs.readFileSync(
  new URL('../../features/chat/ChatScreen.tsx', import.meta.url),
  'utf8',
);
const endpointSource = fs.readFileSync(new URL('../api/endpoints.ts', import.meta.url), 'utf8');
test('recognizes the shared mobile and desktop voice formats without MIME metadata', () => {
  for (const extension of ['m4a', 'aac', 'mp3', 'wav', 'ogg', 'amr', 'caf', 'opus', 'flac']) {
    assert.equal(isAudioAttachment({name: `voice.${extension}`}), true, extension);
  }
});
test('recognizes kind, MIME, extension metadata and protected attachment URLs', () => {
  assert.equal(
    isAudioAttachment({
      name: 'voice-16s-1787550222572.m4a',
      mime_type: 'audio/mp4',
      extension: '.m4a',
      kind: 'audio',
    }),
    true,
  );
  assert.equal(isAudioAttachment({kind: 'audio', name: 'voice.bin'}), true);
  assert.equal(isAudioAttachment({mime_type: 'audio/webm', name: 'voice.bin'}), true);
  assert.equal(isAudioAttachment({extension: '.amr', name: 'voice.bin'}), true);
  assert.equal(isAudioAttachment({download_url: '/files/voice.caf?token=1'}), true);
  assert.equal(
    isAudioAttachment({kind: 'video', mimeType: 'video/mp4', name: 'voice-16s-1787550222572.mp4'}),
    true,
  );
  assert.equal(
    isAudioAttachment({kind: 'video', mimeType: 'video/webm', name: 'voice_8s_1787550222572.webm'}),
    true,
  );
  assert.equal(isAudioAttachment({name: 'clip.webm', mimeType: 'video/webm'}), false);
  assert.equal(isAudioAttachment({name: 'voice-note.mp4', mimeType: 'video/mp4'}), false);
});
test('uses the downloaded audio MIME first and infers legacy MIME from extension', () => {
  assert.equal(audioAttachmentMimeType({name: 'voice.amr'}, 'audio/amr-wb'), 'audio/amr-wb');
  assert.equal(
    audioAttachmentMimeType({name: 'voice.m4a'}, 'application/octet-stream'),
    'audio/mp4',
  );
  assert.equal(audioAttachmentMimeType({extension: 'opus'}), 'audio/opus');
  assert.equal(
    audioAttachmentMimeType({name: 'voice-16s-1787550222572.mp4'}, 'video/mp4'),
    'audio/mp4',
  );
});
test('message transcription uses authenticated download and the livekit ASR endpoint', () => {
  assert.match(chatScreenSource, /downloadChatAttachment\(/);
  assert.match(chatScreenSource, /voiceTranscribe\.mutateAsync/);
  assert.match(chatScreenSource, /chat\.voiceToText/);
  assert.match(endpointSource, /['"]\/api\/livekit\/transcribe['"]/);
  assert.doesNotMatch(endpointSource, /['"]\/api\/chat\/transcribe['"]/);
  assert.match(chatScreenSource, /replace\(\/\[\\u200B\\uFEFF\]\//);
  assert.match(chatScreenSource, /audioAttachments\.length === p\.attachments\?\.length/);
});
