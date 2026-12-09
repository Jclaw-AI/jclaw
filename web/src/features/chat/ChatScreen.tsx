import React, {
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {chatDraftStoreFor, switchChatDraft, type ChatDraftStore} from './chatDrafts';
import {
  ActivityIndicator,
  Image,
  Linking,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  useWindowDimensions,
  View,
} from 'react-native';
import {Modal} from 'react-native';
import {useMutation, useQueries, useQuery, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography, wechat} from '../../theme/tokens';
import {Lightbox, LightboxItem, isImageAttachment} from '../../components/Lightbox';
import {
  collectAttachmentGallery,
  openAttachmentGallery,
  type AttachmentGallerySession,
} from './attachmentGallery';
import {AttachmentList, type AttachmentListItem} from '../../components/AttachmentList';
import {useMemberName} from '../../data/names';
import {type Locale, useI18n, t as tt} from '../../i18n';
import {friendlyError} from '../../data/friendlyError';
import {DynamicText} from '../../shared/i18n/dynamicText';
import {AutoGrowInput} from '../../components/AutoGrowInput';
import {ChatMarkdown} from '../../components/ChatMarkdown';
import {CallSummaryBubble} from './CallSummaryBubble';
import {ChatSearchPanel} from './ChatSearchPanel';
import {resolveSearchFocus} from './searchFocus';
import {CallMemberPicker} from '../calls/CallMemberPicker';
import {isReadOnlyChatPeer, isActiveChatContact} from '../../data/chatChannelIdentity';
import {
  getCallDetail,
  getCallStatus,
  getChatMembers,
  markGroupAnnouncementRead,
  renameChannel,
  requestCallJoin,
  updateGroupAnnouncement,
} from '../../shared/api/endpoints';
import {
  chatAttachmentReadUrl,
  chatAttachmentThumbnailUrl,
  downloadChatAttachment,
  formatTransferBytes,
  formatTransferSpeed,
  resolveChatAttachmentPlayback,
  type ChatAttachmentPlaybackSource,
  type ChatAttachmentTransferPhase,
  type TransferProgress,
  uploadChatAttachmentWithProgress,
} from '../../shared/api/chatAttachmentTransfer';
import {
  dragHasFiles,
  filesFromClipboardEvent,
  filesFromDropEvent,
  filterRecentClipboardFiles,
} from './clipboardFiles';
import {isRecallWithinWindow} from '../../shared/chat/messagePolicy';
import {fitChatImageSize} from '../../shared/chat/imageSize';
import {audioAttachmentMimeType, isAudioAttachment} from '../../shared/chat/audioAttachment';
import {
  callRecordRecordingNoteKey,
  dedupeCallRecordPosts,
  deriveCallRecordStatus,
  hasCallAnswerEvidence,
  isSubSecondAnsweredCall,
  isUnansweredTerminalCall,
  isSummaryPipelineActive,
  isSummaryPipelineTerminal,
  mergeCallAnsweredUsernames,
} from './callRecordState';
import {buildForwardPeople} from './forwardTargets';
import {isSameUsername} from './groupManagement';
import {editImageFile} from '../../shared/imageEditor';
import {safeExternalUrl} from '../../shared/externalLink';
function openChatLink(raw: string) {
  const url = safeExternalUrl(raw);
  if (!url) return;
  if (typeof window !== 'undefined' && /\/workbench-next\//.test(url)) {
    window.location.href = url;
    return;
  }
  Linking.openURL(url).catch(() => {});
}
function pickRecorderMimeType(MR: any): string {
  const candidates = ['audio/webm;codecs=opus', 'audio/webm', 'audio/mp4', 'audio/ogg'];
  return candidates.find((t) => MR?.isTypeSupported?.(t)) || '';
}
function voiceExtensionFromMime(mime: string): string {
  if (/mp4/.test(mime)) return 'm4a';
  if (/ogg/.test(mime)) return 'ogg';
  return 'webm';
}
type DesktopShellShot = (opts: {hideWindow: boolean}) => Promise<{
  ok: boolean;
  dataUrl?: string | null;
  error?: string;
}>;
function desktopShellShot(): DesktopShellShot | undefined {
  if (typeof window === 'undefined') return undefined;
  const bridge = (
    window as unknown as {
      jclawDesktopCallState?: {
        captureRegionAnnotated?: DesktopShellShot;
      };
    }
  ).jclawDesktopCallState;
  return typeof bridge?.captureRegionAnnotated === 'function'
    ? bridge.captureRegionAnnotated.bind(bridge)
    : undefined;
}
const SHOT_HIDE_WINDOW_PREF = 'jclaw.chat.shotHideWindow';
function readShotHideWindowPref(): boolean {
  try {
    return globalThis.localStorage?.getItem(SHOT_HIDE_WINDOW_PREF) !== '0';
  } catch {
    return true;
  }
}
function writeShotHideWindowPref(on: boolean) {
  try {
    globalThis.localStorage?.setItem(SHOT_HIDE_WINDOW_PREF, on ? '1' : '0');
  } catch {}
}
const MESSAGE_MENU_WIDTH = 180;
const MESSAGE_MENU_HEIGHT = 340;
async function copyImageUrlToClipboardWeb(url: string): Promise<boolean> {
  const g: any = typeof globalThis !== 'undefined' ? globalThis : {};
  const clip: any = g.navigator?.clipboard;
  if (
    !url ||
    !clip?.write ||
    typeof g.ClipboardItem !== 'function' ||
    typeof g.fetch !== 'function'
  )
    return false;
  try {
    const blob: any = await (await g.fetch(url, {credentials: 'include'})).blob();
    let png = blob;
    if (blob.type !== 'image/png') {
      if (typeof g.createImageBitmap !== 'function' || typeof g.document === 'undefined')
        return false;
      const bitmap = await g.createImageBitmap(blob);
      const canvas = g.document.createElement('canvas');
      canvas.width = bitmap.width;
      canvas.height = bitmap.height;
      canvas.getContext('2d')?.drawImage(bitmap, 0, 0);
      png = await new Promise((resolve) => canvas.toBlob(resolve, 'image/png'));
      if (!png) return false;
    }
    await clip.write([new g.ClipboardItem({'image/png': png})]);
    return true;
  } catch {
    return false;
  }
}
const MESSAGE_MENU_EDGE_GAP = 8;
const MESSAGE_MENU_POINTER_GAP = 4;
function messageMenuPosition(
  point: {
    x: number;
    y: number;
  },
  size: {
    width: number;
    height: number;
  } | null,
  viewport: {
    width: number;
    height: number;
  },
) {
  const width = size?.width || MESSAGE_MENU_WIDTH;
  const height = size?.height || MESSAGE_MENU_HEIGHT;
  const clamp = (v: number, min: number, max: number) =>
    max < min ? min : Math.min(Math.max(v, min), max);
  const opensUp =
    point.y + height + MESSAGE_MENU_POINTER_GAP + MESSAGE_MENU_EDGE_GAP > viewport.height;
  return {
    left: clamp(point.x, MESSAGE_MENU_EDGE_GAP, viewport.width - width - MESSAGE_MENU_EDGE_GAP),
    top: clamp(
      opensUp ? point.y - height - MESSAGE_MENU_POINTER_GAP : point.y + MESSAGE_MENU_POINTER_GAP,
      MESSAGE_MENU_EDGE_GAP,
      viewport.height - height - MESSAGE_MENU_EDGE_GAP,
    ),
  };
}
const VOICE_MESSAGE_MAX_MS = 60 * 1000;
const CONTACT_GROUPS_PREVIEW = 5;
const VOICE_MESSAGE_MIN_MS = 800;
type VoiceStopAction = 'send' | 'text' | 'cancel';
type VoiceProcessingMode = Exclude<VoiceStopAction, 'cancel'>;
const TRANSLATION_TARGETS: {
  locale: Locale;
  labelKey: string;
}[] = [
  {locale: 'zh-CN', labelKey: 'chat.translateToChinese'},
  {locale: 'ja-JP', labelKey: 'chat.translateToJapanese'},
  {locale: 'en-US', labelKey: 'chat.translateToEnglish'},
];
function cleanVoiceTranscript(text: unknown): string {
  return String(text || '')
    .replace(/(^|\n)\s*speaker[_\s]*\d+\s*[:：]\s*/gi, '$1')
    .trim();
}
function voiceFileName(mime: string, durationMs: number): string {
  const durationSeconds = Math.min(60, Math.max(1, Math.ceil(durationMs / 1000)));
  return `voice-${durationSeconds}s-${Date.now()}.${voiceExtensionFromMime(mime)}`;
}
function voiceDurationLabel(a: ChatAttachment): string {
  const m = /voice-(\d+)s/i.exec(`${a.name || ''} ${a.url || ''} ${a.downloadUrl || ''}`);
  return m ? `${m[1]}"` : '';
}
import {Avatar} from '../../components/Avatar';
import {Icon} from '../../components/Icon';
import {JumpToLatestButton} from './JumpToLatestButton';
import {useJumpToLatest} from './useJumpToLatest';
import {useAuth} from '../auth/AuthProvider';
import {
  ChatAttachment,
  ChatChannelUI,
  ChatCallRecord,
  ChatPresence,
  ChatPostUI,
  ChatTaskCard,
  adaptCallSummary,
  createClientMessageId,
  fetchAndMergeChatAround,
  Member,
  taskCardPhaseLabel,
  useAddGroupMembers,
  useChat,
  useChatMembers,
  useChatMessages,
  useChatSend,
  useChatTaskAction,
  useCreateGroup,
  useDisbandGroup,
  useForwardChat,
  useMarkRead,
  useOpenDm,
  useRecallChat,
  useRemoveGroupMembers,
  useTranslate,
  useTranscribe,
  useUploadAttachment,
} from '../../data/chat';
import {setActiveAppChatChannel} from '../../shared/appRealtimeBus';
import {
  beginChannelRead,
  resolveChannelReadTarget,
  settleChannelRead,
  shouldStartChannelRead,
  type ChannelReadReconcileState,
} from '../../data/channelRead';
import {JCLAW_LOGO} from '../../assets/jclawLogo';
type ChatDialog = {
  title: string;
  message: string;
  confirmLabel?: string;
  destructive?: boolean;
  onConfirm?: () => void;
};
const COMPOSER_EMOJIS = [
  '😀',
  '😄',
  '😅',
  '🤣',
  '😊',
  '🙂',
  '😉',
  '😍',
  '🤔',
  '😐',
  '😴',
  '😭',
  '😱',
  '😤',
  '🥰',
  '😎',
  '👍',
  '👌',
  '🙏',
  '👏',
  '💪',
  '🎉',
  '🔥',
  '✨',
  '❤️',
  '💯',
  '✅',
  '❌',
  '⚠️',
  '📌',
  '🕐',
  '🍺',
];
type MentionTrigger = {
  start: number;
  end: number;
  query: string;
};
function mentionTriggerAt(text: string, cursor: number): MentionTrigger | null {
  const safeCursor = Math.max(0, Math.min(text.length, cursor));
  const match = text.slice(0, safeCursor).match(/(?:^|[\s([{，。！？、：；])@([^@\s]*)$/);
  if (!match) return null;
  const query = match[1] || '';
  return {start: safeCursor - query.length - 1, end: safeCursor, query};
}
type ComposerHandle = {
  getText: () => string;
  setText: (value: string, cursor?: number) => void;
  append: (chunk: string) => void;
  clear: () => void;
};
const ChatComposerInput = React.forwardRef<
  ComposerHandle,
  {
    placeholder: string;
    mentionEnabled: boolean;
    draftKey: string | undefined;
    drafts: ChatDraftStore;
    onEmptyChange: (empty: boolean) => void;
    onMentionTrigger: (trigger: MentionTrigger | null) => void;
    onSubmit: () => void;
  }
>(function ChatComposerInput(
  {placeholder, mentionEnabled, draftKey, drafts, onEmptyChange, onMentionTrigger, onSubmit},
  ref,
) {
  const [initialDraft] = useState(() => drafts.get(draftKey));
  const [text, setText] = useState(initialDraft);
  const [focused, setFocused] = useState(false);
  const [forcedSelection, setForcedSelection] = useState<{
    start: number;
    end: number;
  } | null>(null);
  const textRef = useRef(initialDraft);
  const cursorRef = useRef(initialDraft.length);
  const draftKeyRef = useRef(draftKey);
  const draftsRef = useRef(drafts);
  const emptyRef = useRef(true);
  const trigRef = useRef<MentionTrigger | null>(null);
  const publish = useCallback(
    (value: string, cursor: number) => {
      textRef.current = value;
      cursorRef.current = cursor;
      const empty = !value.trim();
      if (empty !== emptyRef.current) {
        emptyRef.current = empty;
        onEmptyChange(empty);
      }
      const trig = mentionEnabled ? mentionTriggerAt(value, cursor) : null;
      const prev = trigRef.current;
      if (
        !!trig !== !!prev ||
        (trig &&
          prev &&
          (trig.start !== prev.start || trig.end !== prev.end || trig.query !== prev.query))
      ) {
        trigRef.current = trig;
        onMentionTrigger(trig);
      }
    },
    [mentionEnabled, onEmptyChange, onMentionTrigger],
  );
  useImperativeHandle(
    ref,
    () => ({
      getText: () => textRef.current,
      setText: (value: string, cursor?: number) => {
        const at = cursor ?? value.length;
        setText(value);
        setForcedSelection({start: at, end: at});
        publish(value, at);
      },
      append: (chunk: string) => {
        const value = textRef.current + chunk;
        setText(value);
        publish(value, value.length);
      },
      clear: () => {
        setText('');
        publish('', 0);
        draftsRef.current.clear(draftKeyRef.current);
      },
    }),
    [publish],
  );
  useLayoutEffect(() => {
    const store = drafts;
    const prevKey = draftKeyRef.current;
    if (prevKey === draftKey && draftsRef.current === store) return;
    const next =
      draftsRef.current === store
        ? switchChatDraft(store, prevKey, draftKey, textRef.current)
        : store.get(draftKey);
    draftKeyRef.current = draftKey;
    draftsRef.current = store;
    setText(next);
    setForcedSelection(next ? {start: next.length, end: next.length} : null);
    publish(next, next.length);
  }, [draftKey, drafts, publish]);
  useEffect(
    () => () => {
      draftsRef.current.save(draftKeyRef.current, textRef.current);
    },
    [],
  );
  useEffect(() => {
    publish(textRef.current, cursorRef.current);
  }, [publish]);
  return (
    <AutoGrowInput
      style={[styles.input, focused ? styles.inputFocused : null]}
      nativeID="chat-composer"
      minHeight={72}
      maxHeight={132}
      placeholder={placeholder}
      placeholderTextColor={colors.muted}
      selectionColor="rgba(21, 148, 71, 0.28)"
      value={text}
      onChangeText={(value) => {
        const estimated = cursorRef.current + (value.length - textRef.current.length);
        setText(value);
        publish(value, Math.max(0, estimated));
      }}
      selection={forcedSelection ?? undefined}
      onSelectionChange={(event) => {
        cursorRef.current = event.nativeEvent.selection.start;
        if (forcedSelection) setForcedSelection(null);
        publish(textRef.current, cursorRef.current);
      }}
      onFocus={() => setFocused(true)}
      onBlur={() => setFocused(false)}
      onEnterSubmit={onSubmit}
    />
  );
});
const DEMO_CH: ChatChannelUI[] = [
  {
    id: 'c2',
    name: 'プロダクト開発', // i18n-ignore
    type: 'O',
    preview: '高橋：明日のレビューは 10 時に変更です', // i18n-ignore
    time: 2,
    unread: 5,
    mention: 0,
    isBot: false,
    pinned: false,
  },
  {
    id: 'c1',
    name: '佐藤 一郎', // i18n-ignore
    type: 'D',
    preview: 'API の結合テスト、こちらは完了しました', // i18n-ignore
    time: 5,
    unread: 2,
    mention: 1,
    isBot: false,
    pinned: false,
  },
  {
    id: 'c3',
    name: '鈴木 花子', // i18n-ignore
    type: 'D',
    preview: '了解です。資料を送りました', // i18n-ignore
    time: 4,
    unread: 0,
    mention: 0,
    isBot: false,
    pinned: false,
  },
];
const DEMO_POSTS: Record<string, ChatPostUI[]> = {
  c2: [
    {
      id: 'summary-demo',
      who: 'JClaw',
      me: false,
      text: '',
      at: Date.now(),
      callSummary: {
        callSessionId: 'demo-call',
        schemaVersion: 1,
        summaryVersion: 1,
        overview: '今週のリリース範囲を確認し、API 結合テストと受け入れの段取りを決めました。リスクはモバイルの回帰テスト期間に集中しています。', // i18n-ignore
        sections: [
          {
            type: 'topic',
            items: [{id: 'demo-topic', content: 'Web・バックエンド・モバイルの結合テスト順を確認'}], // i18n-ignore
          },
          {
            type: 'decision',
            items: [
              {
                id: 'demo-decision',
                content: '先に API 仕様を確定し、その後クロスプラットフォームで受け入れ', // i18n-ignore
                task: {
                  id: 'task-demo-linked',
                  destination: 'assigned',
                  assignee: 'liming',
                  planDate: '2026-07-15',
                  status: 'open',
                },
              },
            ],
          },
          {
            type: 'todo',
            items: [
              {
                id: 'demo-todo',
                content: 'API のフィールド説明をまとめて開発へ共有', // i18n-ignore
                evidence: 'フィールド名とデフォルト値を確認。', // i18n-ignore
                mentionedOwner: '佐藤 一郎', // i18n-ignore
                mentionedDate: '2026-07-15',
              },
            ],
          },
          {
            type: 'next_action',
            items: [{id: 'demo-next', content: '水曜午後にデスクトップ狭幅レイアウトの回帰テスト'}], // i18n-ignore
          },
        ],
      },
    },
  ],
  c1: [
    {id: 'm1', who: '佐藤 一郎', me: false, text: 'API の結合テスト、こちらは完了しました', at: 1}, // i18n-ignore
    {id: 'm2', who: '', me: true, text: 'ありがとうございます。データを照合します', at: 2}, // i18n-ignore
    {id: 'm3', who: '佐藤 一郎', me: false, text: '@suzuki 今日のデータは合いましたか', at: 3}, // i18n-ignore
  ],
};
function groupContactsByDept(members: Member[]): {
  dept: string;
  members: Member[];
}[] {
  const map: Record<string, Member[]> = {};
  const order: string[] = [];
  for (const m of members) {
    const d = (m.department || '').trim();
    if (!map[d]) {
      map[d] = [];
      order.push(d);
    }
    map[d].push(m);
  }
  order.sort((a, b) => (a === '' ? 1 : b === '' ? -1 : 0));
  return order.map((d) => ({dept: d, members: map[d]}));
}
type ConversationSummary = {
  senderUsername: string;
  senderName: string;
  message: string;
  attachmentName?: string;
  createAt: number;
};
function conversationSummary(data: unknown, channelId: string): ConversationSummary | null {
  const posts = Array.isArray((data as any)?.posts) ? (data as any).posts : [];
  const latest = [...posts]
    .filter((post: any) => {
      const postChannel = String(post?.channel_id || channelId);
      const type = String(post?.type || '').toLowerCase();
      const hasContent =
        !!String(post?.message || '')
          .replace(/[\u200B-\u200D\u2060\uFEFF]/g, '')
          .trim() ||
        (Array.isArray(post?.attachments) && post.attachments.length > 0) ||
        (Array.isArray(post?.file_ids) && post.file_ids.length > 0);
      return (
        postChannel === channelId &&
        !Number(post?.delete_at || 0) &&
        !type.startsWith('system_') &&
        hasContent
      );
    })
    .sort((a: any, b: any) => Number(b?.create_at || 0) - Number(a?.create_at || 0))[0];
  if (!latest) return null;
  const attachment = Array.isArray(latest.attachments) ? latest.attachments[0] : null;
  return {
    senderUsername: String(latest.username || latest.user_id || ''),
    senderName: String(latest.display_name || latest.username || ''),
    message: String(latest.message || '')
      .replace(/[\u200B-\u200D\u2060\uFEFF]/g, '')
      .replace(/\s+/g, ' ')
      .trim(),
    attachmentName: attachment?.name ? String(attachment.name) : undefined,
    createAt: Number(latest.create_at || 0),
  };
}
function presenceColor(presence?: ChatPresence): string {
  return presence === 'online' ? '#22a559' : presence === 'away' ? '#f2a93b' : '#aeb4bc';
}
function PresenceAvatar({
  name,
  username,
  presence,
  size,
}: {
  name: string;
  username?: string;
  presence?: ChatPresence;
  size: number;
}) {
  const dot = Math.max(10, Math.round(size * 0.27));
  return (
    <View style={{width: size, height: size}}>
      <Avatar name={name} username={username} size={size} />
      <View
        style={[
          styles.presenceDot,
          {
            width: dot,
            height: dot,
            borderRadius: dot / 2,
            backgroundColor: presenceColor(presence),
          },
        ]}
      />
    </View>
  );
}
function PresenceLabel({presence}: {presence?: ChatPresence}) {
  const {t} = useI18n();
  return (
    <Text style={[styles.presenceText, presence === 'online' && styles.presenceTextOnline]}>
      {presence === 'online'
        ? t('chat.online')
        : presence === 'away'
          ? t('chat.away')
          : t('chat.offline')}
    </Text>
  );
}
function pickFiles(): Promise<File[]> {
  return new Promise((resolve) => {
    if (Platform.OS !== 'web' || typeof document === 'undefined') return resolve([]);
    const input = document.createElement('input');
    input.type = 'file';
    input.accept = 'image/*,video/*,*/*';
    input.multiple = true;
    input.onchange = () => resolve(Array.from(input.files || []));
    input.click();
  });
}
function selectRegionAndCrop(srcCanvas: HTMLCanvasElement): Promise<Blob | null> {
  if (typeof document === 'undefined') return Promise.resolve(null);
  return new Promise((resolve) => {
    const overlay = document.createElement('div');
    Object.assign(overlay.style, {
      position: 'fixed',
      inset: '0',
      zIndex: '99999',
      cursor: 'crosshair',
      background: 'rgba(0,0,0,0.4)',
      userSelect: 'none',
    } as any);
    const img = document.createElement('img');
    img.src = srcCanvas.toDataURL('image/png');
    Object.assign(img.style, {
      position: 'absolute',
      inset: '0',
      width: '100%',
      height: '100%',
      objectFit: 'contain',
      pointerEvents: 'none',
    } as any);
    overlay.appendChild(img);
    const sel = document.createElement('div');
    Object.assign(sel.style, {
      position: 'absolute',
      border: '2px solid #ff3b30',
      background: 'rgba(255,59,48,0.12)',
      display: 'none',
      pointerEvents: 'none',
    } as any);
    overlay.appendChild(sel);
    const hint = document.createElement('div');
    hint.textContent = tt('chat.screenshotHint');
    Object.assign(hint.style, {
      position: 'absolute',
      top: '16px',
      left: '50%',
      transform: 'translateX(-50%)',
      color: '#fff',
      background: 'rgba(0,0,0,0.65)',
      padding: '6px 14px',
      borderRadius: '8px',
      fontSize: '13px',
      pointerEvents: 'none',
    } as any);
    overlay.appendChild(hint);
    document.body.appendChild(overlay);
    let sx = 0,
      sy = 0,
      dragging = false;
    const cleanup = () => {
      try {
        document.body.removeChild(overlay);
      } catch {}
      window.removeEventListener('keydown', onKey);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        cleanup();
        resolve(null);
      }
    };
    window.addEventListener('keydown', onKey);
    overlay.addEventListener('mousedown', (e) => {
      dragging = true;
      sx = e.clientX;
      sy = e.clientY;
      sel.style.display = 'block';
      sel.style.left = sx + 'px';
      sel.style.top = sy + 'px';
      sel.style.width = '0px';
      sel.style.height = '0px';
    });
    overlay.addEventListener('mousemove', (e) => {
      if (!dragging) return;
      const x = Math.min(e.clientX, sx),
        y = Math.min(e.clientY, sy);
      sel.style.left = x + 'px';
      sel.style.top = y + 'px';
      sel.style.width = Math.abs(e.clientX - sx) + 'px';
      sel.style.height = Math.abs(e.clientY - sy) + 'px';
    });
    overlay.addEventListener('mouseup', (e) => {
      if (!dragging) return;
      dragging = false;
      const x = Math.min(e.clientX, sx),
        y = Math.min(e.clientY, sy),
        w = Math.abs(e.clientX - sx),
        h = Math.abs(e.clientY - sy);
      cleanup();
      if (w < 5 || h < 5) {
        resolve(null);
        return;
      }
      const vw = window.innerWidth,
        vh = window.innerHeight,
        iw = srcCanvas.width,
        ih = srcCanvas.height;
      const scale = Math.min(vw / iw, vh / ih);
      const offX = (vw - iw * scale) / 2,
        offY = (vh - ih * scale) / 2;
      const cx = Math.max(0, (x - offX) / scale),
        cy = Math.max(0, (y - offY) / scale);
      const cw = Math.min(iw - cx, w / scale),
        ch = Math.min(ih - cy, h / scale);
      const out = document.createElement('canvas');
      out.width = Math.max(1, Math.round(cw));
      out.height = Math.max(1, Math.round(ch));
      out.getContext('2d')!.drawImage(srcCanvas, cx, cy, cw, ch, 0, 0, cw, ch);
      out.toBlob((b) => resolve(b), 'image/png');
    });
  });
}
type PendingFile = AttachmentListItem & {
  fileId: string;
  channelId: string;
  sizeBytes?: number;
};
type PendingUpload = AttachmentListItem & {
  channelId: string;
};
let pendingUploadSequence = 0;
function pendingFileToChatAttachment(file: PendingFile): ChatAttachment {
  const mime = String(file.mime || file.mime_type || '').toLowerCase();
  const name = String(file.name || 'file');
  const kind: ChatAttachment['kind'] = mime.startsWith('image/')
    ? 'image'
    : mime.startsWith('video/')
      ? 'video'
      : mime.startsWith('audio/')
        ? 'audio'
        : 'file';
  return {
    fileId: file.fileId,
    name,
    kind,
    url: file.url || chatAttachmentReadUrl(file.fileId),
    downloadUrl: file.url || chatAttachmentReadUrl(file.fileId),
    mimeType: mime || undefined,
    sizeBytes: Number(file.sizeBytes) > 0 ? Number(file.sizeBytes) : undefined,
  };
}
function consumePasteFileEvent(e: any) {
  e?.preventDefault?.();
  e?.stopPropagation?.();
  e?.stopImmediatePropagation?.();
  e?.nativeEvent?.preventDefault?.();
  e?.nativeEvent?.stopPropagation?.();
  e?.nativeEvent?.stopImmediatePropagation?.();
}
export function ChatScreen({
  initialDm,
  onConsumeInitialDm,
  initialChannel,
  onConsumeInitialChannel,
  onOpenTask,
  onOpenTaskSettle,
  canDispatch,
  dispatchCandidates,
  onCall,
  onCallChannel,
  onJoinCall,
}: {
  initialDm?: string;
  onConsumeInitialDm?: () => void;
  initialChannel?: string;
  onConsumeInitialChannel?: () => void;
  onOpenTask?: (taskId: string) => void;
  onOpenTaskSettle?: (taskId: string) => void;
  canDispatch?: boolean;
  dispatchCandidates?: {
    id: string;
    name: string;
  }[];
  onCall?: (m: {username: string; display_name?: string}) => void;
  onCallChannel?: (channelId: string, peerUsername?: string, peerUsernames?: string[]) => void;
  onJoinCall?: (record: ChatCallRecord, room: string) => void;
} = {}) {
  const {demo, user} = useAuth();
  const {t, locale} = useI18n();
  const me = user?.username || '';
  const chat = useChat(!demo, me);
  const nameOf = useMemberName();
  const [active, setActive] = useState<string | undefined>();
  const [optimisticGroupNames, setOptimisticGroupNames] = useState<Record<string, string>>({});
  const [renaming, setRenaming] = useState<{
    id: string;
    draft: string;
  } | null>(null);
  const [chatDialog, setChatDialog] = useState<ChatDialog | null>(null);
  const qc = useQueryClient();
  const gname = useCallback(
    (c: ChatChannelUI) => optimisticGroupNames[c.id] || c.name,
    [optimisticGroupNames],
  );
  const commitRename = () => {
    if (!renaming) return;
    const id = renaming.id;
    const name = renaming.draft.trim();
    if (!name) return;
    setOptimisticGroupNames((prev) => ({...prev, [id]: name}));
    setRenaming(null);
    renameChannel(id, name)
      .then(async (res) => {
        if (res?.error) throw new Error(res.error);
        const canonicalName = String(res?.display_name || name).trim();
        qc.setQueryData(['chat-channels'], (old: any) => {
          if (!old?.channels) return old;
          return {
            ...old,
            channels: old.channels.map((channel: any) =>
              String(channel?.id || channel?.channel_id || '') === id
                ? {...channel, display_name: canonicalName}
                : channel,
            ),
          };
        });
        setOptimisticGroupNames((prev) => {
          const next = {...prev};
          delete next[id];
          return next;
        });
        await qc.invalidateQueries({queryKey: ['chat-channels']});
      })
      .catch((e: any) => {
        setOptimisticGroupNames((prev) => {
          const next = {...prev};
          delete next[id];
          return next;
        });
        setChatDialog({
          title: t('chat.renameGroup'),
          message: String(e?.message || e) || t('chat.renameFailed'),
        });
      });
  };
  const composerRef = useRef<ComposerHandle | null>(null);
  const chatDrafts = chatDraftStoreFor(me);
  const [draftEmpty, setDraftEmpty] = useState(true);
  const [mentionTrigger, setMentionTrigger] = useState<MentionTrigger | null>(null);
  const [emojiOpen, setEmojiOpen] = useState(false);
  const [shotOpen, setShotOpen] = useState(false);
  const [shotCountdown, setShotCountdown] = useState(0);
  const [shotHideWindow, setShotHideWindow] = useState(() => readShotHideWindowPref());
  const [pending, setPending] = useState<PendingFile[]>([]);
  const [pendingUploads, setPendingUploads] = useState<PendingUpload[]>([]);
  const uploadControllersRef = useRef(new Map<string, AbortController>());
  const uploadFilesRef = useRef(new Map<string, File>());
  const [uploadError, setUploadError] = useState('');
  const [gallery, setGallery] = useState<AttachmentGallerySession | null>(null);
  const [translations, setTranslations] = useState<Record<string, string>>({});
  const [transState, setTransState] = useState<Record<string, 'loading' | 'error'>>({});
  const [recording, setRecording] = useState(false);
  const [voiceProcessing, setVoiceProcessing] = useState<VoiceProcessingMode | null>(null);
  const voiceSending = voiceProcessing === 'send';
  const voiceTranscribing = voiceProcessing === 'text';
  const voiceBusy = voiceProcessing !== null;
  const [groupMode, setGroupMode] = useState(false);
  const [groupPick, setGroupPick] = useState<Set<string>>(new Set());
  const [listView, setListView] = useState<'chats' | 'contacts'>('chats');
  const [historicalOpen, setHistoricalOpen] = useState(false);
  const [contactGroupsExpanded, setContactGroupsExpanded] = useState(false);
  const [contactSearch, setContactSearch] = useState('');
  const [groupMembersOpen, setGroupMembersOpen] = useState(false);
  const [announcementDetailOpen, setAnnouncementDetailOpen] = useState(false);
  const [callMembersOpen, setCallMembersOpen] = useState(false);
  const [memberPick, setMemberPick] = useState<Set<string>>(new Set());
  const recorderRef = useRef<any>(null);
  const recorderStreamRef = useRef<any>(null);
  const recorderAutoStopRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const recorderStartPendingRef = useRef(false);
  const recorderStopActionRef = useRef<VoiceStopAction>('send');
  const consumedDm = useRef<string | undefined>(undefined);
  const msgScrollRef = useRef<ScrollView>(null);
  const messageContentHeightRef = useRef(0);
  const messageScrollOffsetRef = useRef(0);
  const messageViewportHeightRef = useRef(0);
  const historyLoadChannelRef = useRef('');
  const historyAnchorRef = useRef<{
    channel: string;
    height: number;
    offset: number;
  } | null>(null);
  const requestOlderRef = useRef<() => void>(() => undefined);
  const messageOffsetsRef = useRef<Record<string, number>>({});
  const initialScrollPendingRef = useRef(true);
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchInitialScope, setSearchInitialScope] = useState<'all' | 'channel'>('all');
  const [searchTarget, setSearchTarget] = useState<{
    channelId: string;
    postId: string;
  } | null>(null);
  const scrollThreadToEnd = useCallback(() => {
    const ref: any = msgScrollRef.current;
    ref?.scrollToEnd?.({animated: false});
    if (Platform.OS !== 'web') return;
    const node =
      ref?.getScrollableNode?.() ||
      ref?._scrollRef?.getScrollableNode?.() ||
      ref?._scrollRef ||
      ref;
    if (node && typeof node.scrollHeight === 'number') {
      node.scrollTop = node.scrollHeight;
    }
  }, []);
  const atBottomRef = useRef(true);
  const jumpMetricsRef = useRef<
    (metrics: {offset: number; contentHeight: number; viewportHeight: number}) => void
  >(() => undefined);
  const onMsgsScroll = useCallback((e: any) => {
    const ne = e?.nativeEvent;
    if (!ne?.contentSize) return;
    const offset = Math.max(0, Number(ne.contentOffset?.y) || 0);
    const contentHeight = Math.max(0, Number(ne.contentSize?.height) || 0);
    const viewportHeight = Math.max(0, Number(ne.layoutMeasurement?.height) || 0);
    messageScrollOffsetRef.current = offset;
    messageContentHeightRef.current = contentHeight;
    messageViewportHeightRef.current = viewportHeight;
    const gap = contentHeight - offset - viewportHeight;
    if (initialScrollPendingRef.current) {
      atBottomRef.current = true;
      return;
    }
    atBottomRef.current = gap < 80;
    jumpMetricsRef.current({offset, contentHeight, viewportHeight});
    if (offset < 48 && gap >= 80) requestOlderRef.current();
  }, []);
  const onMsgsScrollBeginDrag = useCallback(() => {
    initialScrollPendingRef.current = false;
  }, []);
  const onMsgsLayout = useCallback((e: any) => {
    messageViewportHeightRef.current = Math.max(0, Number(e?.nativeEvent?.layout?.height) || 0);
  }, []);
  const scrollThreadToEndIfAtBottom = useCallback(() => {
    if (initialScrollPendingRef.current || atBottomRef.current) scrollThreadToEnd();
  }, [scrollThreadToEnd]);
  const send = useChatSend();
  const openDm = useOpenDm();
  const markRead = useMarkRead();
  const taskAction = useChatTaskAction();
  const translate = useTranslate();
  const voiceUpload = useUploadAttachment();
  const voiceTranscribe = useTranscribe();
  const createGroup = useCreateGroup();
  const addGroupMembers = useAddGroupMembers();
  const updateAnnouncement = useMutation({
    mutationFn: ({channelId, announcement}: {channelId: string; announcement: string}) =>
      updateGroupAnnouncement(channelId, announcement),
    onSuccess: async (_data, variables) => {
      await qc.invalidateQueries({queryKey: ['chat-members', variables.channelId]});
      toast(t('chat.groupAnnouncementSaved'));
    },
    onError: (error: any) => toast(error?.message || t('chat.groupAnnouncementFailed')),
  });
  const markAnnouncementRead = useMutation({
    mutationFn: (channelId: string) => markGroupAnnouncementRead(channelId),
    onSuccess: (_data, channelId) => qc.invalidateQueries({queryKey: ['chat-members', channelId]}),
  });
  const removeGroupMembers = useRemoveGroupMembers();
  const disbandGroup = useDisbandGroup();
  const recall = useRecallChat();
  const forward = useForwardChat();
  const [forwardPost, setForwardPost] = useState<ChatPostUI | null>(null);
  const [recallPost, setRecallPost] = useState<ChatPostUI | null>(null);
  const [replyTarget, setReplyTarget] = useState<ChatPostUI | null>(null);
  const [flash, setFlash] = useState('');
  const toast = useCallback((m: string) => {
    setFlash(m);
    setTimeout(() => setFlash((f) => (f === m ? '' : f)), 2200);
  }, []);
  const doRecall = (p: ChatPostUI) => {
    if (!cur) return;
    recall.mutate(
      {postId: p.id, channelId: cur},
      {
        onSuccess: (res: any) => {
          setRecallPost(null);
          toast(res?.error ? String(res.error) : t('chat.recallSuccess'));
        },
        onError: () => {
          setRecallPost(null);
          toast(t('chat.recallFailed'));
        },
      },
    );
  };
  const doForward = (
    target: {
      channelId?: string;
      username?: string;
    },
    comment?: string,
  ) => {
    if (!forwardPost) return;
    forward.mutate(
      {sourcePostId: forwardPost.id, target, comment},
      {
        onSuccess: (res: any) => {
          if (res?.error) {
            toast(String(res.error));
          } else {
            setForwardPost(null);
            toast(t('chat.forwardSuccess'));
          }
        },
        onError: () => toast(t('chat.forwardFailed')),
      },
    );
  };
  const groups = demo ? DEMO_CH.filter((c) => c.type !== 'D') : chat.groups;
  const dms = demo ? DEMO_CH.filter((c) => c.type === 'D') : chat.dms;
  const historicalDms = useMemo(() => (demo ? [] : chat.historicalDms), [chat.historicalDms, demo]);
  const allChans = useMemo(
    () => [...groups, ...chat.broadcasts, ...dms, ...historicalDms],
    [groups, chat.broadcasts, dms, historicalDms],
  );
  const searchableChannels = allChans;
  const summaryQueries = useQueries({
    queries: allChans.map((channel) => ({
      queryKey: ['chat-msgs', channel.id],
      enabled: false,
      staleTime: Infinity,
    })),
  });
  const cachedSummaries = useMemo(
    () =>
      new Map(
        allChans.map((channel, index) => [
          channel.id,
          conversationSummary(summaryQueries[index]?.data, channel.id),
        ]),
      ),
    [allChans, summaryQueries],
  );
  const conversationChannels = useMemo(
    () => [...groups, ...chat.broadcasts, ...dms],
    [groups, chat.broadcasts, dms],
  );
  const sortedConversationChannels = useMemo(
    () =>
      [...conversationChannels]
        .map((channel) => (channel.type === 'D' ? channel : {...channel, name: gname(channel)}))
        .sort(
          (a, b) =>
            (cachedSummaries.get(b.id)?.createAt || b.time || 0) -
            (cachedSummaries.get(a.id)?.createAt || a.time || 0),
        ),
    [cachedSummaries, conversationChannels, gname],
  );
  const sortedHistoricalDms = useMemo(
    () =>
      [...historicalDms].sort(
        (a, b) =>
          (cachedSummaries.get(b.id)?.createAt || b.time || 0) -
          (cachedSummaries.get(a.id)?.createAt || a.time || 0),
      ),
    [cachedSummaries, historicalDms],
  );
  const normalizedContactSearch = contactSearch.trim().toLocaleLowerCase();
  const visibleContacts = useMemo(
    () =>
      chat.contacts.filter(
        (member) =>
          !normalizedContactSearch ||
          [
            member.display_name,
            member.username,
            member.department,
            member.role_label,
            member.position,
          ].some((value) =>
            String(value || '')
              .toLocaleLowerCase()
              .includes(normalizedContactSearch),
          ),
      ),
    [chat.contacts, normalizedContactSearch],
  );
  const visibleContactGroups = useMemo(
    () =>
      groups
        .map((channel) => ({...channel, name: gname(channel)}))
        .filter(
          (channel) =>
            !normalizedContactSearch ||
            String(channel.name || '')
              .toLocaleLowerCase()
              .includes(normalizedContactSearch),
        ),
    [groups, gname, normalizedContactSearch],
  );
  const groupAvatarChannels = useMemo(
    () => [...groups, ...chat.broadcasts],
    [chat.broadcasts, groups],
  );
  const groupAvatarQueries = useQueries({
    queries: groupAvatarChannels.map((channel) => ({
      queryKey: ['chat-members', channel.id],
      queryFn: () => getChatMembers(channel.id),
      enabled: !demo && !channel.isBot,
      staleTime: 60000,
      retry: 1,
    })),
  });
  const groupAvatarMembers = useMemo(
    () =>
      new Map(
        groupAvatarChannels.map((channel, index) => [
          channel.id,
          (Array.isArray((groupAvatarQueries[index]?.data as any)?.members)
            ? (groupAvatarQueries[index]?.data as any).members
            : []) as Member[],
        ]),
      ),
    [groupAvatarChannels, groupAvatarQueries],
  );
  const cur = active || allChans[0]?.id;
  const curCh = allChans.find((c) => c.id === cur);
  const crossCompany = curCh?.peerStatus === 'cross_company';
  useEffect(() => {
    setActiveAppChatChannel(cur);
    return () => setActiveAppChatChannel();
  }, [cur]);
  const curRef = useRef(cur);
  curRef.current = cur;
  const pendingForCurrent = pending.filter((item) => item.channelId === cur);
  const uploadsForCurrent = pendingUploads.filter((item) => item.channelId === cur);
  const pendingDisplay: AttachmentListItem[] = [...pendingForCurrent, ...uploadsForCurrent];
  const liveMsgs = useChatMessages(
    demo ? undefined : cur,
    chat.membersByMm,
    !demo,
    user?.uid || '',
    chat.membersByUser,
    me,
  );
  const groupMembersQ = useChatMembers(
    demo ? undefined : cur,
    !demo && !!curCh && curCh.type !== 'D' && !curCh.isBot,
  );
  const announcement = String((groupMembersQ.data as any)?.announcement || '').trim();
  const announcementIsRead = Boolean((groupMembersQ.data as any)?.announcement_is_read);
  const groupOwnerUsername = String((groupMembersQ.data as any)?.owner_username || '');
  const groupIsOwner =
    Boolean((groupMembersQ.data as any)?.is_owner) ||
    (!!me && isSameUsername(groupOwnerUsername, me));
  const announcementIsOwner = groupIsOwner;
  const openAnnouncement = useCallback(() => {
    if (!curCh || !announcement) return;
    if (!announcementIsRead && !markAnnouncementRead.isPending)
      markAnnouncementRead.mutate(curCh.id);
    setAnnouncementDetailOpen(true);
  }, [announcement, announcementIsRead, curCh, markAnnouncementRead]);
  const posts = demo ? DEMO_POSTS[cur || ''] || [] : liveMsgs.posts;
  const mainPosts = useMemo(() => {
    const reconciledPosts = dedupeCallRecordPosts(posts);
    const callRecordIds = new Set(
      reconciledPosts.map((post) => post.callRecord?.callSessionId).filter(Boolean),
    );
    return reconciledPosts.filter((post) => {
      return !(post.callSummary && callRecordIds.has(post.callSummary.callSessionId));
    });
  }, [posts]);
  const jumpToLatest = useJumpToLatest({
    channelId: cur || '',
    items: mainPosts,
    isOwn: (post) => !!post.me,
    nearThreshold: 80,
    scrollToEnd: () => {
      atBottomRef.current = true;
      initialScrollPendingRef.current = false;
      const ref: any = msgScrollRef.current;
      if (typeof ref?.scrollToEnd === 'function') {
        ref.scrollToEnd({animated: true});
        if (Platform.OS === 'web') {
          setTimeout(() => {
            const node =
              ref?.getScrollableNode?.() ||
              ref?._scrollRef?.getScrollableNode?.() ||
              ref?._scrollRef ||
              ref;
            if (
              node &&
              typeof node.scrollHeight === 'number' &&
              node.scrollHeight - node.scrollTop - node.clientHeight > 80
            ) {
              node.scrollTop = node.scrollHeight;
            }
          }, 700);
        }
        return;
      }
      if (Platform.OS === 'web') {
        const node =
          ref?.getScrollableNode?.() ||
          ref?._scrollRef?.getScrollableNode?.() ||
          ref?._scrollRef ||
          ref;
        if (node && typeof node.scrollHeight === 'number') {
          if (typeof node.scroll === 'function')
            node.scroll({top: node.scrollHeight, behavior: 'smooth'});
          else node.scrollTop = node.scrollHeight;
        }
      }
    },
  });
  jumpMetricsRef.current = jumpToLatest.onScrollMetrics;
  const galleryItems = useMemo(
    () => collectAttachmentGallery(mainPosts, curCh?.id || ''),
    [curCh?.id, mainPosts],
  );
  const openGallery = useCallback(
    (target: LightboxItem) => {
      setGallery(openAttachmentGallery(galleryItems, target));
    },
    [galleryItems],
  );
  useEffect(() => setGallery(null), [curCh?.id]);
  const openSearchResult = useCallback(
    async (hit: {channel_id: string; post_id: string}) => {
      if (!hit.channel_id || !hit.post_id) return;
      setSearchTarget({channelId: hit.channel_id, postId: hit.post_id});
      atBottomRef.current = false;
      setActive(hit.channel_id);
      try {
        await fetchAndMergeChatAround(qc, hit.channel_id, hit.post_id);
      } catch (error: any) {
        toast(error?.message || t('chat.searchOpenFailed'));
      }
    },
    [qc, t, toast],
  );
  const measureMessageOffset = useCallback((postId: string) => {
    if (Platform.OS === 'web' && typeof document !== 'undefined') {
      const ref: any = msgScrollRef.current;
      const node =
        ref?.getScrollableNode?.() ||
        ref?._scrollRef?.getScrollableNode?.() ||
        ref?._scrollRef ||
        ref;
      const row = document.getElementById(`chat-msg-${postId}`);
      if (node?.getBoundingClientRect && row) {
        return row.getBoundingClientRect().top - node.getBoundingClientRect().top + node.scrollTop;
      }
    }
    return messageOffsetsRef.current[postId];
  }, []);
  const mainPostIds = useMemo(() => new Set(mainPosts.map((post) => post.id)), [mainPosts]);
  const searchFocus = useMemo(
    () =>
      searchTarget && searchTarget.channelId === cur
        ? resolveSearchFocus(posts, mainPostIds, searchTarget.postId)
        : null,
    [cur, mainPostIds, posts, searchTarget],
  );
  const searchAnchorId = searchFocus && searchFocus.status !== 'load' ? searchFocus.anchorId : '';
  const searchLoadedRef = useRef('');
  const searchThreadOpenedRef = useRef('');
  const searchAlignRef = useRef({anchorId: '', until: 0});
  useEffect(() => {
    setSearchTarget((current) => (current && current.channelId !== cur ? null : current));
  }, [cur]);
  useEffect(() => {
    searchLoadedRef.current = '';
    searchThreadOpenedRef.current = '';
    searchAlignRef.current = {anchorId: '', until: 0};
  }, [searchTarget]);
  useEffect(() => {
    if (!searchTarget || !searchFocus) return;
    if (searchFocus.status === 'load') {
      const loadId = searchFocus.loadId;
      if (loadId === searchTarget.postId || searchLoadedRef.current.split(',').includes(loadId))
        return;
      searchLoadedRef.current = [searchLoadedRef.current, loadId].filter(Boolean).join(',');
      fetchAndMergeChatAround(qc, searchTarget.channelId, loadId).catch(() => {});
      return;
    }
    const anchorId = searchFocus.anchorId;
    if (searchAlignRef.current.anchorId !== anchorId)
      searchAlignRef.current = {anchorId, until: Date.now() + 2500};
    if (Date.now() > searchAlignRef.current.until) return;
    let lastOffset = Number.NaN;
    const scroll = () => {
      const offset = measureMessageOffset(anchorId);
      if (!Number.isFinite(offset) || Math.abs(offset - lastOffset) < 4) return;
      lastOffset = offset;
      atBottomRef.current = false;
      msgScrollRef.current?.scrollTo?.({y: Math.max(0, offset - 56), animated: false});
    };
    const timers = [40, 140, 320, 700, 1200, 2000]
      .filter((delay) => Date.now() + delay <= searchAlignRef.current.until)
      .map((delay) => setTimeout(scroll, delay));
    return () => timers.forEach(clearTimeout);
  }, [measureMessageOffset, posts, qc, searchFocus, searchTarget]);
  const requestOlderMessages = useCallback(async () => {
    const targetChannel = cur || '';
    if (demo || !targetChannel || historyLoadChannelRef.current === targetChannel) return;
    const hasOlder = liveMsgs.hasOlder;
    const loadingOlder = liveMsgs.loadingOlder;
    if (!hasOlder || loadingOlder) return;
    historyLoadChannelRef.current = targetChannel;
    historyAnchorRef.current = {
      channel: targetChannel,
      height: messageContentHeightRef.current,
      offset: messageScrollOffsetRef.current,
    };
    const added = await liveMsgs.loadOlder();
    if (!added && historyAnchorRef.current?.channel === targetChannel)
      historyAnchorRef.current = null;
    if (historyLoadChannelRef.current === targetChannel) historyLoadChannelRef.current = '';
  }, [cur, demo, liveMsgs]);
  requestOlderRef.current = () => {
    void requestOlderMessages();
  };
  const onMsgsContentSizeChange = useCallback(
    (_: number, height: number) => {
      const nextHeight = Math.max(0, Number(height) || 0);
      const anchor = historyAnchorRef.current;
      messageContentHeightRef.current = nextHeight;
      if (anchor?.channel === cur) {
        const delta = nextHeight - anchor.height;
        if (delta > 1) {
          const nextOffset = Math.max(0, anchor.offset + delta);
          const ref: any = msgScrollRef.current;
          ref?.scrollTo?.({y: nextOffset, animated: false});
          if (Platform.OS === 'web') {
            const node =
              ref?.getScrollableNode?.() ||
              ref?._scrollRef?.getScrollableNode?.() ||
              ref?._scrollRef ||
              ref;
            if (node && typeof node.scrollTop === 'number') node.scrollTop = nextOffset;
          }
          messageScrollOffsetRef.current = nextOffset;
          historyAnchorRef.current = null;
          return;
        }
      } else if (anchor) {
        historyAnchorRef.current = null;
      }
      if (!initialScrollPendingRef.current && !atBottomRef.current) {
        jumpMetricsRef.current({
          offset: messageScrollOffsetRef.current,
          contentHeight: nextHeight,
          viewportHeight: messageViewportHeightRef.current,
        });
      }
      scrollThreadToEndIfAtBottom();
    },
    [cur, scrollThreadToEndIfAtBottom],
  );
  const groupMembers = useMemo(() => {
    if (!curCh || curCh.type === 'D') return [] as Member[];
    const remote = (((groupMembersQ.data as any)?.members || []) as Member[]).filter(
      (m) => !!m?.username,
    );
    if (remote.length) return remote;
    const fallback = (curCh.memberUsernames || [])
      .map((username) => chat.membersByUser[username.toLowerCase()] || {username})
      .filter((m) => !!m?.username) as Member[];
    return fallback;
  }, [chat.membersByUser, curCh, groupMembersQ.data]);
  const activeGroupMembers = useMemo(
    () => groupMembers.filter(isActiveChatContact),
    [groupMembers],
  );
  const globalSearchSenders = useMemo(() => {
    const usernames = new Set<string>([me.toLowerCase()]);
    allChans
      .filter((channel) => channel.type === 'D')
      .forEach((channel) => {
        if (channel.peerUsername) usernames.add(channel.peerUsername.toLowerCase());
      });
    groupAvatarMembers.forEach((members) =>
      members.forEach((member) => usernames.add(member.username.toLowerCase())),
    );
    return chat.contacts.filter((member) => usernames.has(member.username.toLowerCase()));
  }, [allChans, chat.contacts, groupAvatarMembers, me]);
  const currentSearchSenders = useMemo(() => {
    if (!curCh) return [] as Member[];
    if (curCh.type !== 'D') return activeGroupMembers;
    return chat.contacts.filter(
      (member) => member.username.toLowerCase() === String(curCh.peerUsername || '').toLowerCase(),
    );
  }, [activeGroupMembers, chat.contacts, curCh]);
  const mentionCandidates = useMemo(() => {
    if (!mentionTrigger) return [];
    const query = mentionTrigger.query.trim().toLocaleLowerCase();
    return activeGroupMembers
      .filter(
        (member, index, list) =>
          member.username &&
          member.username.toLocaleLowerCase() !== me.toLocaleLowerCase() &&
          list.findIndex(
            (candidate) =>
              candidate.username.toLocaleLowerCase() === member.username.toLocaleLowerCase(),
          ) === index,
      )
      .filter(
        (member) =>
          !query ||
          `${member.display_name || ''} ${member.username}`.toLocaleLowerCase().includes(query),
      )
      .slice(0, 8);
  }, [activeGroupMembers, me, mentionTrigger]);
  const insertMention = useCallback(
    (member: Member) => {
      const handle = composerRef.current;
      if (!mentionTrigger || !handle) return;
      const replacement = `@${member.username} `;
      const current = handle.getText();
      const cursor = mentionTrigger.start + replacement.length;
      handle.setText(
        `${current.slice(0, mentionTrigger.start)}${replacement}${current.slice(mentionTrigger.end)}`,
        cursor,
      );
    },
    [mentionTrigger],
  );
  const groupMemberSet = useMemo(
    () => new Set(groupMembers.map((m) => (m.username || '').toLowerCase()).filter(Boolean)),
    [groupMembers],
  );
  const addableContacts = useMemo(
    () => chat.contacts.filter((m) => m.username && !groupMemberSet.has(m.username.toLowerCase())),
    [chat.contacts, groupMemberSet],
  );
  const prevCurRef = useRef<string | undefined>(undefined);
  useEffect(() => {
    const switched = prevCurRef.current !== cur;
    prevCurRef.current = cur;
    if (switched) {
      const opensSearchTarget = searchTarget?.channelId === cur;
      initialScrollPendingRef.current = !opensSearchTarget;
      atBottomRef.current = !opensSearchTarget;
    }
    const ref = msgScrollRef.current;
    if (!ref) return;
    if (!atBottomRef.current) return;
    const jump = () => {
      if (initialScrollPendingRef.current || atBottomRef.current) scrollThreadToEnd();
    };
    jump();
    const t1 = setTimeout(jump, 60);
    const t2 = setTimeout(jump, 200);
    const t3 = setTimeout(() => {
      jump();
      initialScrollPendingRef.current = false;
    }, 500);
    return () => {
      clearTimeout(t1);
      clearTimeout(t2);
      clearTimeout(t3);
    };
  }, [cur, posts.length, scrollThreadToEnd, searchTarget?.channelId]);
  useEffect(() => {
    historyAnchorRef.current = null;
    historyLoadChannelRef.current = '';
    messageContentHeightRef.current = 0;
    messageScrollOffsetRef.current = 0;
    messageOffsetsRef.current = {};
  }, [cur]);
  const preparedChannelRef = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (demo || !cur || preparedChannelRef.current === cur) return;
    preparedChannelRef.current = cur;
    setReplyTarget(null);
    setUploadError('');
    setEmojiOpen(false);
    setShotOpen(false);
  }, [cur, demo]);
  const readTarget = useMemo(
    () => resolveChannelReadTarget(curCh),
    [curCh?.id, curCh?.unread, curCh?.time],
  );
  const readStateRef = useRef<ChannelReadReconcileState>({});
  useEffect(() => {
    if (demo || !readTarget) return;
    const {channelId, signature} = readTarget;
    if (!shouldStartChannelRead(readStateRef.current, signature)) return;
    readStateRef.current = beginChannelRead(readStateRef.current, signature);
    markRead.mutate(channelId, {
      onSuccess: () => {
        readStateRef.current = settleChannelRead(readStateRef.current, signature, true);
      },
      onError: () => {
        readStateRef.current = settleChannelRead(readStateRef.current, signature, false);
      },
    });
  }, [demo, readTarget?.signature]);
  useEffect(() => {
    if (!recording) return;
    setEmojiOpen(false);
    setShotOpen(false);
  }, [recording]);
  function submit() {
    const t = (composerRef.current?.getText() || '').trim();
    if (isReadOnlyChatPeer(curCh?.peerStatus)) return;
    if (recording || voiceBusy) return;
    if ((!t && pendingForCurrent.length === 0) || !cur || demo) {
      composerRef.current?.clear();
      return;
    }
    send.mutate({
      channelId: cur,
      message: t,
      clientMsgId: createClientMessageId(),
      fileIds: pendingForCurrent.map((p) => p.fileId),
      optimisticAttachments: pendingForCurrent.map(pendingFileToChatAttachment),
      peerStatus: curCh?.peerStatus,
      rootId: curCh?.isBot ? liveMsgs.threadRootId : undefined,
      replyTo: replyTarget?.id,
    });
    composerRef.current?.clear();
    setPending((list) => list.filter((item) => item.channelId !== cur));
    setReplyTarget(null);
    atBottomRef.current = true;
    scrollThreadToEnd();
  }
  function startDm(username: string) {
    openDm.mutate(username, {
      onSuccess: (r: any) => {
        const id = String(r?.channel_id || r?.id || '');
        if (id) setActive(id);
      },
    });
  }
  const uploadFiles = useCallback(
    (files: File[]) => {
      if (!cur || demo || !files.length) return;
      setUploadError('');
      const channelId = cur;
      const runOne = async (file: File) => {
        pendingUploadSequence += 1;
        const localId = `chat-upload-${Date.now()}-${pendingUploadSequence}`;
        const placeholder: PendingUpload = {
          id: localId,
          channelId,
          name: file.name || 'file',
          mime: file.type || 'application/octet-stream',
          uploadStatus: 'uploading',
          uploadLoaded: 0,
          uploadTotal: file.size,
          uploadPercent: 0,
          uploadPhase: 'hashing',
        };
        const controller = new AbortController();
        uploadControllersRef.current.set(localId, controller);
        uploadFilesRef.current.set(localId, file);
        setPendingUploads((list) => [...list, placeholder]);
        const dropPlaceholder = () =>
          setPendingUploads((list) => list.filter((item) => item.id !== localId));
        try {
          const r: any = await uploadChatAttachmentWithProgress(
            channelId,
            file,
            file.name || 'file',
            file.type || 'application/octet-stream',
            {
              signal: controller.signal,
              onPhase: (phase) => {
                setPendingUploads((list) =>
                  list.map((item) => (item.id === localId ? {...item, uploadPhase: phase} : item)),
                );
              },
              onProgress: (progress) => {
                setPendingUploads((list) =>
                  list.map((item) =>
                    item.id === localId
                      ? {
                          ...item,
                          uploadLoaded: progress.loaded,
                          uploadTotal: progress.total || file.size,
                          uploadPercent: progress.percent,
                          uploadSpeed: progress.bytesPerSecond,
                          uploadEta: progress.etaSeconds,
                        }
                      : item,
                  ),
                );
              },
            },
          );
          const id = (r?.file_ids || [])[0];
          if (id) {
            setPending((p) => [
              ...p,
              {
                fileId: String(id),
                id: String(id),
                channelId,
                name: file.name || 'file',
                mime: file.type || '',
                sizeBytes: file.size,
              },
            ]);
            dropPlaceholder();
            uploadFilesRef.current.delete(localId);
          } else {
            setPendingUploads((list) =>
              list.map((item) => (item.id === localId ? {...item, uploadStatus: 'failed'} : item)),
            );
            if (curRef.current === channelId)
              setUploadError(
                `${file.name || 'file'}: ${r?.error ? friendlyError(r.error, t, 'chat:upload') : t('common.uploadFailed')}`,
              );
          }
        } catch (e: any) {
          if (controller.signal.aborted) {
            dropPlaceholder();
            uploadFilesRef.current.delete(localId);
            return;
          }
          setPendingUploads((list) =>
            list.map((item) => (item.id === localId ? {...item, uploadStatus: 'failed'} : item)),
          );
          if (curRef.current === channelId)
            setUploadError(`${file.name || 'file'}: ${friendlyError(e, t, 'chat:upload')}`);
        } finally {
          uploadControllersRef.current.delete(localId);
        }
      };
      let next = 0;
      const worker = async () => {
        while (next < files.length) {
          const file = files[next++];
          await runOne(file);
        }
      };
      void Promise.all(Array.from({length: Math.min(3, files.length)}, worker));
    },
    [cur, demo, t],
  );
  const cancelUpload = useCallback((item: AttachmentListItem) => {
    const id = String(item.id || '');
    uploadControllersRef.current.get(id)?.abort();
  }, []);
  const retryUpload = useCallback(
    (item: AttachmentListItem) => {
      const id = String(item.id || '');
      const file = uploadFilesRef.current.get(id);
      if (!file) return;
      setPendingUploads((list) => list.filter((candidate) => candidate.id !== id));
      uploadFilesRef.current.delete(id);
      uploadFiles([file]);
    },
    [uploadFiles],
  );
  const prepareFilesForUpload = useCallback(
    async (files: File[]): Promise<File[] | null> => {
      const prepared: File[] = [];
      try {
        for (const file of files) {
          const next = file.type.startsWith('image/')
            ? await editImageFile(file, {
                title: t('chat.imageEditorTitle'),
                hint: t('chat.imageEditorHint'),
                draw: t('chat.imageEditorDraw'),
                crop: t('chat.imageEditorCrop'),
                rotate: t('chat.imageEditorRotate'),
                undo: t('chat.imageEditorUndo'),
                clear: t('chat.imageEditorClear'),
                reset: t('chat.imageEditorReset'),
                original: t('chat.imageEditorOriginal'),
                cancel: t('common.cancel'),
                confirm: t('chat.imageEditorUse'),
              })
            : file;
          if (!next) return null;
          if (next.size <= 0) throw new Error('empty edited image');
          prepared.push(next);
        }
        return prepared;
      } catch {
        setUploadError(t('common.uploadFailed'));
        return null;
      }
    },
    [t],
  );
  async function attachFile() {
    if (!cur) return;
    const files = await pickFiles();
    if (!files.length) return;
    const prepared = await prepareFilesForUpload(files);
    if (prepared?.length) uploadFiles(prepared);
  }
  const [dragOver, setDragOver] = useState(false);
  useEffect(() => {
    if (
      Platform.OS !== 'web' ||
      !cur ||
      demo ||
      isReadOnlyChatPeer(curCh?.peerStatus) ||
      typeof window === 'undefined'
    )
      return;
    const onWindowPaste = (event: ClipboardEvent) => {
      const files = filterRecentClipboardFiles(filesFromClipboardEvent(event));
      if (!files.length) return;
      consumePasteFileEvent(event);
      void prepareFilesForUpload(files).then((prepared) => {
        if (prepared?.length) uploadFiles(prepared);
      });
    };
    window.addEventListener('paste', onWindowPaste, true);
    return () => window.removeEventListener('paste', onWindowPaste, true);
  }, [cur, curCh?.peerStatus, demo, prepareFilesForUpload, uploadFiles]);
  useEffect(() => {
    if (Platform.OS !== 'web' || typeof window === 'undefined') return;
    const active = !!cur && !demo && curCh?.peerStatus !== 'inactive';
    if (!active) {
      setDragOver(false);
      return;
    }
    let depth = 0;
    const onEnter = (event: DragEvent) => {
      if (!dragHasFiles(event)) return;
      event.preventDefault();
      depth += 1;
      setDragOver(true);
    };
    const onOver = (event: DragEvent) => {
      if (!dragHasFiles(event)) return;
      event.preventDefault();
      if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy';
    };
    const onLeave = (event: DragEvent) => {
      if (!dragHasFiles(event)) return;
      depth = Math.max(0, depth - 1);
      if (depth === 0) setDragOver(false);
    };
    const onWindowDrop = (event: DragEvent) => {
      if (!dragHasFiles(event)) return;
      event.preventDefault();
      depth = 0;
      setDragOver(false);
      const files = filesFromDropEvent(event);
      if (files.length) {
        void prepareFilesForUpload(files).then((prepared) => {
          if (prepared?.length) uploadFiles(prepared);
        });
      }
    };
    window.addEventListener('dragenter', onEnter);
    window.addEventListener('dragover', onOver);
    window.addEventListener('dragleave', onLeave);
    window.addEventListener('drop', onWindowDrop);
    return () => {
      window.removeEventListener('dragenter', onEnter);
      window.removeEventListener('dragover', onOver);
      window.removeEventListener('dragleave', onLeave);
      window.removeEventListener('drop', onWindowDrop);
    };
  }, [cur, curCh?.peerStatus, demo, prepareFilesForUpload, uploadFiles]);
  function doTranslate(postId: string, text: string, targetLocale: Locale = locale) {
    if (!cur || transState[postId] === 'loading') return;
    setTransState((s) => ({...s, [postId]: 'loading'}));
    translate.mutate(
      {channelId: cur, postId, targetLocale, text},
      {
        onSuccess: (r: any) => {
          const txt = String(r?.translated_text || '').trim();
          const failed = r?.ok === false || !!r?.warning || r?.provider === 'go-chat-passthrough';
          if (txt && !failed) {
            setTranslations((s) => ({...s, [postId]: txt}));
            setTransState((s) => {
              const n = {...s};
              delete n[postId];
              return n;
            });
          } else {
            setTransState((s) => ({...s, [postId]: 'error'}));
          }
        },
        onError: () => setTransState((s) => ({...s, [postId]: 'error'})),
      },
    );
  }
  function openTaskCard(card: ChatTaskCard, postId: string) {
    if (!card.canAct || !card.taskId) return;
    const settle = card.phase === 'slot-end' || card.phase === 'slot-postend';
    taskAction.mutate(
      {postId, action: 'open'},
      {
        onSuccess: (r: any) => {
          const id = r?.task_id ? String(r.task_id) : '';
          if (!id) return;
          if (settle && onOpenTaskSettle) onOpenTaskSettle(id);
          else onOpenTask?.(id);
        },
      },
    );
  }
  const clearVoiceAutoStopTimer = useCallback(() => {
    if (recorderAutoStopRef.current) {
      clearTimeout(recorderAutoStopRef.current);
      recorderAutoStopRef.current = null;
    }
  }, []);
  const stopRecorderStream = useCallback(() => {
    const stream = recorderStreamRef.current;
    recorderStreamRef.current = null;
    stream?.getTracks?.().forEach((track: any) => track.stop?.());
  }, []);
  useEffect(
    () => () => {
      const rec = recorderRef.current;
      recorderRef.current = null;
      recorderStartPendingRef.current = false;
      if (rec) {
        rec.ondataavailable = null;
        rec.onstop = null;
        try {
          if (!rec.state || rec.state !== 'inactive') rec.stop();
        } catch {}
      }
      clearVoiceAutoStopTimer();
      stopRecorderStream();
    },
    [clearVoiceAutoStopTimer, stopRecorderStream],
  );
  const sendRecordedVoice = useCallback(
    async ({
      channelId,
      rootId,
      blob,
      mime,
      durationMs,
    }: {
      channelId: string;
      rootId?: string;
      blob: Blob;
      mime: string;
      durationMs: number;
    }) => {
      setVoiceProcessing('send');
      try {
        const safeMime = mime || 'audio/webm';
        const fileName = voiceFileName(safeMime, durationMs);
        const file = new File([blob], fileName, {type: safeMime});
        const uploadResult = await voiceUpload.mutateAsync({channelId, file});
        const fileIds = ((uploadResult as any)?.file_ids || [])
          .map((id: unknown) => String(id))
          .filter(Boolean);
        if (!fileIds.length) throw new Error(t('chat.uploadNoFileId'));
        await send.mutateAsync({
          channelId,
          message: '',
          clientMsgId: createClientMessageId(),
          fileIds,
          rootId,
          optimisticAttachments: [
            {
              name: fileName,
              kind: 'audio',
              url: `/api/resources/files/${encodeURIComponent(fileIds[0])}`,
              downloadUrl: `/api/resources/files/${encodeURIComponent(fileIds[0])}`,
              mimeType: safeMime,
              sizeBytes: file.size,
            },
          ],
          peerStatus: allChans.find((channel) => channel.id === channelId)?.peerStatus,
        });
        if (curRef.current === channelId) {
          atBottomRef.current = true;
          setTimeout(scrollThreadToEnd, 120);
        }
      } catch (error: any) {
        toast(error?.message || t('chat.voiceSendFailed'));
      } finally {
        setVoiceProcessing(null);
      }
    },
    [allChans, scrollThreadToEnd, send, t, toast, voiceUpload],
  );
  const transcribeRecordedVoice = useCallback(
    async ({blob, mime, durationMs}: {blob: Blob; mime: string; durationMs: number}) => {
      setVoiceProcessing('text');
      try {
        const safeMime = mime || 'audio/webm';
        const name = voiceFileName(safeMime, durationMs);
        const result = await voiceTranscribe.mutateAsync({blob, mime: safeMime, name});
        const text = cleanVoiceTranscript((result as any)?.text);
        if (text) {
          const handle = composerRef.current;
          const before = (handle?.getText() || '').trim();
          handle?.setText(before ? `${before}\n${text}` : text);
        } else {
          toast((result as any)?.error || t('chat.voiceTextEmpty'));
        }
      } catch (error: any) {
        toast(error?.message || t('chat.voiceTextFailed'));
      } finally {
        setVoiceProcessing(null);
      }
    },
    [t, toast, voiceTranscribe],
  );
  const stopVoiceRecorder = useCallback(
    (action: VoiceStopAction = 'send') => {
      recorderStopActionRef.current = action;
      const rec = recorderRef.current;
      if (!rec) {
        recorderStopActionRef.current = 'send';
        clearVoiceAutoStopTimer();
        stopRecorderStream();
        setRecording(false);
        return;
      }
      try {
        if (!rec.state || rec.state !== 'inactive') {
          rec.stop();
        } else {
          recorderStopActionRef.current = 'send';
          clearVoiceAutoStopTimer();
          stopRecorderStream();
          setRecording(false);
        }
      } catch {
        clearVoiceAutoStopTimer();
        stopRecorderStream();
        recorderRef.current = null;
        recorderStopActionRef.current = 'send';
        setRecording(false);
      }
    },
    [clearVoiceAutoStopTimer, stopRecorderStream],
  );
  const toggleVoice = useCallback(async () => {
    if (Platform.OS !== 'web' || typeof navigator === 'undefined' || typeof window === 'undefined')
      return;
    if (recording) {
      stopVoiceRecorder('send');
      return;
    }
    if (!cur || demo || voiceBusy || recorderStartPendingRef.current) return;
    const MR = (window as any).MediaRecorder;
    if (!MR || !navigator.mediaDevices?.getUserMedia) {
      toast(t('chat.noMicPermVoice'));
      return;
    }
    let stream: any;
    try {
      recorderStartPendingRef.current = true;
      stream = await navigator.mediaDevices.getUserMedia({audio: true});
      const chunks: BlobPart[] = [];
      const picked = pickRecorderMimeType(MR);
      const rec = picked ? new MR(stream, {mimeType: picked}) : new MR(stream);
      rec.ondataavailable = (e: any) => e.data?.size && chunks.push(e.data);
      rec.onstop = () => {
        const action = recorderStopActionRef.current;
        recorderStopActionRef.current = 'send';
        const durationMs = Date.now() - startedAt;
        recorderRef.current = null;
        clearVoiceAutoStopTimer();
        stopRecorderStream();
        setRecording(false);
        const mime = rec.mimeType || picked || 'audio/webm';
        const blob = new Blob(chunks, {type: mime});
        if (action === 'cancel') return;
        if (durationMs < VOICE_MESSAGE_MIN_MS || blob.size === 0) {
          toast(t('chat.voiceTooShort'));
          return;
        }
        if (action === 'text') {
          void transcribeRecordedVoice({
            blob,
            mime,
            durationMs,
          });
          return;
        }
        void sendRecordedVoice({
          channelId,
          rootId,
          blob,
          mime,
          durationMs,
        });
      };
      const channelId = cur;
      const rootId = curCh?.isBot ? liveMsgs.threadRootId : undefined;
      const startedAt = Date.now();
      recorderRef.current = rec;
      recorderStreamRef.current = stream;
      rec.start();
      recorderStartPendingRef.current = false;
      setRecording(true);
      recorderAutoStopRef.current = setTimeout(() => {
        const activeRecorder = recorderRef.current;
        if (activeRecorder === rec && (!rec.state || rec.state !== 'inactive')) {
          stopVoiceRecorder();
        }
      }, VOICE_MESSAGE_MAX_MS);
    } catch {
      recorderStartPendingRef.current = false;
      stream?.getTracks?.().forEach((track: any) => track.stop?.());
      clearVoiceAutoStopTimer();
      recorderRef.current = null;
      recorderStreamRef.current = null;
      setRecording(false);
      toast(t('chat.noMicPermVoice'));
    }
  }, [
    clearVoiceAutoStopTimer,
    cur,
    curCh?.isBot,
    demo,
    liveMsgs.threadRootId,
    recording,
    sendRecordedVoice,
    stopRecorderStream,
    stopVoiceRecorder,
    t,
    toast,
    transcribeRecordedVoice,
    voiceBusy,
  ]);
  const captureScreen = useCallback(
    async (delaySec = 0) => {
      if (Platform.OS !== 'web' || !cur) return;
      const shell = desktopShellShot();
      if (shell && delaySec === 0) {
        try {
          const r = await shell({hideWindow: shotHideWindow});
          if (r?.ok) {
            if (!r.dataUrl) return;
            const blob = await (await fetch(r.dataUrl)).blob();
            uploadFiles([new File([blob], `screenshot_${Date.now()}.png`, {type: 'image/png'})]);
            return;
          }
          if (r?.error === 'busy') return;
        } catch {}
      }
      try {
        const stream = await (navigator.mediaDevices as any).getDisplayMedia({
          video: true,
          selfBrowserSurface: 'exclude',
          surfaceSwitching: 'include',
        });
        if (delaySec > 0) {
          for (let left = delaySec; left > 0; left--) {
            setShotCountdown(left);
            await new Promise((r) => setTimeout(r, 1000));
          }
          setShotCountdown(0);
        }
        const track = stream.getVideoTracks()[0];
        const canvas = document.createElement('canvas');
        const video = document.createElement('video');
        video.srcObject = stream;
        video.autoplay = true;
        await new Promise<void>((r) => {
          video.onloadedmetadata = () => r();
        });
        await video.play();
        canvas.width = video.videoWidth;
        canvas.height = video.videoHeight;
        canvas.getContext('2d')!.drawImage(video, 0, 0);
        track.stop();
        stream.getTracks().forEach((t: any) => t.stop());
        const blob = await selectRegionAndCrop(canvas);
        if (!blob) return;
        const file = new File([blob], `screenshot_${Date.now()}.png`, {type: 'image/png'});
        uploadFiles([file]);
      } catch {
      } finally {
        setShotCountdown(0);
      }
    },
    [cur, shotHideWindow, uploadFiles],
  );
  const toggleShotHideWindow = useCallback(() => {
    const next = !shotHideWindow;
    setShotHideWindow(next);
    writeShotHideWindowPref(next);
  }, [shotHideWindow]);
  function submitGroup() {
    const picks = [...groupPick];
    if (picks.length < 2) return;
    createGroup.mutate(picks, {
      onSuccess: (r: any) => {
        setGroupMode(false);
        setGroupPick(new Set());
        if (r?.channel_id) setActive(String(r.channel_id));
      },
      onError: (error: any) =>
        setChatDialog({
          title: t('chat.createGroup'),
          message: String(error?.message || t('chat.createGroup')),
        }),
    });
  }
  function submitAddMembers() {
    if (!cur) return;
    const picks = [...memberPick];
    if (!picks.length) return;
    addGroupMembers.mutate(
      {channelId: cur, usernames: picks},
      {
        onSuccess: (r: any) => {
          if (r?.error) {
            setChatDialog({title: t('chat.groupManage'), message: String(r.error)});
            return;
          }
          setMemberPick(new Set());
          toast(r?.warning ? String(r.warning) : t('chat.addMembersSuccess'));
        },
        onError: (error: any) =>
          setChatDialog({
            title: t('chat.groupManage'),
            message: String(error?.message || t('chat.addMembersFailed')),
          }),
      },
    );
  }
  function confirmRemoveMember(username: string) {
    if (!cur || !username) return;
    setChatDialog({
      title: t('chat.removeMember'),
      message: t('chat.removeMemberConfirm', {name: nameOf(username)}),
      confirmLabel: t('chat.removeMember'),
      destructive: true,
      onConfirm: () => {
        removeGroupMembers.mutate(
          {channelId: cur, usernames: [username]},
          {
            onSuccess: (r: any) => {
              if (r?.error) {
                setChatDialog({title: t('chat.groupManage'), message: String(r.error)});
                return;
              }
              toast(r?.warning ? String(r.warning) : t('chat.removeMemberSuccess'));
            },
            onError: (error: any) =>
              setChatDialog({
                title: t('chat.groupManage'),
                message: String(error?.message || t('chat.removeMemberFailed')),
              }),
          },
        );
      },
    });
  }
  function confirmDisbandGroup() {
    if (!cur || !curCh) return;
    setChatDialog({
      title: t('chat.disbandGroup'),
      message: t('chat.disbandConfirm', {name: gname(curCh)}),
      confirmLabel: t('chat.disbandGroup'),
      destructive: true,
      onConfirm: () => {
        disbandGroup.mutate(cur, {
          onSuccess: (r: any) => {
            if (r?.error) {
              setChatDialog({title: t('chat.disbandGroup'), message: String(r.error)});
              return;
            }
            setGroupMembersOpen(false);
            setMemberPick(new Set());
            setActive(undefined);
            toast(r?.warning ? String(r.warning) : t('chat.disbandSuccess'));
          },
          onError: (error: any) =>
            setChatDialog({
              title: t('chat.disbandGroup'),
              message: String(error?.message || t('chat.disbandFailed')),
            }),
        });
      },
    });
  }
  useEffect(() => {
    if (demo || !initialDm || consumedDm.current === initialDm) return;
    if (chat.loading) return;
    consumedDm.current = initialDm;
    const existing = [...chat.dms, ...chat.historicalDms].find((d) => d.peerUsername === initialDm);
    if (existing) setActive(existing.id);
    else startDm(initialDm);
    onConsumeInitialDm?.();
  }, [initialDm, demo, chat.loading, chat.dms, chat.historicalDms]);
  useEffect(() => {
    if (historicalDms.some((channel) => channel.id === active)) setHistoricalOpen(true);
  }, [active, historicalDms]);
  const consumedChannel = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (demo || !initialChannel || consumedChannel.current === initialChannel) return;
    if (chat.loading) return;
    consumedChannel.current = initialChannel;
    setActive(initialChannel);
    onConsumeInitialChannel?.();
  }, [initialChannel, demo, chat.loading]);
  useEffect(() => {
    if (!curCh || liveMsgs.loading) return;
    let cancelled = false;
    const run = () => {
      if (!cancelled) scrollThreadToEndIfAtBottom();
    };
    const raf =
      typeof requestAnimationFrame === 'function'
        ? requestAnimationFrame(() => {
            run();
            requestAnimationFrame(run);
          })
        : null;
    const timer = setTimeout(run, 120);
    return () => {
      cancelled = true;
      if (raf != null && typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(raf);
      }
      clearTimeout(timer);
    };
  }, [cur, curCh, liveMsgs.loading, posts.length, scrollThreadToEnd]);
  const sendDisabled = recording || voiceBusy || (draftEmpty && pendingForCurrent.length === 0);
  return (
    <View style={styles.root}>
      <View style={styles.list}>
        <View style={styles.listHead}>
          <Text style={styles.title}>{t('chat.title')}</Text>
          {!demo && !chat.live ? (
            <Text style={styles.demoTag}>
              ·{chat.loading ? t('common.loading') : t('chat.offline')}
            </Text>
          ) : null}
          <View style={{flex: 1}} />
          {!demo ? (
            <Pressable
              style={styles.newGroupBtn}
              accessibilityLabel={t('chat.searchRecords')}
              onPress={() => {
                setSearchInitialScope('all');
                setSearchOpen(true);
              }}
            >
              <Icon name="search" size={15} color={colors.text2} />
            </Pressable>
          ) : null}
          {!demo ? (
            <Pressable
              style={styles.newGroupBtn}
              onPress={() => {
                setGroupMode((current) => {
                  const next = !current;
                  if (next) setListView('contacts');
                  return next;
                });
              }}
            >
              <Icon name={groupMode ? 'close' : 'plus'} size={16} color={colors.brand} />
            </Pressable>
          ) : null}
        </View>

        {!demo ? (
          <View style={styles.listTabs}>
            <Pressable
              style={[styles.listTab, listView === 'chats' && styles.listTabOn]}
              onPress={() => {
                setListView('chats');
                setGroupMode(false);
              }}
            >
              <Text style={[styles.listTabText, listView === 'chats' && styles.listTabTextOn]}>
                {t('chat.conversations')}
              </Text>
            </Pressable>
            <Pressable
              style={[styles.listTab, listView === 'contacts' && styles.listTabOn]}
              onPress={() => setListView('contacts')}
            >
              <Text style={[styles.listTabText, listView === 'contacts' && styles.listTabTextOn]}>
                {t('chat.contacts')}
              </Text>
            </Pressable>
          </View>
        ) : null}

        {groupMode ? (
          <View style={styles.groupBar}>
            <Text style={styles.groupHint}>
              {t('chat.groupHint')}（{groupPick.size}）
            </Text>
            <Pressable
              style={[
                styles.groupGo,
                (groupPick.size < 2 || createGroup.isPending) && styles.sendOff,
              ]}
              disabled={groupPick.size < 2 || createGroup.isPending}
              accessibilityRole="button"
              accessibilityLabel={t('chat.createGroup')}
              onPress={submitGroup}
            >
              {createGroup.isPending ? (
                <ActivityIndicator size="small" color="#fff" />
              ) : (
                <Text style={styles.groupGoText}>{t('chat.createGroup')}</Text>
              )}
            </Pressable>
          </View>
        ) : null}

        {listView === 'contacts' && !demo ? (
          <View style={styles.contactSearchWrap}>
            <Icon name="search" size={15} color={colors.muted} />
            <TextInput
              value={contactSearch}
              onChangeText={setContactSearch}
              placeholder={groupMode ? t('chat.searchContacts') : t('chat.searchContactsAndGroups')}
              placeholderTextColor={colors.muted}
              style={styles.contactSearchInput}
            />
          </View>
        ) : null}

        <ScrollView keyboardShouldPersistTaps="handled">
          {(demo || listView === 'chats') && !groupMode
            ? sortedConversationChannels.map((channel) => {
                return (
                  <Row
                    key={channel.id}
                    c={channel}
                    directory={chat.contacts}
                    members={groupAvatarMembers.get(channel.id)}
                    summary={cachedSummaries.get(channel.id)}
                    currentUsername={me}
                    on={cur === channel.id}
                    onPress={() => setActive(channel.id)}
                  />
                );
              })
            : null}

          {!demo && listView === 'chats' && !groupMode && sortedHistoricalDms.length ? (
            <>
              <Pressable
                accessibilityRole="button"
                accessibilityState={{expanded: historicalOpen}}
                style={styles.historicalSection}
                onPress={() => setHistoricalOpen((open) => !open)}
              >
                <Icon
                  name={historicalOpen ? 'chevronDown' : 'chevronRight'}
                  size={14}
                  color={colors.muted}
                />
                <Text style={styles.historicalSectionText}>{t('chat.historicalContacts')}</Text>
                <Text style={styles.historicalSectionCount}>{sortedHistoricalDms.length}</Text>
              </Pressable>
              {historicalOpen
                ? sortedHistoricalDms.map((channel) => (
                    <Row
                      key={channel.id}
                      c={channel}
                      directory={chat.contacts}
                      summary={cachedSummaries.get(channel.id)}
                      currentUsername={me}
                      on={cur === channel.id}
                      onPress={() => setActive(channel.id)}
                    />
                  ))
                : null}
            </>
          ) : null}

          {!demo && listView === 'contacts' && !groupMode && visibleContactGroups.length ? (
            <>
              <Section label={t('chat.groupsSection')} />
              {(contactGroupsExpanded
                ? visibleContactGroups
                : visibleContactGroups.slice(0, CONTACT_GROUPS_PREVIEW)
              ).map((channel) => (
                <Row
                  key={channel.id}
                  c={channel}
                  directory={chat.contacts}
                  members={groupAvatarMembers.get(channel.id)}
                  summary={cachedSummaries.get(channel.id)}
                  currentUsername={me}
                  on={cur === channel.id}
                  onPress={() => setActive(channel.id)}
                />
              ))}
              {visibleContactGroups.length > CONTACT_GROUPS_PREVIEW ? (
                <Pressable
                  accessibilityRole="button"
                  accessibilityState={{expanded: contactGroupsExpanded}}
                  style={styles.historicalSection}
                  onPress={() => setContactGroupsExpanded((open) => !open)}
                >
                  <Icon
                    name={contactGroupsExpanded ? 'chevronDown' : 'chevronRight'}
                    size={14}
                    color={colors.muted}
                  />
                  <Text style={styles.historicalSectionText}>
                    {contactGroupsExpanded ? t('chat.groupsCollapse') : t('chat.groupsExpandAll')}
                  </Text>
                  <Text style={styles.historicalSectionCount}>{visibleContactGroups.length}</Text>
                </Pressable>
              ) : null}
            </>
          ) : null}

          {!demo && listView === 'contacts' && chat.contacts.length ? (
            <>
              {groupMode ? <Section label={t('chat.selectMembers')} /> : null}
              {groupContactsByDept(visibleContacts).map((grp) => (
                <React.Fragment key={grp.dept || '__nodept__'}>
                  <Section label={grp.dept || t('chat.noDept')} />
                  {grp.members.map((m) => {
                    const picked = groupPick.has(m.username);
                    return (
                      <Pressable
                        key={m.username}
                        style={[styles.conv, picked && styles.convOn]}
                        onPress={() => {
                          if (groupMode) {
                            setGroupPick((s) => {
                              const n = new Set(s);
                              n.has(m.username) ? n.delete(m.username) : n.add(m.username);
                              return n;
                            });
                          } else {
                            startDm(m.username);
                          }
                        }}
                      >
                        <PresenceAvatar
                          name={m.display_name || m.username}
                          username={m.username}
                          presence={m.presence}
                          size={42}
                        />
                        <View style={{flex: 1, minWidth: 0}}>
                          <Text style={styles.convName} numberOfLines={1}>
                            {m.display_name || m.username}
                          </Text>
                          <View style={styles.contactMeta}>
                            <PresenceLabel presence={m.presence} />
                            <Text style={styles.convPreview} numberOfLines={1}>
                              {m.department || m.role_label || t('chat.colleague')}
                            </Text>
                          </View>
                        </View>
                        {groupMode && picked ? (
                          <Icon name="check" size={16} color={colors.brand} />
                        ) : null}
                      </Pressable>
                    );
                  })}
                </React.Fragment>
              ))}
            </>
          ) : null}

          {!demo &&
          listView === 'contacts' &&
          !chat.loading &&
          visibleContacts.length === 0 &&
          visibleContactGroups.length === 0 ? (
            <Text style={styles.empty}>
              {contactSearch.trim() ? t('chat.noContactResult') : t('chat.noContacts')}
            </Text>
          ) : null}

          {!demo && !chat.loading && allChans.length === 0 && chat.contacts.length === 0 ? (
            <Text style={styles.empty}>{t('chat.noChannel')}</Text>
          ) : null}
        </ScrollView>
      </View>

      <View style={styles.thread}>
        {curCh ? (
          <>
            {dragOver ? (
              <View style={styles.dropMask} pointerEvents="none">
                <Icon name="paperclip" size={26} color={colors.brand} />
                <Text style={styles.dropMaskText}>{t('chat.dropToSend')}</Text>
              </View>
            ) : null}
            <View style={styles.threadHead}>
              {curCh.type !== 'D' && !curCh.isBot ? (
                <GroupAvatar
                  channel={curCh}
                  directory={chat.contacts}
                  members={groupMembers}
                  size={34}
                />
              ) : (
                <Avatar name={gname(curCh)} username={curCh.peerUsername} size={34} />
              )}
              <View style={styles.threadIdentity}>
                <Text style={styles.threadName}>{gname(curCh)}</Text>
                {curCh.type === 'D' && !curCh.isBot ? (
                  <PresenceLabel presence={curCh.peerPresence} />
                ) : null}
              </View>
              {!curCh.isBot && curCh.type !== 'D' ? (
                <Pressable
                  style={styles.renameBtn}
                  hitSlop={6}
                  accessibilityRole="button"
                  accessibilityLabel={t('chat.groupManage')}
                  onPress={() => {
                    setMemberPick(new Set());
                    setGroupMembersOpen(true);
                  }}
                >
                  <Text style={styles.threadMoreText}>•••</Text>
                </Pressable>
              ) : null}
              <View style={{flex: 1}} />
              {!demo ? (
                <Pressable
                  style={styles.iconBtn}
                  accessibilityLabel={t('chat.searchCurrentChat')}
                  onPress={() => {
                    setSearchInitialScope('channel');
                    setSearchOpen(true);
                  }}
                >
                  <Icon name="search" size={18} color={colors.text2} />
                </Pressable>
              ) : null}
              {!curCh.isBot && curCh.peerStatus !== 'inactive' && (onCallChannel || onCall) ? (
                <Pressable
                  disabled={crossCompany}
                  style={[styles.iconBtn, crossCompany && styles.actionDisabled]}
                  {...(crossCompany ? {accessibilityLabel: t('chat.crossCompanyNoCall')} : {})}
                  {...(crossCompany && Platform.OS === 'web'
                    ? ({title: t('chat.crossCompanyNoCall')} as any)
                    : {})}
                  onPress={() => {
                    if (crossCompany) return;
                    if (onCallChannel && curCh.peerUsername)
                      onCallChannel(curCh.id, curCh.peerUsername, [curCh.peerUsername]);
                    else if (onCallChannel) setCallMembersOpen(true);
                    else if (curCh.peerUsername && onCall) {
                      onCall({username: curCh.peerUsername, display_name: curCh.name});
                    }
                  }}
                >
                  <Icon name="phone" size={18} color={colors.text2} />
                </Pressable>
              ) : null}
            </View>
            {announcement && !announcementIsRead ? (
              <Pressable
                accessibilityRole="button"
                accessibilityLabel={t('chat.groupAnnouncement')}
                style={styles.announcementBanner}
                onPress={openAnnouncement}
              >
                <View style={styles.announcementIcon}>
                  <Icon name="bell" size={16} color="#9a6700" />
                </View>
                {!announcementIsRead && !announcementIsOwner ? (
                  <View style={styles.announcementUnreadDot} />
                ) : null}
                <View style={styles.announcementBody}>
                  <View style={styles.announcementTitleRow}>
                    <Text style={styles.announcementBannerTitle}>
                      {t('chat.groupAnnouncement')}
                    </Text>
                    <Text style={styles.announcementMeta}>
                      {announcementIsOwner
                        ? t('chat.groupAnnouncementReadStats', {
                            read: Number((groupMembersQ.data as any)?.announcement_read_count || 0),
                            total: Number(
                              (groupMembersQ.data as any)?.announcement_member_count ||
                                groupMembers.length ||
                                0,
                            ),
                          })
                        : t(
                            announcementIsRead
                              ? 'chat.viewGroupAnnouncement'
                              : 'chat.newGroupAnnouncement',
                          )}
                    </Text>
                  </View>
                  <Text style={styles.announcementPreview} numberOfLines={1}>
                    {announcement}
                  </Text>
                </View>
                <Icon name="chevronRight" size={16} color={colors.muted} />
              </Pressable>
            ) : null}
            <View style={styles.msgsWrap}>
              <ScrollView
                ref={msgScrollRef}
                style={styles.msgs}
                contentContainerStyle={styles.msgsInner}
                onContentSizeChange={onMsgsContentSizeChange}
                onScroll={onMsgsScroll}
                onScrollBeginDrag={onMsgsScrollBeginDrag}
                onLayout={onMsgsLayout}
                scrollEventThrottle={64}
              >
                {!demo && posts.length ? (
                  <View style={styles.historyLoader}>
                    {liveMsgs.hasOlder ? (
                      <Pressable
                        accessibilityRole="button"
                        disabled={liveMsgs.loadingOlder}
                        style={styles.historyButton}
                        onPress={() => requestOlderRef.current()}
                      >
                        {liveMsgs.loadingOlder ? (
                          <ActivityIndicator color={colors.brand} size="small" />
                        ) : (
                          <Text
                            style={[
                              styles.historyButtonText,
                              liveMsgs.olderError && styles.historyErrorText,
                            ]}
                          >
                            {t(liveMsgs.olderError ? 'chat.loadEarlierFailed' : 'chat.loadEarlier')}
                          </Text>
                        )}
                      </Pressable>
                    ) : (
                      <Text style={styles.historyEndText}>{t('chat.historyStart')}</Text>
                    )}
                  </View>
                ) : null}
                {liveMsgs.loading ? (
                  <ActivityIndicator color={colors.brand} style={{marginTop: 30}} />
                ) : mainPosts.length === 0 ? (
                  <Text style={styles.empty}>{t('chat.startWith', {name: gname(curCh)})}</Text>
                ) : (
                  mainPosts.map((p, i) => {
                    const showDay =
                      p.at && (i === 0 || jstDayKey(p.at) !== jstDayKey(mainPosts[i - 1]?.at));
                    return (
                      <View
                        key={p.id}
                        nativeID={`chat-msg-${p.id}`}
                        onLayout={(event) => {
                          messageOffsetsRef.current[p.id] = event.nativeEvent.layout.y;
                        }}
                        style={searchAnchorId === p.id ? styles.searchTargetMessage : undefined}
                      >
                        {showDay ? <DayDivider at={p.at} /> : null}
                        <Bubble
                          p={p}
                          channelId={curCh.id}
                          channelName={gname(curCh)}
                          meName={user?.display_name || me}
                          meUsername={me}
                          translation={translations[p.id]}
                          transState={transState[p.id]}
                          onTranslate={(targetLocale?: Locale) =>
                            doTranslate(p.id, p.text, targetLocale)
                          }
                          onOpenTask={() => p.taskCard && openTaskCard(p.taskCard, p.id)}
                          onRedial={
                            crossCompany
                              ? undefined
                              : (record) =>
                                  onCallChannel?.(
                                    curCh.id,
                                    curCh.peerUsername,
                                    record.targetUsernames,
                                  )
                          }
                          onJoinCall={onJoinCall}
                          canDispatch={canDispatch}
                          dispatchCandidates={dispatchCandidates}
                          onOpen={openGallery}
                          onForward={p.delivery ? undefined : () => setForwardPost(p)}
                          onRecall={p.delivery ? undefined : () => setRecallPost(p)}
                          onReply={p.delivery ? undefined : () => setReplyTarget(p)}
                          onRetry={
                            p.delivery === 'failed' && p.retry
                              ? () => send.mutate(p.retry!)
                              : undefined
                          }
                          nameOf={nameOf}
                        />
                      </View>
                    );
                  })
                )}
              </ScrollView>
              <JumpToLatestButton
                visible={jumpToLatest.visible}
                pending={jumpToLatest.pending}
                onPress={jumpToLatest.onJump}
                label={t('chat.jumpToLatest')}
                pendingLabel={t('chat.jumpToLatestNew', {count: jumpToLatest.pending})}
              />
            </View>

            {pendingDisplay.length ? (
              <View style={styles.pendingBar}>
                <AttachmentList
                  items={pendingDisplay}
                  size={56}
                  onRemove={(a) => {
                    const id = a.file_id || a.id || '';
                    setPending((list) =>
                      list.filter((item) => item.fileId !== id && item.id !== id),
                    );
                    setPendingUploads((list) => list.filter((item) => item.id !== id));
                  }}
                  onCancel={cancelUpload}
                  onRetry={retryUpload}
                />
              </View>
            ) : null}

            {recording || voiceBusy ? (
              <View style={styles.voiceHint}>
                {voiceBusy ? (
                  <ActivityIndicator size="small" color={colors.brand} />
                ) : (
                  <View style={styles.recordingDot} />
                )}
                <Text style={styles.voiceHintText}>
                  {voiceBusy
                    ? voiceTranscribing
                      ? t('chat.transcribing')
                      : t('chat.voiceSending')
                    : t('chat.voiceChooseAction')}
                </Text>
                {recording ? (
                  <View style={styles.voiceHintActions}>
                    <Pressable
                      style={[styles.voiceActionBtn, styles.voiceActionPrimary]}
                      onPress={() => stopVoiceRecorder('send')}
                    >
                      <Icon name="send" size={14} color="#fff" />
                      <Text style={[styles.voiceActionText, styles.voiceActionTextPrimary]}>
                        {t('chat.voiceSendAction')}
                      </Text>
                    </Pressable>
                    <Pressable
                      style={styles.voiceActionBtn}
                      onPress={() => stopVoiceRecorder('text')}
                    >
                      <Icon name="mic" size={14} color={colors.text2} />
                      <Text style={styles.voiceActionText}>{t('chat.voiceTextAction')}</Text>
                    </Pressable>
                    <Pressable
                      style={styles.voiceActionBtn}
                      onPress={() => stopVoiceRecorder('cancel')}
                    >
                      <Icon name="close" size={14} color={colors.muted} />
                      <Text style={[styles.voiceActionText, {color: colors.muted}]}>
                        {t('chat.voiceCancelAction')}
                      </Text>
                    </Pressable>
                  </View>
                ) : null}
              </View>
            ) : null}
            {replyTarget ? (
              <View style={styles.replyBar}>
                <View style={styles.replyBarAccent} />
                <View style={{flex: 1, minWidth: 0}}>
                  <Text style={styles.replyBarWho} numberOfLines={1}>
                    {t('chat.replyingTo', {
                      name: replyTarget.me ? user?.display_name || me : replyTarget.who,
                    })}
                  </Text>
                  <Text style={styles.replyBarSnippet} numberOfLines={1}>
                    {replyTarget.text ||
                      (replyTarget.attachments?.length ? t('chat.quoteAttachment') : '')}
                  </Text>
                </View>
                <Pressable hitSlop={8} onPress={() => setReplyTarget(null)}>
                  <Icon name="close" size={16} color={colors.muted} />
                </Pressable>
              </View>
            ) : null}
            {uploadError ? (
              <View style={styles.uploadErrorBar}>
                <Text style={styles.uploadErrorText} numberOfLines={2}>
                  {uploadError}
                </Text>
                <Pressable hitSlop={8} onPress={() => setUploadError('')}>
                  <Icon name="close" size={16} color={colors.muted} />
                </Pressable>
              </View>
            ) : null}
            {emojiOpen ? (
              <View style={styles.emojiPanel}>
                {COMPOSER_EMOJIS.map((em) => (
                  <Pressable
                    key={em}
                    style={({pressed}) => [styles.emojiCell, pressed && styles.emojiCellOn]}
                    onPress={() => composerRef.current?.append(em)}
                  >
                    <Text style={styles.emojiChar}>{em}</Text>
                  </Pressable>
                ))}
              </View>
            ) : null}
            {shotOpen ? (
              <View style={styles.shotPanel}>
                {!desktopShellShot() ? (
                  <Pressable
                    style={styles.shotRow}
                    onPress={() => {
                      setShotOpen(false);
                      captureScreen(0);
                    }}
                  >
                    <Icon name="camera" size={18} color={colors.text2} />
                    <Text style={styles.shotTitle}>{t('chat.shotNow')}</Text>
                  </Pressable>
                ) : null}
                {desktopShellShot() ? (
                  <Pressable
                    style={styles.shotRow}
                    accessibilityRole="checkbox"
                    accessibilityState={{checked: shotHideWindow}}
                    onPress={toggleShotHideWindow}
                  >
                    <View style={styles.shotCheck}>
                      {shotHideWindow ? <Icon name="check" size={16} color={colors.red} /> : null}
                    </View>
                    <Text style={styles.shotTitle}>{t('chat.shotHideWindow')}</Text>
                  </Pressable>
                ) : (
                  <Pressable
                    style={styles.shotRow}
                    onPress={() => {
                      setShotOpen(false);
                      captureScreen(3);
                    }}
                  >
                    <Icon name="clock" size={18} color={colors.text2} />
                    <View style={{flex: 1, minWidth: 0}}>
                      <Text style={styles.shotTitle}>{t('chat.shotDelay')}</Text>
                      <Text style={styles.shotHint}>{t('chat.shotDelayHint')}</Text>
                    </View>
                  </Pressable>
                )}
              </View>
            ) : null}
            {shotCountdown > 0 ? (
              <View style={styles.shotCountBar}>
                <Text style={styles.shotCountText}>
                  {t('chat.shotCounting', {n: shotCountdown})}
                </Text>
              </View>
            ) : null}
            {mentionTrigger && mentionCandidates.length ? (
              <View style={styles.mentionPanel}>
                <ScrollView keyboardShouldPersistTaps="handled" style={styles.mentionList}>
                  {mentionCandidates.map((member) => (
                    <Pressable
                      key={member.username}
                      style={({pressed}) => [styles.mentionItem, pressed && styles.mentionItemOn]}
                      onPress={() => insertMention(member)}
                    >
                      <Avatar
                        name={member.display_name || member.username}
                        username={member.username}
                        imageUrl={member.username === 'jclaw' ? JCLAW_LOGO : undefined}
                        size={34}
                      />
                      <View style={styles.mentionItemBody}>
                        <Text style={styles.mentionItemName} numberOfLines={1}>
                          {member.display_name || member.username}
                        </Text>
                        <Text style={styles.mentionItemUsername} numberOfLines={1}>
                          @{member.username}
                        </Text>
                      </View>
                    </Pressable>
                  ))}
                </ScrollView>
              </View>
            ) : null}
            {isReadOnlyChatPeer(curCh.peerStatus) ? (
              <View style={styles.readOnlyComposer}>
                <Text style={styles.readOnlyText}>
                  {t(
                    curCh.peerStatus === 'cross_company'
                      ? 'chat.crossCompanyReadOnly'
                      : 'chat.historicalReadOnly',
                  )}
                </Text>
              </View>
            ) : (
              <View style={styles.composer}>
                <View style={styles.composerToolbar}>
                  <Pressable
                    style={[
                      styles.composerIcon,
                      emojiOpen && styles.composerIconOn,
                      recording && styles.sendOff,
                    ]}
                    accessibilityLabel={t('chat.emojiLabel')}
                    disabled={recording}
                    onPress={() => {
                      setShotOpen(false);
                      setEmojiOpen((v) => !v);
                    }}
                  >
                    <Text style={styles.composerGlyph}>{'☺'}</Text>
                  </Pressable>
                  <Pressable
                    style={styles.composerIcon}
                    accessibilityLabel={t('chat.actFile')}
                    onPress={attachFile}
                  >
                    <Icon name="paperclip" size={20} color={colors.text2} />
                  </Pressable>
                  {Platform.OS === 'web' ? (
                    <>
                      <Pressable
                        style={[
                          styles.composerIcon,
                          !desktopShellShot() && shotOpen && styles.composerIconOn,
                        ]}
                        accessibilityLabel={t('chat.actShot')}
                        onPress={() => {
                          setEmojiOpen(false);
                          if (desktopShellShot()) {
                            setShotOpen(false);
                            captureScreen(0);
                          } else {
                            setShotOpen((v) => !v);
                          }
                        }}
                      >
                        <Icon name="camera" size={20} color={colors.text2} />
                      </Pressable>
                      {desktopShellShot() ? (
                        <Pressable
                          style={[styles.shotMenuToggle, shotOpen && styles.composerIconOn]}
                          accessibilityLabel={t('chat.shotOptions')}
                          onPress={() => {
                            setEmojiOpen(false);
                            setShotOpen((v) => !v);
                          }}
                        >
                          <Icon name="chevronDown" size={14} color={colors.text2} />
                        </Pressable>
                      ) : null}
                    </>
                  ) : null}
                  <Pressable
                    style={[
                      styles.composerIcon,
                      recording && styles.composerIconOn,
                      voiceBusy && styles.sendOff,
                    ]}
                    accessibilityLabel={t('chat.actVoice')}
                    disabled={voiceBusy}
                    onPress={toggleVoice}
                  >
                    <Icon
                      name="mic"
                      size={20}
                      color={recording ? colors.red : voiceBusy ? colors.brand : colors.text2}
                    />
                  </Pressable>
                </View>
                <View style={styles.composerEditor}>
                  <ChatComposerInput
                    ref={composerRef}
                    placeholder={
                      recording
                        ? t('chat.voiceChooseAction')
                        : voiceBusy
                          ? voiceTranscribing
                            ? t('chat.transcribing')
                            : t('chat.voiceSending')
                          : t('chat.inputPlaceholder')
                    }
                    mentionEnabled={!!curCh && curCh.type !== 'D' && !curCh.isBot}
                    draftKey={cur}
                    drafts={chatDrafts}
                    onEmptyChange={setDraftEmpty}
                    onMentionTrigger={setMentionTrigger}
                    onSubmit={submit}
                  />
                  <Pressable
                    style={[styles.sendRound, sendDisabled && styles.sendRoundOff]}
                    accessibilityLabel={t('chat.send')}
                    disabled={sendDisabled}
                    onPress={submit}
                  >
                    <Icon name="arrowUp" size={18} color={sendDisabled ? colors.muted : '#fff'} />
                  </Pressable>
                </View>
              </View>
            )}
          </>
        ) : (
          <View style={styles.welcome}>
            <Icon name="message" size={30} color="#d4d4da" />
            <Text style={styles.welcomeText}>{t('chat.pickConv')}</Text>
          </View>
        )}
      </View>
      {searchOpen ? (
        <ChatSearchPanel
          initialScope={searchInitialScope}
          currentChannel={curCh ? {...curCh, name: gname(curCh)} : undefined}
          channels={searchableChannels.map((channel) => ({...channel, name: gname(channel)}))}
          contacts={chat.contacts}
          viewerUsername={me}
          globalSenders={globalSearchSenders}
          currentSenders={currentSearchSenders}
          selectedPostId={searchTarget?.postId}
          onClose={() => setSearchOpen(false)}
          onOpenResult={openSearchResult}
        />
      ) : null}
      {gallery ? (
        <Lightbox
          items={gallery.items}
          index={gallery.index}
          onIndexChange={(index) => setGallery((current) => (current ? {...current, index} : null))}
          onClose={() => setGallery(null)}
        />
      ) : null}
      {announcementDetailOpen && announcement ? (
        <Modal
          visible
          transparent
          animationType="fade"
          onRequestClose={() => setAnnouncementDetailOpen(false)}
        >
          <Pressable style={styles.renameBackdrop} onPress={() => setAnnouncementDetailOpen(false)}>
            <Pressable
              style={styles.announcementDetailSheet}
              onPress={(event) => (event as any).stopPropagation?.()}
            >
              <View style={styles.announcementDetailHead}>
                <View style={styles.announcementIcon}>
                  <Icon name="bell" size={17} color="#9a6700" />
                </View>
                <Text style={styles.announcementDetailTitle}>{t('chat.groupAnnouncement')}</Text>
                <Pressable
                  style={styles.iconBtn}
                  accessibilityLabel={t('common.close')}
                  onPress={() => setAnnouncementDetailOpen(false)}
                >
                  <Icon name="close" size={18} color={colors.text2} />
                </Pressable>
              </View>
              <ScrollView
                style={styles.announcementDetailScroll}
                contentContainerStyle={styles.announcementDetailContent}
              >
                <Text style={styles.announcementDetailText}>{announcement}</Text>
              </ScrollView>
              {announcementIsOwner ? (
                <Text style={styles.announcementDetailStats}>
                  {t('chat.groupAnnouncementReadStats', {
                    read: Number((groupMembersQ.data as any)?.announcement_read_count || 0),
                    total: Number(
                      (groupMembersQ.data as any)?.announcement_member_count ||
                        groupMembers.length ||
                        0,
                    ),
                  })}
                </Text>
              ) : null}
            </Pressable>
          </Pressable>
        </Modal>
      ) : null}
      {renaming ? (
        <Modal visible transparent animationType="fade" onRequestClose={() => setRenaming(null)}>
          <Pressable style={styles.renameBackdrop} onPress={() => setRenaming(null)}>
            <Pressable style={styles.renameSheet} onPress={(e) => (e as any).stopPropagation?.()}>
              <Text style={styles.renameTitle}>{t('chat.renameGroup')}</Text>
              <TextInput
                style={styles.renameInput}
                value={renaming.draft}
                onChangeText={(v) => setRenaming((r) => (r ? {...r, draft: v} : r))}
                placeholder={t('chat.renamePlaceholder')}
                placeholderTextColor={colors.muted}
                autoFocus
                onSubmitEditing={commitRename}
              />
              <View style={styles.renameFoot}>
                <Pressable style={styles.renameCancel} onPress={() => setRenaming(null)}>
                  <Text style={styles.renameCancelText}>{t('common.cancel')}</Text>
                </Pressable>
                <Pressable style={styles.renameSave} onPress={commitRename}>
                  <Text style={styles.renameSaveText}>{t('common.save')}</Text>
                </Pressable>
              </View>
            </Pressable>
          </Pressable>
        </Modal>
      ) : null}
      {groupMembersOpen && curCh ? (
        <GroupMembersModal
          channel={curCh}
          members={groupMembers}
          contacts={addableContacts}
          showCompanyTag={!!user?.can_view_all_companies}
          picked={memberPick}
          loading={groupMembersQ.isLoading}
          busy={addGroupMembers.isPending || removeGroupMembers.isPending || disbandGroup.isPending}
          isOwner={groupIsOwner}
          ownerUsername={groupOwnerUsername}
          announcement={String((groupMembersQ.data as any)?.announcement || '')}
          announcementBusy={updateAnnouncement.isPending}
          onSaveAnnouncement={(announcement) =>
            updateAnnouncement.mutate({channelId: curCh.id, announcement})
          }
          onViewAnnouncement={() => setAnnouncementDetailOpen(true)}
          onTogglePick={(username) =>
            setMemberPick((prev) => {
              const next = new Set(prev);
              next.has(username) ? next.delete(username) : next.add(username);
              return next;
            })
          }
          onAdd={submitAddMembers}
          onRemove={confirmRemoveMember}
          onDisband={confirmDisbandGroup}
          onRename={() => {
            setGroupMembersOpen(false);
            setRenaming({id: curCh.id, draft: gname(curCh)});
          }}
          onSearch={() => {
            setGroupMembersOpen(false);
            setSearchInitialScope('channel');
            setSearchOpen(true);
          }}
          onClose={() => {
            setGroupMembersOpen(false);
            setMemberPick(new Set());
          }}
        />
      ) : null}
      {curCh && curCh.type !== 'D' ? (
        <CallMemberPicker
          visible={callMembersOpen}
          members={activeGroupMembers}
          directory={chat.contacts}
          me={me}
          loading={groupMembersQ.isLoading}
          onClose={() => setCallMembersOpen(false)}
          onStart={(usernames) => {
            setCallMembersOpen(false);
            onCallChannel?.(curCh.id, undefined, usernames);
          }}
        />
      ) : null}
      {forwardPost ? (
        <ForwardModal
          groups={[...groups, ...chat.broadcasts]}
          contacts={chat.contacts}
          busy={forward.isPending}
          onPick={doForward}
          onClose={() => setForwardPost(null)}
        />
      ) : null}
      {recallPost ? (
        <Modal visible transparent animationType="fade" onRequestClose={() => setRecallPost(null)}>
          <Pressable style={styles.fwdBackdrop} onPress={() => setRecallPost(null)}>
            <Pressable style={styles.confirmSheet} onPress={(e) => (e as any).stopPropagation?.()}>
              <Text style={styles.confirmText}>{t('chat.recallConfirm')}</Text>
              <View style={styles.confirmFoot}>
                <Pressable style={styles.renameCancel} onPress={() => setRecallPost(null)}>
                  <Text style={styles.renameCancelText}>{t('common.cancel')}</Text>
                </Pressable>
                <Pressable
                  style={[styles.renameSave, {backgroundColor: colors.red}]}
                  disabled={recall.isPending}
                  onPress={() => doRecall(recallPost)}
                >
                  <Text style={styles.renameSaveText}>{t('chat.recall')}</Text>
                </Pressable>
              </View>
            </Pressable>
          </Pressable>
        </Modal>
      ) : null}
      {chatDialog ? (
        <Modal visible transparent animationType="fade" onRequestClose={() => setChatDialog(null)}>
          <Pressable style={styles.fwdBackdrop} onPress={() => setChatDialog(null)}>
            <Pressable style={styles.confirmSheet} onPress={(e) => (e as any).stopPropagation?.()}>
              <Text style={styles.confirmTitle}>{chatDialog.title}</Text>
              <Text style={styles.confirmText}>{chatDialog.message}</Text>
              <View style={styles.confirmFoot}>
                {chatDialog.onConfirm ? (
                  <Pressable style={styles.renameCancel} onPress={() => setChatDialog(null)}>
                    <Text style={styles.renameCancelText}>{t('common.cancel')}</Text>
                  </Pressable>
                ) : null}
                <Pressable
                  style={[styles.renameSave, chatDialog.destructive && styles.confirmDestructive]}
                  onPress={() => {
                    const action = chatDialog.onConfirm;
                    setChatDialog(null);
                    action?.();
                  }}
                >
                  <Text style={styles.renameSaveText}>
                    {chatDialog.confirmLabel || t('common.confirm')}
                  </Text>
                </Pressable>
              </View>
            </Pressable>
          </Pressable>
        </Modal>
      ) : null}
      {flash ? (
        <View style={styles.flash}>
          <Text style={styles.flashTxt}>{flash}</Text>
        </View>
      ) : null}
    </View>
  );
}
function GroupMembersModal({
  channel,
  members,
  contacts,
  picked,
  loading,
  busy,
  onTogglePick,
  onAdd,
  onRemove,
  onDisband,
  onRename,
  onSearch,
  onClose,
  isOwner,
  ownerUsername,
  announcement,
  announcementBusy,
  onSaveAnnouncement,
  onViewAnnouncement,
  showCompanyTag,
}: {
  channel: ChatChannelUI;
  members: Member[];
  contacts: Member[];
  showCompanyTag?: boolean;
  picked: Set<string>;
  loading: boolean;
  busy: boolean;
  onTogglePick: (username: string) => void;
  onAdd: () => void;
  onRemove: (username: string) => void;
  onDisband: () => void;
  onRename: () => void;
  onSearch: () => void;
  onClose: () => void;
  isOwner: boolean;
  ownerUsername: string;
  announcement: string;
  announcementBusy: boolean;
  onSaveAnnouncement: (announcement: string) => void;
  onViewAnnouncement: () => void;
}) {
  const {t} = useI18n();
  const count = members.length || channel.totalMembers || 0;
  const [mode, setMode] = useState<'view' | 'add' | 'remove'>('view');
  const [editingAnnouncement, setEditingAnnouncement] = useState(false);
  const [announcementDraft, setAnnouncementDraft] = useState(announcement);
  const owner = members.find(
    (member) => (member as any).is_owner || isSameUsername(member.username, ownerUsername),
  );
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.fwdBackdrop} onPress={onClose}>
        <Pressable style={styles.groupManageSheet} onPress={(e) => (e as any).stopPropagation?.()}>
          <View style={styles.groupManageHead}>
            <View style={{flex: 1, minWidth: 0}}>
              <Text style={styles.fwdTitle} numberOfLines={1}>
                {t('chat.groupManage')}
              </Text>
              <Text style={styles.groupManageSub}>{t('chat.memberCount', {count})}</Text>
              <Text style={styles.groupOwnerSummary} numberOfLines={1}>
                {t('chat.groupOwner')}:{' '}
                {owner?.display_name ||
                  owner?.username ||
                  ownerUsername ||
                  t('chat.groupOwnerUnset')}
              </Text>
            </View>
            {busy ? <ActivityIndicator size="small" color={colors.brand} /> : null}
            <Pressable
              hitSlop={8}
              accessibilityRole="button"
              accessibilityLabel={t('common.close')}
              onPress={onClose}
            >
              <Icon name="close" size={18} color={colors.muted} />
            </Pressable>
          </View>

          <ScrollView
            style={styles.groupManageList}
            contentContainerStyle={styles.groupManageListInner}
          >
            <Pressable
              style={styles.groupAnnouncement}
              onPress={() => {
                if (isOwner) {
                  setAnnouncementDraft(announcement);
                  setEditingAnnouncement(true);
                } else if (announcement) onViewAnnouncement();
              }}
            >
              <View style={styles.groupAnnouncementHead}>
                <Text style={styles.groupAnnouncementTitle}>{t('chat.groupAnnouncement')}</Text>
                {isOwner ? <Icon name="chevronRight" size={15} color={colors.muted} /> : null}
              </View>
              <Text style={styles.groupAnnouncementText} numberOfLines={3}>
                {announcement || t('chat.noGroupAnnouncement')}
              </Text>
            </Pressable>
            {loading ? (
              <ActivityIndicator color={colors.brand} style={{marginVertical: 18}} />
            ) : null}
            {!loading && members.length === 0 ? (
              <Text style={styles.empty}>{t('chat.noMembers')}</Text>
            ) : null}
            <View style={styles.groupMemberGrid}>
              {members.map((m) => {
                const active = isActiveChatContact(m);
                return (
                  <Pressable
                    key={m.username}
                    style={[styles.groupMemberTile, !active && styles.inactiveMemberTile]}
                    disabled={mode !== 'remove' || m.is_self || busy}
                    onPress={() => onRemove(m.username)}
                  >
                    <View>
                      <Avatar name={m.display_name || m.username} username={m.username} size={48} />
                      {(m as any).is_owner || isSameUsername(m.username, ownerUsername) ? (
                        <View style={styles.groupOwnerBadge}>
                          <Text style={styles.groupOwnerBadgeText}>{t('chat.groupOwner')}</Text>
                        </View>
                      ) : null}
                      {mode === 'remove' && !m.is_self ? (
                        <View style={styles.groupMemberRemoveMark}>
                          <Text style={styles.groupMemberRemoveMarkText}>−</Text>
                        </View>
                      ) : null}
                    </View>
                    <Text style={styles.groupMemberName} numberOfLines={1}>
                      {m.display_name || m.username}
                    </Text>
                    {!active ? (
                      <Text style={styles.inactiveMemberText}>{t('chat.formerColleague')}</Text>
                    ) : null}
                  </Pressable>
                );
              })}
              {isOwner ? (
                <Pressable
                  style={styles.groupActionTile}
                  disabled={busy}
                  onPress={() => setMode(mode === 'add' ? 'view' : 'add')}
                >
                  <View style={styles.groupActionIcon}>
                    <Icon name="plus" size={21} color={colors.text2} />
                  </View>
                  <Text style={styles.groupActionLabel}>{t('chat.addMembers')}</Text>
                </Pressable>
              ) : null}
              {isOwner ? (
                <Pressable
                  style={styles.groupActionTile}
                  disabled={busy}
                  onPress={() => setMode(mode === 'remove' ? 'view' : 'remove')}
                >
                  <View style={styles.groupActionIcon}>
                    <Text style={styles.groupActionMinus}>−</Text>
                  </View>
                  <Text style={styles.groupActionLabel}>{t('chat.removeMember')}</Text>
                </Pressable>
              ) : null}
            </View>
            {mode === 'add' ? (
              <View style={styles.groupCandidateGrid}>
                {contacts.length === 0 ? (
                  <Text style={styles.empty}>{t('chat.noAddableMembers')}</Text>
                ) : null}
                {contacts.map((m) => {
                  const username = m.username || '';
                  const isPicked = picked.has(username);
                  return (
                    <Pressable
                      key={username}
                      style={[styles.groupCandidateTile, isPicked && styles.groupCandidateOn]}
                      disabled={busy}
                      accessibilityRole="checkbox"
                      accessibilityState={{checked: isPicked, disabled: busy}}
                      onPress={() => username && onTogglePick(username)}
                    >
                      <Avatar name={m.display_name || username} username={username} size={38} />
                      <Text style={styles.groupMemberName} numberOfLines={1}>
                        {m.display_name || username}
                      </Text>

                      {showCompanyTag && m.company_name ? (
                        <Text style={styles.groupMemberCompany} numberOfLines={1}>
                          {m.company_name}
                        </Text>
                      ) : null}
                      <Icon
                        name={isPicked ? 'check' : 'plus'}
                        size={16}
                        color={isPicked ? colors.brand : colors.muted}
                      />
                    </Pressable>
                  );
                })}
              </View>
            ) : null}
          </ScrollView>
          <View style={styles.groupSettings}>
            {isOwner ? (
              <Pressable style={styles.groupSettingRow} disabled={busy} onPress={onRename}>
                <Text style={styles.groupSettingText}>{t('chat.renameGroup')}</Text>
                <Icon name="chevronRight" size={15} color={colors.muted} />
              </Pressable>
            ) : null}
            <Pressable style={styles.groupSettingRow} onPress={onSearch}>
              <Text style={styles.groupSettingText}>{t('chat.searchRecords')}</Text>
              <Icon name="chevronRight" size={15} color={colors.muted} />
            </Pressable>
          </View>
          {mode === 'add' && picked.size ? (
            <Pressable
              style={[styles.renameSave, (busy || picked.size === 0) && styles.sendOff]}
              disabled={busy || picked.size === 0}
              accessibilityRole="button"
              accessibilityLabel={t('chat.addSelected', {count: picked.size})}
              onPress={onAdd}
            >
              <Text style={styles.renameSaveText}>
                {t('chat.addSelected', {count: picked.size})}
              </Text>
            </Pressable>
          ) : null}
          {isOwner ? (
            <Pressable style={styles.groupDangerRow} disabled={busy} onPress={onDisband}>
              <Text style={styles.disbandText}>{t('chat.disbandGroup')}</Text>
            </Pressable>
          ) : null}
          {editingAnnouncement ? (
            <View style={styles.groupAnnouncementEditor}>
              <TextInput
                autoFocus
                multiline
                maxLength={1000}
                value={announcementDraft}
                onChangeText={setAnnouncementDraft}
                placeholder={t('chat.groupAnnouncementPlaceholder')}
                placeholderTextColor={colors.muted}
                style={styles.groupAnnouncementInput}
              />
              <View style={styles.renameFoot}>
                <Text style={styles.groupAnnouncementCount}>{announcementDraft.length}/1000</Text>
                <Pressable
                  style={styles.renameCancel}
                  onPress={() => setEditingAnnouncement(false)}
                >
                  <Text style={styles.renameCancelText}>{t('common.cancel')}</Text>
                </Pressable>
                <Pressable
                  style={styles.renameSave}
                  disabled={announcementBusy}
                  onPress={() => {
                    onSaveAnnouncement(announcementDraft.trim());
                    setEditingAnnouncement(false);
                  }}
                >
                  <Text style={styles.renameSaveText}>{t('common.save')}</Text>
                </Pressable>
              </View>
            </View>
          ) : null}
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function ForwardModal({
  groups,
  contacts,
  busy,
  onPick,
  onClose,
}: {
  groups: ChatChannelUI[];
  contacts: Member[];
  busy: boolean;
  onPick: (
    target: {
      channelId?: string;
      username?: string;
    },
    comment?: string,
  ) => void;
  onClose: () => void;
}) {
  const {t} = useI18n();
  const [tab, setTab] = useState<'group' | 'person'>('group');
  const [q, setQ] = useState('');
  const [comment, setComment] = useState('');
  const people = buildForwardPeople(contacts, q);
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.fwdBackdrop} onPress={onClose}>
        <Pressable style={styles.fwdSheet} onPress={(e) => (e as any).stopPropagation?.()}>
          <View style={styles.fwdHead}>
            <Text style={styles.fwdTitle}>{t('chat.pickForwardTarget')}</Text>
            <Pressable hitSlop={8} onPress={onClose}>
              <Icon name="close" size={16} color={colors.text2} />
            </Pressable>
          </View>
          <TextInput
            style={styles.fwdComment}
            value={comment}
            onChangeText={setComment}
            placeholder={t('chat.forwardComment')}
            placeholderTextColor={colors.muted}
          />
          <View style={styles.fwdTabs}>
            <Pressable
              style={[styles.fwdTab, tab === 'group' && styles.fwdTabOn]}
              onPress={() => setTab('group')}
            >
              <Text style={[styles.fwdTabTxt, tab === 'group' && styles.fwdTabTxtOn]}>
                {t('chat.forwardTabGroup')}
              </Text>
            </Pressable>
            <Pressable
              style={[styles.fwdTab, tab === 'person' && styles.fwdTabOn]}
              onPress={() => setTab('person')}
            >
              <Text style={[styles.fwdTabTxt, tab === 'person' && styles.fwdTabTxtOn]}>
                {t('chat.forwardTabPerson')}
              </Text>
            </Pressable>
          </View>
          {tab === 'person' ? (
            <TextInput
              style={styles.fwdSearch}
              value={q}
              onChangeText={setQ}
              placeholder={t('chat.forwardSearchPh')}
              placeholderTextColor={colors.muted}
            />
          ) : null}
          <ScrollView style={styles.fwdList} keyboardShouldPersistTaps="handled">
            {tab === 'group'
              ? groups.map((c) => (
                  <Pressable
                    key={c.id}
                    style={[styles.fwdRow, busy && {opacity: 0.5}]}
                    disabled={busy}
                    onPress={() => onPick({channelId: c.id}, comment.trim() || undefined)}
                  >
                    <View style={styles.fwdIcon}>
                      <Icon name="message" size={15} color={colors.brand} />
                    </View>
                    <Text style={styles.fwdRowTxt} numberOfLines={1}>
                      {c.name}
                    </Text>
                  </Pressable>
                ))
              : people.map((c) => (
                  <Pressable
                    key={c.username}
                    style={[styles.fwdRow, busy && {opacity: 0.5}]}
                    disabled={busy}
                    onPress={() => onPick({username: c.username}, comment.trim() || undefined)}
                  >
                    <Avatar name={c.display_name || c.username} username={c.username} size={26} />
                    <Text style={styles.fwdRowTxt} numberOfLines={1}>
                      {c.display_name || c.username}
                    </Text>
                  </Pressable>
                ))}
          </ScrollView>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function Section({label}: {label: string}) {
  return <Text style={styles.section}>{label}</Text>;
}
function fmtMsgClock(at: number): string {
  if (!at) return '';
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return '';
  try {
    return new Intl.DateTimeFormat('en-GB', {
      timeZone: 'Asia/Tokyo',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).format(d);
  } catch {
    const p = (n: number) => String(n).padStart(2, '0');
    return `${p(d.getHours())}:${p(d.getMinutes())}`;
  }
}
function fmtMsgTime(
  at: number,
  locale: Locale,
  t: (key: string, vars?: Record<string, string | number>) => string,
): string {
  const clock = fmtMsgClock(at);
  if (!clock) return '';
  const key = jstDayKey(at);
  const today = jstDayKey(Date.now());
  if (!key || key === today) return clock;
  if (key === jstDayKey(Date.now() - 86400000)) return `${t('day.yesterday')} ${clock}`;
  try {
    const sameYear = key.slice(0, 4) === today.slice(0, 4);
    const date = new Intl.DateTimeFormat(locale || undefined, {
      timeZone: 'Asia/Tokyo',
      ...(sameYear ? {} : {year: 'numeric' as const}),
      month: 'numeric',
      day: 'numeric',
    }).format(new Date(at));
    return `${date} ${clock}`;
  } catch {
    return `${key} ${clock}`;
  }
}
function fmtMsgTimeTitle(at: number, locale: Locale): string {
  if (!at) return '';
  try {
    return new Intl.DateTimeFormat(locale || undefined, {
      timeZone: 'Asia/Tokyo',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).format(new Date(at));
  } catch {
    return `${jstDayKey(at)} ${fmtMsgClock(at)}`.trim();
  }
}
function jstDayKey(at: number): string {
  if (!at) return '';
  try {
    return new Intl.DateTimeFormat('en-CA', {
      timeZone: 'Asia/Tokyo',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    }).format(new Date(at));
  } catch {
    return '';
  }
}
function DayDivider({at}: {at: number}) {
  const {t, locale} = useI18n();
  const key = jstDayKey(at);
  if (!key) return null;
  let label = '';
  if (key === jstDayKey(Date.now())) label = t('day.today');
  else if (key === jstDayKey(Date.now() - 86400000)) label = t('day.yesterday');
  else {
    try {
      label = new Date(at).toLocaleDateString(locale || undefined, {
        timeZone: 'Asia/Tokyo',
        year: 'numeric',
        month: 'long',
        day: 'numeric',
      });
    } catch {
      label = key;
    }
  }
  return (
    <View style={styles.dayDivider}>
      <Text style={styles.dayDividerText}>{label}</Text>
    </View>
  );
}
const BUBBLE_FN_PROPS = new Set([
  'onTranslate',
  'onOpenTask',
  'onRedial',
  'onJoinCall',
  'onOpen',
  'onForward',
  'onRecall',
  'onReply',
  'onRetry',
]);
function bubblePropsEqual(prev: Record<string, any>, next: Record<string, any>): boolean {
  const keys = new Set([...Object.keys(prev), ...Object.keys(next)]);
  for (const key of keys) {
    if (BUBBLE_FN_PROPS.has(key)) {
      if (!!prev[key] !== !!next[key]) return false;
      continue;
    }
    if (key === 'dispatchCandidates') {
      const a = prev[key] || [],
        b = next[key] || [];
      if (a.length !== b.length) return false;
      for (let i = 0; i < a.length; i++)
        if (a[i]?.id !== b[i]?.id || a[i]?.name !== b[i]?.name) return false;
      continue;
    }
    if (!Object.is(prev[key], next[key])) return false;
  }
  return true;
}
const Bubble = React.memo(BubbleImpl, bubblePropsEqual);
function BubbleImpl({
  p,
  channelId,
  channelName,
  meName,
  meUsername,
  translation,
  transState,
  onTranslate,
  onOpenTask,
  onRedial,
  onJoinCall,
  canDispatch,
  dispatchCandidates,
  onOpen,
  onForward,
  onRecall,
  onReply,
  onRetry,
  nameOf,
}: {
  p: ChatPostUI;
  channelId: string;
  channelName: string;
  meName: string;
  meUsername?: string;
  translation?: string;
  transState?: 'loading' | 'error';
  onTranslate: (targetLocale?: Locale) => void;
  onOpenTask: () => void;
  onRedial?: (record: ChatCallRecord) => void;
  onJoinCall?: (record: ChatCallRecord, room: string) => void;
  canDispatch?: boolean;
  dispatchCandidates?: {
    id: string;
    name: string;
  }[];
  onOpen: (item: LightboxItem) => void;
  onForward?: () => void;
  onRecall?: () => void;
  onReply?: () => void;
  onRetry?: () => void;
  nameOf: (u: string) => string;
}) {
  const {t, locale} = useI18n();
  const [menu, setMenu] = useState<{
    x: number;
    y: number;
    sheet?: boolean;
  } | null>(null);
  const [menuSize, setMenuSize] = useState<{
    width: number;
    height: number;
  } | null>(null);
  const menuViewport = useWindowDimensions();
  const voiceTranscribe = useTranscribe();
  const [voiceTranscript, setVoiceTranscript] = useState<{
    state: 'idle' | 'loading' | 'success' | 'empty' | 'error';
    text?: string;
  }>({state: 'idle'});
  if (p.taskCard) return <TaskCardBubble p={p} onOpenTask={onOpenTask} nameOf={nameOf} />;
  if (p.callRecord) {
    const initiatorUsername = p.callRecord.initiatorUsername;
    const initiatorName =
      p.callRecord.initiatorDisplayName || initiatorUsername || t('common.unknown_user');
    const mine = !!meUsername && initiatorUsername.toLowerCase() === meUsername.toLowerCase();
    return (
      <View style={[styles.bubbleRow, mine && styles.bubbleRowMe]}>
        <Avatar name={initiatorName} username={initiatorUsername} size={32} />
        <View style={styles.callRecordMessageWrap}>
          <View style={[styles.bubbleMeta, mine && styles.bubbleMetaMe]}>
            <Text selectable style={styles.bubbleWho}>
              {initiatorName}
            </Text>
            {p.at ? (
              <Text selectable style={styles.bubbleTime}>
                {fmtMsgTime(p.at, locale, t)}
              </Text>
            ) : null}
          </View>
          <CallRecordBubble
            record={p.callRecord}
            onRedial={onRedial}
            onJoinCall={onJoinCall}
            canDispatch={canDispatch}
            dispatchCandidates={dispatchCandidates}
            me={meUsername}
          />
        </View>
      </View>
    );
  }
  if (p.callSummary) {
    return (
      <CallSummaryBubble
        summary={p.callSummary}
        canDispatch={canDispatch}
        dispatchCandidates={dispatchCandidates}
        me={meUsername}
      />
    );
  }
  const avatarName = p.me ? meName || t('chat.me') : p.who || channelName;
  const openMenuAt = (x: number, y: number) => {
    setMenuSize(null);
    setMenu({x, y});
  };
  const handleCtx = (e: any) => {
    if (Platform.OS !== 'web') return;
    e?.preventDefault?.();
    e?.stopPropagation?.();
    const ev = e?.nativeEvent || e;
    ev?.preventDefault?.();
    ev?.stopPropagation?.();
    openMenuAt(
      typeof ev?.clientX === 'number' ? ev.clientX : 0,
      typeof ev?.clientY === 'number' ? ev.clientY : 0,
    );
  };
  const swallowContextMenu = (e: any) => {
    e?.preventDefault?.();
    e?.stopPropagation?.();
  };
  const closeMenuOnContextMenu = (e: any) => {
    swallowContextMenu(e);
    setMenu(null);
  };
  const runMenuAction = (fn?: () => void) => {
    setMenu(null);
    fn?.();
  };
  const openSheetMenu = () => setMenu({x: 0, y: 0, sheet: true});
  const writeClipboardText = (value: string) => {
    if (typeof navigator !== 'undefined' && navigator.clipboard)
      navigator.clipboard.writeText(value);
  };
  const copyAttachment = async (a: any) => {
    const url = a?.url || a?.downloadUrl || a?.thumbnailUrl || '';
    if (!url) return;
    if (isImageAttachment(a) && (await copyImageUrlToClipboardWeb(url))) return;
    writeClipboardText(url);
  };
  const copyText = () => {
    const body = (p.text || '').trim();
    if (body) writeClipboardText(p.text || '');
    else if (p.attachments?.length) void copyAttachment(p.attachments[0]);
    setMenu(null);
  };
  const bodyText = (p.text || '').replace(/[\u200B\uFEFF]/g, '').trim();
  const hasAttachments = (p.attachments?.length ?? 0) > 0;
  const mediaOnly = !bodyText && hasAttachments && !p.forwardedFromName && !p.replyTo;
  const audioAttachments = (p.attachments || []).filter(isAudioFile);
  const voiceOnly =
    mediaOnly && audioAttachments.length > 0 && audioAttachments.length === p.attachments?.length;
  const transcribeMessageVoice = async () => {
    const attachment = audioAttachments[0];
    if (!attachment || voiceTranscript.state === 'loading') return;
    const url =
      attachment.url ||
      attachment.downloadUrl ||
      attachment.thumbnailUrl ||
      chatAttachmentReadUrl(attachment.fileId);
    if (!url) {
      setVoiceTranscript({state: 'error'});
      return;
    }
    setVoiceTranscript({state: 'loading'});
    try {
      const downloaded = await downloadChatAttachment(
        {
          url,
          fileId: attachment.fileId,
          channelId,
          etag: attachment.etag,
          hash: attachment.hash,
          download: true,
        },
        {media: true},
      );
      const result = await voiceTranscribe.mutateAsync({
        blob: downloaded.blob,
        mime: audioAttachmentMimeType(attachment, downloaded.contentType || downloaded.blob.type),
        name: attachment.name || `voice.${attachment.extension || 'webm'}`,
      });
      const transcript = cleanVoiceTranscript(result?.text);
      setVoiceTranscript(transcript ? {state: 'success', text: transcript} : {state: 'empty'});
    } catch {
      setVoiceTranscript({state: 'error'});
    }
  };
  const voiceTranscriptView =
    voiceTranscript.state === 'idle' ? null : (
      <View style={styles.voiceTranscriptBox}>
        {voiceTranscript.state === 'loading' ? (
          <ActivityIndicator size="small" color={colors.brand} />
        ) : null}
        <Text
          selectable
          style={[
            styles.voiceTranscriptText,
            voiceTranscript.state === 'error' && styles.voiceTranscriptError,
          ]}
        >
          {voiceTranscript.state === 'loading'
            ? t('chat.transcribing')
            : voiceTranscript.state === 'success'
              ? voiceTranscript.text
              : voiceTranscript.state === 'empty'
                ? t('chat.voiceTranscriptEmpty')
                : t('chat.voiceTranscriptFailed')}
        </Text>
      </View>
    );
  const canRecall = p.me && !!onRecall && isRecallWithinWindow(p.at);
  const menuModal = menu ? (
    <Modal visible transparent animationType="none" onRequestClose={() => setMenu(null)}>
      <Pressable
        style={menu.sheet ? styles.msgSheetBackdrop : styles.ctxBackdrop}
        onPress={() => setMenu(null)}
        {...(Platform.OS === 'web' ? ({onContextMenu: closeMenuOnContextMenu} as any) : {})}
      >
        <Pressable
          {...(Platform.OS === 'web' ? ({onContextMenu: swallowContextMenu} as any) : {})}
          style={
            menu.sheet
              ? styles.msgSheet
              : [
                  styles.ctxMenu,
                  messageMenuPosition(menu, menuSize, menuViewport),
                  {maxHeight: Math.max(120, menuViewport.height - MESSAGE_MENU_EDGE_GAP * 2)},
                  menuSize ? null : styles.ctxMenuMeasuring,
                ]
          }
          onLayout={(e) => {
            if (menu.sheet) return;
            const {width, height} = e.nativeEvent.layout;
            if (
              width > 0 &&
              height > 0 &&
              (width !== menuSize?.width || height !== menuSize?.height)
            ) {
              setMenuSize({width, height});
            }
          }}
          onPress={(e) => (e as any).stopPropagation?.()}
        >
          <ScrollView style={styles.ctxScroll} showsVerticalScrollIndicator={false}>
            {p.text || p.attachments?.length ? (
              <Pressable style={styles.ctxItem} onPress={copyText}>
                <Text style={styles.ctxText}>{t('chat.copy')}</Text>
              </Pressable>
            ) : null}
            {onForward ? (
              <Pressable style={styles.ctxItem} onPress={() => runMenuAction(onForward)}>
                <Text style={styles.ctxText}>{t('chat.forward')}</Text>
              </Pressable>
            ) : null}
            {onReply ? (
              <Pressable style={styles.ctxItem} onPress={() => runMenuAction(onReply)}>
                <Text style={styles.ctxText}>{t('chat.reply')}</Text>
              </Pressable>
            ) : null}
            {canRecall ? (
              <Pressable style={styles.ctxItem} onPress={() => runMenuAction(onRecall)}>
                <Text style={[styles.ctxText, {color: colors.red}]}>{t('chat.recall')}</Text>
              </Pressable>
            ) : null}
            {audioAttachments.length ? (
              <Pressable
                style={[
                  styles.ctxItem,
                  voiceTranscript.state === 'loading' && styles.ctxItemDisabled,
                ]}
                disabled={voiceTranscript.state === 'loading'}
                onPress={() => runMenuAction(() => void transcribeMessageVoice())}
              >
                <Text style={styles.ctxText}>
                  {t(
                    voiceTranscript.state === 'loading' ? 'chat.transcribing' : 'chat.voiceToText',
                  )}
                </Text>
              </Pressable>
            ) : null}
            {bodyText ? (
              <>
                <View style={styles.ctxSeparator} />
                <Text style={styles.ctxLabel}>{t('chat.translate')}</Text>
                {TRANSLATION_TARGETS.map((target) => (
                  <Pressable
                    key={target.locale}
                    style={[styles.ctxItem, transState === 'loading' && styles.ctxItemDisabled]}
                    disabled={transState === 'loading'}
                    onPress={() => runMenuAction(() => onTranslate(target.locale))}
                  >
                    <Text style={styles.ctxText}>{t(target.labelKey)}</Text>
                  </Pressable>
                ))}
              </>
            ) : null}
            <View style={styles.ctxSeparator} />
            <Pressable style={styles.ctxItem} onPress={() => setMenu(null)}>
              <Text style={[styles.ctxText, {color: colors.muted}]}>{t('common.cancel')}</Text>
            </Pressable>
          </ScrollView>
        </Pressable>
      </Pressable>
    </Modal>
  ) : null;
  if (voiceOnly) {
    return (
      <View
        style={[styles.bubbleRow, p.me && styles.bubbleRowMe]}
        {...(Platform.OS === 'web'
          ? ({onContextMenu: handleCtx} as any)
          : {onLongPress: openSheetMenu})}
      >
        <Avatar name={avatarName} username={p.me ? meUsername : p.whoUsername} size={32} />
        <View style={[styles.voiceOnlyWrap, p.me && styles.voiceOnlyWrapMe]}>
          <View style={[styles.bubbleMeta, p.me && styles.bubbleMetaMe]}>
            {!p.me && p.who ? (
              <Text selectable style={styles.bubbleWho}>
                {p.who}
              </Text>
            ) : null}
            {p.at ? (
              <Text
                selectable
                style={styles.bubbleTime}
                {...(Platform.OS === 'web' ? ({title: fmtMsgTimeTitle(p.at, locale)} as any) : {})}
              >
                {fmtMsgTime(p.at, locale, t)}
              </Text>
            ) : null}
          </View>
          {audioAttachments.map((a, i) => (
            <Attachment
              key={i}
              a={a}
              channelId={channelId}
              me={p.me}
              onOpen={onOpen}
              onOpenMenu={Platform.OS === 'web' ? handleCtx : openSheetMenu}
            />
          ))}
          {voiceTranscriptView}
          {p.delivery ? (
            <Pressable
              style={styles.deliveryRow}
              disabled={p.delivery !== 'failed' || !onRetry}
              onPress={onRetry}
            >
              <Text style={[styles.deliveryText, p.delivery === 'failed' && styles.deliveryFailed]}>
                {p.delivery === 'failed'
                  ? t('chat.messageFailedRetry')
                  : p.delivery === 'pending'
                    ? t('chat.messageSending')
                    : t('chat.messageSent')}
              </Text>
            </Pressable>
          ) : null}
        </View>
        {menuModal}
      </View>
    );
  }
  return (
    <View
      style={[styles.bubbleRow, p.me && styles.bubbleRowMe]}
      {...(Platform.OS === 'web'
        ? ({onContextMenu: handleCtx} as any)
        : {onLongPress: openSheetMenu})}
    >
      <Avatar name={avatarName} username={p.me ? meUsername : p.whoUsername} size={32} />
      <View style={{maxWidth: '70%'}}>
        <View style={[styles.bubbleMeta, p.me && styles.bubbleMetaMe]}>
          {!p.me && p.who ? (
            <Text selectable style={styles.bubbleWho}>
              {p.who}
            </Text>
          ) : null}
          {p.at ? (
            <Text
              selectable
              style={styles.bubbleTime}
              {...(Platform.OS === 'web' ? ({title: fmtMsgTimeTitle(p.at, locale)} as any) : {})}
            >
              {fmtMsgTime(p.at, locale, t)}
            </Text>
          ) : null}
        </View>
        <View
          style={
            hasAttachments
              ? styles.bubbleMedia
              : [styles.bubble, p.me ? styles.bubbleOut : styles.bubbleIn]
          }
        >
          {p.forwardedFromName ? (
            <Text selectable style={styles.fwdTag}>
              {t('chat.forwardedFrom', {name: p.forwardedFromName})}
            </Text>
          ) : null}
          {p.replyTo ? (
            <View style={styles.quoteCard}>
              <Text style={styles.quoteWho} numberOfLines={1}>
                {p.replyTo.authorName || t('chat.quoteSomeone')}
              </Text>
              <Text style={styles.quoteSnippet} numberOfLines={2}>
                {p.replyTo.snippet}
              </Text>
            </View>
          ) : null}
          {bodyText ? (
            <View
              style={
                hasAttachments
                  ? [styles.bubble, p.me ? styles.bubbleOut : styles.bubbleIn]
                  : undefined
              }
            >
              <ChatMarkdown
                selectable
                style={styles.bubbleText}
                linkStyle={styles.bubbleLink}
                onOpenLink={openChatLink}
              >
                {bodyText}
              </ChatMarkdown>
            </View>
          ) : null}

          {p.messageCards?.map((card, i) => (
            <View
              key={`card-${i}`}
              style={[styles.msgCard, card.color ? {borderLeftColor: card.color} : null]}
            >
              {card.title ? (
                <Text selectable style={styles.msgCardTitle}>
                  {card.title}
                </Text>
              ) : null}
              {card.text ? (
                <ChatMarkdown
                  selectable
                  style={styles.msgCardText}
                  linkStyle={styles.bubbleLink}
                  onOpenLink={openChatLink}
                >
                  {card.text}
                </ChatMarkdown>
              ) : null}
              {card.footer ? (
                <Text selectable style={styles.msgCardFooter}>
                  {card.footer}
                </Text>
              ) : null}
            </View>
          ))}
          {p.attachments?.map((a, i) => (
            <Attachment
              key={i}
              a={a}
              channelId={channelId}
              me={p.me}
              embedded={false}
              onOpen={onOpen}
              onOpenMenu={Platform.OS === 'web' ? handleCtx : openSheetMenu}
            />
          ))}
          {voiceTranscriptView}
          {translation ? (
            <Text selectable style={styles.translation}>
              {t('chat.translatedPrefix', {text: translation})}
            </Text>
          ) : null}
          {transState === 'loading' ? (
            <Text selectable style={styles.translation}>
              {t('chat.translating')}
            </Text>
          ) : null}
          {transState === 'error' ? (
            <Text selectable style={[styles.translation, {color: colors.red}]}>
              {t('chat.translateFailed')}
            </Text>
          ) : null}
        </View>
        {p.delivery ? (
          <Pressable
            style={styles.deliveryRow}
            disabled={p.delivery !== 'failed' || !onRetry}
            onPress={onRetry}
          >
            <Text style={[styles.deliveryText, p.delivery === 'failed' && styles.deliveryFailed]}>
              {p.delivery === 'failed'
                ? t('chat.messageFailedRetry')
                : p.delivery === 'pending'
                  ? t('chat.messageSending')
                  : t('chat.messageSent')}
            </Text>
          </Pressable>
        ) : null}
      </View>
      {menuModal}
    </View>
  );
}
function callDurationLabel(seconds: number) {
  if (seconds < 60) return tt('calls.duration_seconds', {seconds});
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  return rest
    ? tt('calls.duration_minutes_seconds', {minutes, seconds: rest})
    : tt('calls.duration_minutes', {minutes});
}
function CallSummaryGenerating() {
  return (
    <View style={styles.callSummaryGenerating}>
      <View style={styles.callSummaryGeneratingIcon}>
        <ActivityIndicator size="small" color="#168647" />
      </View>
      <View style={styles.callSummaryGeneratingCopy}>
        <Text style={styles.callSummaryGeneratingTitle}>{tt('calls.summary_generating')}</Text>
        <Text style={styles.callSummaryGeneratingHint}>{tt('calls.summary_generating_hint')}</Text>
      </View>
      <View style={styles.callSummaryGeneratingDots}>
        <View style={styles.callSummaryGeneratingDot} />
        <View style={[styles.callSummaryGeneratingDot, {opacity: 0.65}]} />
        <View style={[styles.callSummaryGeneratingDot, {opacity: 0.35}]} />
      </View>
    </View>
  );
}
function CallRecordBubble({
  record,
  onRedial,
  onJoinCall,
  canDispatch,
  dispatchCandidates,
  me,
}: {
  record: ChatCallRecord;
  onRedial?: (record: ChatCallRecord) => void;
  onJoinCall?: (record: ChatCallRecord, room: string) => void;
  canDispatch?: boolean;
  dispatchCandidates?: {
    id: string;
    name: string;
  }[];
  me?: string;
}) {
  const {t} = useI18n();
  const [expanded, setExpanded] = useState(false);
  const activeCall = ['ringing', 'connected'].includes(record.status);
  const recordAnswered = hasCallAnswerEvidence({
    answeredUsernames: record.answeredUsernames,
    answeredAt: record.answeredAt,
  });
  const endedAtMs = Date.parse(record.endedAt || record.startedAt || '');
  const endedAgeMs = Number.isFinite(endedAtMs) ? Date.now() - endedAtMs : Number.POSITIVE_INFINITY;
  const recentEndedCall = endedAgeMs >= 0 && endedAgeMs < 30 * 60 * 1000;
  const settlingGraceCall = endedAgeMs >= 0 && endedAgeMs < 5 * 60 * 1000;
  const shouldHydrateRecentEnd =
    recentEndedCall && ['completed', 'cancelled', 'interrupted'].includes(record.status);
  const shouldPollSummary = activeCall || (shouldHydrateRecentEnd && !record.summary);
  const statusQuery = useQuery({
    queryKey: ['chat-call-authoritative-status', record.callSessionId, record.channelId],
    queryFn: () => getCallStatus(record.callSessionId, record.channelId),
    enabled: shouldPollSummary && !!record.callSessionId && !!record.channelId,
    staleTime: 2000,
    refetchInterval: (query) => (query.state.data?.terminal ? false : 3000),
  });
  const requestJoin = useMutation({
    mutationFn: () => requestCallJoin(record.callSessionId, record.channelId),
    onSuccess: async () => {
      await statusQuery.refetch();
    },
  });
  const detailQuery = useQuery({
    queryKey: ['chat-call-record-detail', record.callSessionId],
    queryFn: () => getCallDetail(record.callSessionId),
    enabled: shouldPollSummary || expanded,
    staleTime: 5000,
    refetchInterval: (query) => {
      const data: any = query.state.data;
      const current = data?.session || data?.call || data || {};
      const summaryStatus = String(
        current.summaryStatus ?? current.summary_status ?? data?.summary_status ?? '',
      ).toLowerCase();
      const recordingStatus = String(
        current.recordingStatus ?? current.recording_status ?? '',
      ).toLowerCase();
      const readySummary = adaptCallSummary(data?.call_summary ?? current.call_summary);
      const joined = current.joinedUsernames ?? current.joined_usernames;
      const callStatus = String(
        statusQuery.data?.status || current.status || record.status,
      ).toLowerCase();
      const answered =
        recordAnswered ||
        hasCallAnswerEvidence({
          answeredUsernames: Array.isArray(joined) ? joined : [],
          answeredAt: current.answeredAt ?? current.answered_at,
          statuses: [callStatus],
        });
      const callStillActive =
        statusQuery.data?.terminal !== true &&
        ['ringing', 'connected', 'answered'].includes(callStatus);
      const pipelineTerminal = isSummaryPipelineTerminal(summaryStatus, recordingStatus);
      const pipelineActive = isSummaryPipelineActive(summaryStatus, recordingStatus);
      const unansweredTerminal =
        !callStillActive &&
        !pipelineActive &&
        isUnansweredTerminalCall({
          status: callStatus,
          terminal: statusQuery.data?.terminal,
          answered,
        });
      if (unansweredTerminal) return false;
      return shouldPollSummary &&
        !readySummary &&
        !pipelineTerminal &&
        (callStillActive || answered || settlingGraceCall || pipelineActive)
        ? 4000
        : false;
    },
  });
  const rawDetail: any = detailQuery.data;
  const session: any = rawDetail?.session || rawDetail?.call || rawDetail || {};
  const joinedRaw = session.joinedUsernames ?? session.joined_usernames;
  const joined = mergeCallAnsweredUsernames(joinedRaw, record.answeredUsernames);
  const durationSeconds = Math.max(
    0,
    Number(session.duration_seconds ?? session.durationSeconds ?? record.durationSeconds) || 0,
  );
  const durationMsRaw = session.durationMs ?? session.duration_ms ?? record.durationMs;
  const durationMs =
    durationMsRaw == null || !Number.isFinite(Number(durationMsRaw))
      ? undefined
      : Math.max(0, Number(durationMsRaw));
  const answeredAt =
    String(session.answeredAt ?? session.answered_at ?? record.answeredAt ?? '') || undefined;
  const recordingNoteKey = callRecordRecordingNoteKey(
    session.recordingStatus ?? session.recording_status ?? record.recordingStatus,
    session.recordingStatusDetail ??
      session.recording_status_detail ??
      record.recordingStatusDetail,
  );
  const authoritative = statusQuery.data;
  const summary =
    adaptCallSummary(rawDetail?.call_summary ?? session.call_summary) || record.summary;
  const summaryStatus = String(
    session.summaryStatus ?? session.summary_status ?? rawDetail?.summary_status ?? '',
  ).toLowerCase();
  const recordingStatus = String(
    session.recordingStatus ?? session.recording_status ?? '',
  ).toLowerCase();
  const finalStatus = deriveCallRecordStatus({
    recordStatus: record.status,
    sessionStatus: session.status,
    authoritativeStatus: authoritative?.status,
    authoritativeTerminal: authoritative?.terminal,
    answered: hasCallAnswerEvidence({answeredUsernames: joined, answeredAt}),
    hasSummary: !!summary,
  });
  const hydrated = {
    ...record,
    status: finalStatus,
    durationSeconds,
    durationMs,
    answeredAt,
    answeredUsernames: joined,
    summary,
    summaryAvailable: !!summary || record.summaryAvailable,
  };
  const pipelineTerminal = isSummaryPipelineTerminal(summaryStatus, recordingStatus);
  const pipelineActive = isSummaryPipelineActive(summaryStatus, recordingStatus);
  const answerEvidence = hasCallAnswerEvidence({
    hasSummary: !!summary,
    answeredUsernames: hydrated.answeredUsernames,
    answeredAt: hydrated.answeredAt,
    statuses: [hydrated.status],
  });
  const provisionalEnd =
    ((settlingGraceCall && answerEvidence) || pipelineActive) &&
    !summary &&
    !pipelineTerminal &&
    ['cancelled', 'interrupted'].includes(hydrated.status);
  const statusKey = provisionalEnd
    ? 'calls.record_status_completed'
    : (
        {
          ringing: 'calls.record_status_ringing',
          connected: 'calls.record_status_connected',
          completed: 'calls.record_status_completed',
          missed: 'calls.record_status_missed',
          declined: 'calls.record_status_declined',
          cancelled: 'calls.record_status_cancelled',
          interrupted: 'calls.record_status_interrupted',
        } as const
      )[hydrated.status] || 'calls.record_status_completed';
  const status = t(statusKey);
  const bad = !provisionalEnd && ['missed', 'declined', 'interrupted'].includes(hydrated.status);
  const people = hydrated.participantUsernames.length || hydrated.targetUsernames.length + 1;
  const answered = answerEvidence;
  const summaryPending =
    !summary &&
    !pipelineTerminal &&
    (provisionalEnd || (hydrated.status === 'completed' && answered && recentEndedCall));
  const durationText = isSubSecondAnsweredCall({
    answered,
    durationSeconds: hydrated.durationSeconds,
    durationMs: hydrated.durationMs,
  })
    ? t('calls.duration_under_one_second')
    : callDurationLabel(hydrated.durationSeconds);
  const detail =
    hydrated.status === 'completed'
      ? t(answered ? 'calls.answered_duration' : 'calls.unanswered_duration', {
          duration: durationText,
        })
      : status;
  const recordingNote =
    hydrated.status === 'completed' && answered && !summary && recordingNoteKey
      ? t(recordingNoteKey)
      : '';
  const summaryCounts = summary?.sections
    .filter(
      (section) =>
        ['decision', 'todo', 'next_action'].includes(section.type) && section.items.length,
    )
    .map((section) =>
      t('calls.summary_section_count', {
        section: t(
          section.type === 'decision'
            ? 'calls.section_decision'
            : section.type === 'todo'
              ? 'calls.section_todo'
              : 'calls.section_next_action',
        ),
        count: section.items.length,
      }),
    )
    .join(' · ');
  const summaryPreview =
    summary?.overview ||
    summary?.sections.flatMap((section) => section.items).find((item) => item.content)?.content;
  const normalize = (value?: string) =>
    String(value || '')
      .replace(/^@+/, '')
      .trim()
      .toLowerCase();
  const isInitiator =
    authoritative?.is_initiator === true || normalize(me) === normalize(hydrated.initiatorUsername);
  const callActive =
    ['ringing', 'connected'].includes(hydrated.status) && authoritative?.terminal !== true;
  const waitingApproval =
    authoritative?.participant_state === 'requested' ||
    requestJoin.isPending ||
    requestJoin.data?.status === 'pending';
  return (
    <View style={styles.callRecordCard}>
      <View style={styles.callRecordBody}>
        <View style={styles.callRecordHead}>
          <View style={[styles.callRecordIcon, bad && styles.callRecordIconBad]}>
            <Icon name="phone" size={17} color={bad ? '#d92d20' : '#168647'} />
          </View>
          <View style={styles.callRecordHeading}>
            <Text style={styles.callRecordTitle}>{t('calls.voice_call')}</Text>
            <Text style={styles.callRecordMeta} numberOfLines={1}>
              {t('calls.initiated_people', {
                name: hydrated.initiatorDisplayName || hydrated.initiatorUsername,
                count: people,
              })}
            </Text>
          </View>
          <Text style={[styles.callRecordStatus, bad && styles.callRecordStatusBad]}>{detail}</Text>
        </View>
        {recordingNote ? (
          <Text style={styles.callRecordNote} testID="call-record-recording-note">
            {recordingNote}
          </Text>
        ) : null}
        {summary ? (
          <View style={[styles.callRecordSummary, expanded && styles.callRecordSummaryExpanded]}>
            {!expanded ? (
              <View style={styles.callRecordSummaryHead}>
                <Icon name="message" size={13} color="#64748b" />
                <Text style={styles.callRecordSummaryLabel}>{t('calls.call_summary')}</Text>
                {summaryCounts ? (
                  <Text style={styles.callRecordSummaryCounts}>{summaryCounts}</Text>
                ) : null}
              </View>
            ) : null}
            {!expanded && summaryPreview ? (
              <Text style={styles.callRecordSummaryPreview} numberOfLines={2}>
                {summaryPreview}
              </Text>
            ) : null}
            {expanded ? (
              <View style={styles.callRecordExpandedBody}>
                <CallSummaryBubble
                  summary={summary}
                  embedded
                  canDispatch={canDispatch}
                  dispatchCandidates={dispatchCandidates}
                  me={me}
                />
              </View>
            ) : null}
          </View>
        ) : summaryPending ? (
          <CallSummaryGenerating />
        ) : null}
        <View style={styles.callRecordActions}>
          {!callActive && isInitiator ? (
            <Pressable
              disabled={!onRedial}
              style={[styles.callRecordAction, !onRedial && styles.actionDisabled]}
              {...(!onRedial && Platform.OS === 'web'
                ? ({title: t('chat.crossCompanyNoCall')} as any)
                : {})}
              onPress={() => onRedial?.(hydrated)}
            >
              <Icon name="phone" size={14} color="#168647" />
              <Text style={styles.callRecordActionText}>{t('calls.redial')}</Text>
            </Pressable>
          ) : null}
          {callActive && authoritative?.can_rejoin ? (
            <Pressable
              style={styles.callRecordAction}
              onPress={() => onJoinCall?.(hydrated, authoritative.room || '')}
            >
              <Icon name="phone" size={14} color="#168647" />
              <Text style={styles.callRecordActionText}>
                {t(
                  authoritative.participant_state === 'left'
                    ? 'calls.rejoin'
                    : 'calls.return_to_call',
                )}
              </Text>
            </Pressable>
          ) : null}
          {callActive && authoritative?.can_request_join && !waitingApproval ? (
            <Pressable style={styles.callRecordAction} onPress={() => requestJoin.mutate()}>
              <Icon name="plus" size={14} color="#168647" />
              <Text style={styles.callRecordActionText}>{t('calls.request_join')}</Text>
            </Pressable>
          ) : null}
          {callActive && waitingApproval ? (
            <View style={styles.callRecordAction}>
              <ActivityIndicator size="small" color="#168647" />
              <Text style={styles.callRecordActionText}>{t('calls.waiting_approval')}</Text>
            </View>
          ) : null}
          {hydrated.summaryAvailable ? (
            <Pressable
              style={styles.callRecordAction}
              onPress={() => setExpanded((value) => !value)}
            >
              <Text style={styles.callRecordActionText}>
                {t(expanded ? 'calls.collapse_summary' : 'calls.view_summary')}
              </Text>
              <Icon name="chevronRight" size={14} color="#168647" />
            </Pressable>
          ) : null}
        </View>
        {requestJoin.isError ? (
          <Text style={styles.callRecordRequestError}>
            {requestJoin.error?.message || t('calls.request_join_failed')}
          </Text>
        ) : null}
      </View>
    </View>
  );
}
function isAudioFile(a: ChatAttachment): boolean {
  return isAudioAttachment(a);
}
function isVideoFile(a: ChatAttachment): boolean {
  if (isAudioFile(a)) return false;
  return (
    (a.mimeType || '').startsWith('video/') ||
    /\.(mp4|webm|mov|m4v|ogv|mkv)(\?|$)/.test(`${a.name || ''} ${a.url || ''}`.toLowerCase())
  );
}
function fileKindBadge(a: ChatAttachment): {
  label: string;
  color: string;
} {
  const s = `${a.name || ''} ${a.url || ''}`.toLowerCase();
  const m = a.mimeType || '';
  if (/\.pdf(\?|$)/.test(s) || m === 'application/pdf') return {label: 'PDF', color: '#e2483d'};
  if (/\.(docx?|rtf)(\?|$)/.test(s)) return {label: 'DOC', color: '#2b6cb0'};
  if (/\.(xlsx?|csv)(\?|$)/.test(s)) return {label: 'XLS', color: '#1e8e4e'};
  if (/\.(pptx?)(\?|$)/.test(s)) return {label: 'PPT', color: '#d35400'};
  if (/\.(zip|rar|7z|gz|tar)(\?|$)/.test(s)) return {label: 'ZIP', color: '#7b5cc0'};
  if (isAudioFile(a)) return {label: tt('chat.fileAudio'), color: '#0891b2'};
  const ext = (a.name || '').split('.').pop();
  return {
    label: ext && ext.length <= 4 ? ext.toUpperCase() : tt('chat.fileGeneric'),
    color: '#94a3b8',
  };
}
function VoiceMessageAttachment({
  a,
  channelId,
  view,
  me,
  onOpenMenu,
}: {
  a: ChatAttachment;
  channelId: string;
  view?: string;
  me?: boolean;
  onOpenMenu?: (e?: any) => void;
}) {
  const [playing, setPlaying] = useState(false);
  const [playbackState, setPlaybackState] = useState<'idle' | 'loading' | 'error'>('idle');
  const audioRef = useRef<any>(null);
  const playbackControllerRef = useRef<AbortController | null>(null);
  const playbackPromiseRef = useRef<Promise<ChatAttachmentPlaybackSource> | null>(null);
  const playbackObjectUrlRef = useRef('');
  const playbackFallbackRef = useRef('');
  const duration = voiceDurationLabel(a);
  const durationSeconds = Number(/(\d+)/.exec(duration)?.[1] || 0);
  const bubbleWidth = durationSeconds
    ? Math.min(220, Math.max(128, 124 + durationSeconds * 6))
    : 128;
  useEffect(
    () => () => {
      const audio = audioRef.current;
      if (audio) {
        audio.pause?.();
        audio.onended = null;
        audio.onerror = null;
      }
      playbackControllerRef.current?.abort();
      if (playbackObjectUrlRef.current) URL.revokeObjectURL(playbackObjectUrlRef.current);
      audioRef.current = null;
    },
    [],
  );
  const togglePlay = useCallback(async () => {
    if (!view || Platform.OS !== 'web') return;
    const audio = audioRef.current;
    if (!audio) return;
    if (playing) {
      audio.pause?.();
      setPlaying(false);
      return;
    }
    try {
      setPlaybackState('loading');
      if (!audio.src) {
        if (!playbackPromiseRef.current) {
          const controller = new AbortController();
          playbackControllerRef.current = controller;
          playbackPromiseRef.current = resolveChatAttachmentPlayback(
            {
              url: view,
              fileId: a.fileId,
              channelId,
              etag: a.etag,
              hash: a.hash,
            },
            controller.signal,
          );
        }
        const source = await playbackPromiseRef.current;
        if (source.blob) {
          playbackObjectUrlRef.current = URL.createObjectURL(source.blob);
          audio.src = playbackObjectUrlRef.current;
        } else {
          audio.src = source.url;
          playbackFallbackRef.current = source.fallbackUrl;
        }
      }
      await audio.play?.();
      setPlaying(true);
      setPlaybackState('idle');
    } catch {
      playbackPromiseRef.current = null;
      playbackControllerRef.current = null;
      if (playbackFallbackRef.current && audio.src !== playbackFallbackRef.current) {
        audio.src = playbackFallbackRef.current;
        playbackFallbackRef.current = '';
        try {
          await audio.play?.();
          setPlaying(true);
          setPlaybackState('idle');
          return;
        } catch {}
      }
      setPlaying(false);
      setPlaybackState('error');
    }
  }, [a.etag, a.fileId, a.hash, channelId, playing, view]);
  const menuHandlers = onOpenMenu
    ? Platform.OS === 'web'
      ? ({onContextMenu: onOpenMenu} as any)
      : {onLongPress: onOpenMenu, delayLongPress: 300}
    : {};
  return (
    <>
      {Platform.OS === 'web' && view
        ? React.createElement('audio', {
            ref: audioRef,
            preload: 'none',
            onEnded: () => setPlaying(false),
            onError: () => {
              setPlaying(false);
              setPlaybackState('error');
            },
            style: {display: 'none'},
          })
        : null}
      <Pressable
        style={[
          styles.voiceBubble,
          {width: bubbleWidth},
          me ? styles.voiceBubbleMe : styles.voiceBubbleIn,
        ]}
        onPress={togglePlay}
        disabled={!view}
        {...menuHandlers}
      >
        <View style={[styles.voiceBubbleIcon, me && styles.voiceBubbleIconMe]}>
          {playbackState === 'loading' ? (
            <ActivityIndicator size="small" color={me ? '#0f5f2a' : colors.text2} />
          ) : (
            <Icon
              name={playing ? 'play' : 'mic'}
              size={15}
              color={playbackState === 'error' ? colors.red : me ? '#0f5f2a' : colors.text2}
            />
          )}
        </View>
        <View style={styles.voiceWave}>
          {[8, 14, 20, 12, 17].map((height, index) => (
            <View
              key={index}
              style={[styles.voiceWaveBar, me && styles.voiceWaveBarMe, {height}]}
            />
          ))}
        </View>
        <Text style={[styles.voiceDuration, me && styles.voiceDurationMe]}>{duration || ' '}</Text>
      </Pressable>
      {playbackState === 'error' ? (
        <Text style={styles.voicePlaybackError}>{tt('chat.voicePlaybackFailed')}</Text>
      ) : null}
    </>
  );
}
function Attachment({
  a,
  channelId,
  me,
  embedded,
  onOpen,
  onOpenMenu,
}: {
  a: ChatAttachment;
  channelId: string;
  me?: boolean;
  embedded?: boolean;
  onOpen: (item: LightboxItem) => void;
  onOpenMenu?: (e?: any) => void;
}) {
  const [transferState, setTransferState] = useState<'idle' | 'loading' | 'error'>('idle');
  const [transferPhase, setTransferPhase] = useState<ChatAttachmentTransferPhase>('authorizing');
  const [transferProgress, setTransferProgress] = useState<TransferProgress>({
    loaded: 0,
    total: 0,
    bytesPerSecond: 0,
  });
  const [mediaSize, setMediaSize] = useState(() => fitChatImageSize(a.width, a.height));
  const preparedUrlRef = useRef('');
  const preparedBlobRef = useRef<Blob | null>(null);
  const transferControllerRef = useRef<AbortController | null>(null);
  const transferGenerationRef = useRef(0);
  const historicalReadUrl = chatAttachmentReadUrl(a.fileId);
  const view = a.url || a.downloadUrl || a.thumbnailUrl || historicalReadUrl;
  const download = a.downloadUrl || a.url || a.thumbnailUrl || historicalReadUrl;
  const menuHandlers = onOpenMenu
    ? Platform.OS === 'web'
      ? ({onContextMenu: onOpenMenu} as any)
      : {onLongPress: onOpenMenu, delayLongPress: 300}
    : {};
  useEffect(
    () => () => {
      transferGenerationRef.current += 1;
      transferControllerRef.current?.abort();
      if (preparedUrlRef.current) URL.revokeObjectURL(preparedUrlRef.current);
    },
    [],
  );
  const openFile = async () => {
    if (!view || transferState === 'loading') return;
    onOpen({
      url: preparedUrlRef.current || view,
      downloadUrl: download,
      name: a.name,
      mime: a.mimeType,
      kind: a.kind,
      fileId: a.fileId,
      channelId,
      etag: a.etag,
      hash: a.hash,
      sizeBytes: a.sizeBytes,
      thumbnailUrl: a.thumbnailUrl,
      prepared: !!preparedUrlRef.current,
      preparedBlob: preparedBlobRef.current || undefined,
    });
  };
  const cancelTransfer = (event?: any) => {
    event?.stopPropagation?.();
    transferGenerationRef.current += 1;
    transferControllerRef.current?.abort();
    transferControllerRef.current = null;
    setTransferState('idle');
    setTransferProgress({loaded: 0, total: 0, bytesPerSecond: 0});
  };
  const percent = Math.max(0, Math.min(100, transferProgress.percent || 0));
  const transferLabel = transferProgress.bytesPerSecond
    ? `${formatTransferSpeed(transferProgress.bytesPerSecond)} · ${Math.round(percent)}%`
    : transferProgress.loaded
      ? `${formatTransferBytes(transferProgress.loaded)} · ${Math.round(percent)}%`
      : tt('lightbox.measuringSpeed');
  const transferPhaseLabel = tt(`chat.attachmentTransfer.${transferPhase}`);
  if (isImageAttachment(a) && (a.thumbnailUrl || a.url || historicalReadUrl)) {
    return (
      <Pressable
        style={[styles.attachImagePressable, mediaSize]}
        onPress={openFile}
        {...menuHandlers}
      >
        <ChatAttachmentImage attachment={a} channelId={channelId} onSize={setMediaSize} />
        {transferState === 'loading' ? (
          <View style={styles.videoTransferOverlay}>
            <View
              style={[
                styles.videoTransferRing,
                {
                  background: `conic-gradient(#fff ${percent * 3.6}deg, rgba(255,255,255,0.24) 0deg)`,
                } as any,
              ]}
            >
              <View style={styles.videoTransferRingInner}>
                <Text style={styles.videoTransferPercent}>{Math.round(percent)}%</Text>
              </View>
            </View>
            <Text style={styles.videoTransferMeta}>{transferLabel}</Text>
            <Pressable
              accessibilityRole="button"
              accessibilityLabel={tt('common.cancel')}
              style={styles.videoTransferCancel}
              onPress={cancelTransfer}
              {...(Platform.OS === 'web' ? ({title: tt('common.cancel')} as any) : {})}
            >
              <Icon name="close" size={13} color="#fff" />
            </Pressable>
          </View>
        ) : transferState === 'error' ? (
          <View style={styles.videoTransferOverlay}>
            <Icon name="alertTriangle" size={18} color="#fff" />
            <Text style={styles.videoTransferMeta}>{tt('common.retry')}</Text>
          </View>
        ) : null}
      </Pressable>
    );
  }
  if (Platform.OS === 'web' && isAudioFile(a) && view) {
    return (
      <VoiceMessageAttachment
        a={a}
        channelId={channelId}
        view={view}
        me={me}
        onOpenMenu={onOpenMenu}
      />
    );
  }
  if (Platform.OS === 'web' && isVideoFile(a) && view) {
    return (
      <Pressable style={[styles.attachVideo, mediaSize]} onPress={openFile} {...menuHandlers}>
        <ChatVideoThumbnail attachment={a} channelId={channelId} onSize={setMediaSize} />
        {transferState === 'loading' ? (
          <View style={styles.videoTransferOverlay}>
            <View
              style={[
                styles.videoTransferRing,
                {
                  background: `conic-gradient(#fff ${percent * 3.6}deg, rgba(255,255,255,0.24) 0deg)`,
                } as any,
              ]}
            >
              <View style={styles.videoTransferRingInner}>
                <Text style={styles.videoTransferPercent}>{Math.round(percent)}%</Text>
              </View>
            </View>
            <Text style={styles.videoTransferMeta}>{transferLabel}</Text>
            <Pressable
              accessibilityRole="button"
              accessibilityLabel={tt('common.cancel')}
              style={styles.videoTransferCancel}
              onPress={cancelTransfer}
              {...(Platform.OS === 'web' ? ({title: tt('common.cancel')} as any) : {})}
            >
              <Icon name="close" size={13} color="#fff" />
            </Pressable>
          </View>
        ) : transferState === 'error' ? (
          <View style={styles.videoTransferOverlay}>
            <Icon name="alertTriangle" size={18} color="#fff" />
            <Text style={styles.videoTransferMeta}>{tt('common.retry')}</Text>
          </View>
        ) : (
          <View style={styles.playOverlay}>
            <Text style={styles.playIcon}>▶</Text>
          </View>
        )}
      </Pressable>
    );
  }
  const badge = fileKindBadge(a);
  return (
    <Pressable
      style={[styles.fileCard, embedded && styles.fileCardEmbedded]}
      onPress={openFile}
      {...menuHandlers}
    >
      <View style={[styles.fileBadge, {backgroundColor: badge.color}]}>
        <Text style={styles.fileBadgeText}>{badge.label}</Text>
      </View>
      <View style={{flex: 1, minWidth: 0}}>
        <Text style={styles.attachName} numberOfLines={1}>
          {a.name}
        </Text>
        <Text
          style={[styles.fileHint, transferState === 'error' && styles.fileHintError]}
          numberOfLines={1}
        >
          {transferState === 'loading'
            ? `${transferPhaseLabel} · ${transferLabel}`
            : transferState === 'error'
              ? tt('common.retry')
              : tt('chat.filePreviewSave')}
        </Text>
      </View>
      {transferState === 'loading' ? (
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={tt('common.cancel')}
          onPress={cancelTransfer}
          {...(Platform.OS === 'web' ? ({title: tt('common.cancel')} as any) : {})}
          style={[
            styles.fileTransferRing,
            {
              background: `conic-gradient(${colors.brand} ${percent * 3.6}deg, ${colors.border} 0deg)`,
            } as any,
          ]}
        >
          <View style={styles.fileTransferRingInner}>
            <Text style={styles.fileTransferPercent}>{Math.round(percent)}%</Text>
            <Icon name="close" size={10} color={colors.muted} />
          </View>
        </Pressable>
      ) : transferState === 'error' ? (
        <View style={styles.fileRetryIcon}>
          <Icon name="alertTriangle" size={15} color={colors.red} />
        </View>
      ) : (
        <Icon name="chevronRight" size={16} color={colors.muted} />
      )}
    </Pressable>
  );
}
function ChatVideoThumbnail({
  attachment,
  channelId,
  onSize,
}: {
  attachment: ChatAttachment;
  channelId: string;
  onSize: (size: {width: number; height: number}) => void;
}) {
  const [source, setSource] = useState('');
  const [fallbackToVideo, setFallbackToVideo] = useState(false);
  const [host, setHost] = useState<Element | null>(null);
  const [nearViewport, setNearViewport] = useState(false);
  const thumbnailUrl = chatAttachmentThumbnailUrl(attachment.fileId, attachment.thumbnailUrl);
  useEffect(() => {
    if (!host) return;
    if (typeof IntersectionObserver === 'undefined') {
      setNearViewport(true);
      return;
    }
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          setNearViewport(true);
          observer.disconnect();
        }
      },
      {rootMargin: '320px 0px'},
    );
    observer.observe(host);
    return () => observer.disconnect();
  }, [host]);
  useEffect(() => {
    setSource('');
    setFallbackToVideo(false);
    if (!nearViewport || !thumbnailUrl) {
      if (nearViewport && !thumbnailUrl) setFallbackToVideo(true);
      return;
    }
    const controller = new AbortController();
    let objectUrl = '';
    downloadChatAttachment(
      {
        url: thumbnailUrl,
        fileId: attachment.fileId,
        channelId,
        etag: attachment.etag,
        hash: attachment.hash,
        variant: 'thumbnail',
      },
      {signal: controller.signal},
    )
      .then((result) => {
        objectUrl = URL.createObjectURL(result.blob);
        setSource(objectUrl);
      })
      .catch((error) => {
        if ((error as any)?.name !== 'AbortError') setFallbackToVideo(true);
      });
    return () => {
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [nearViewport, thumbnailUrl, attachment.fileId, attachment.etag, attachment.hash, channelId]);
  return (
    <View ref={setHost as any} style={styles.attachVideoPreviewHost}>
      {source ? (
        <Image
          source={{uri: source}}
          style={styles.attachVideoThumb}
          resizeMode="contain"
          onLoad={(event) => {
            const loaded = (event as any)?.nativeEvent?.source;
            const target = (event as any)?.currentTarget;
            onSize(
              fitChatImageSize(
                loaded?.width || target?.naturalWidth,
                loaded?.height || target?.naturalHeight,
              ),
            );
          }}
        />
      ) : fallbackToVideo && nearViewport ? (
        <ChatVideoMetadataFrame attachment={attachment} channelId={channelId} onSize={onSize} />
      ) : (
        <View style={styles.attachVideoPlaceholder}>
          <ActivityIndicator size="small" color={colors.muted} />
        </View>
      )}
    </View>
  );
}
function ChatVideoMetadataFrame({
  attachment,
  channelId,
  onSize,
}: {
  attachment: ChatAttachment;
  channelId: string;
  onSize: (size: {width: number; height: number}) => void;
}) {
  const [source, setSource] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    let objectUrl = '';
    resolveChatAttachmentPlayback(
      {
        url: attachment.url || attachment.downloadUrl || chatAttachmentReadUrl(attachment.fileId),
        fileId: attachment.fileId,
        channelId,
        etag: attachment.etag,
        hash: attachment.hash,
      },
      controller.signal,
    )
      .then((result) => {
        if (result.blob) objectUrl = URL.createObjectURL(result.blob);
        setSource(objectUrl || result.url || result.fallbackUrl);
      })
      .catch(() => setSource(''));
    return () => {
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [
    attachment.url,
    attachment.downloadUrl,
    attachment.fileId,
    attachment.etag,
    attachment.hash,
    channelId,
  ]);
  if (!source)
    return (
      <View style={styles.attachVideoPlaceholder}>
        <ActivityIndicator size="small" color={colors.muted} />
      </View>
    );
  return React.createElement('video', {
    src: source,
    muted: true,
    playsInline: true,
    preload: 'metadata',
    style: {width: '100%', height: '100%', display: 'block', objectFit: 'contain'},
    onLoadedMetadata: (event: React.SyntheticEvent<HTMLVideoElement>) => {
      const video = event.currentTarget;
      onSize(fitChatImageSize(video.videoWidth, video.videoHeight));
      const target = Number.isFinite(video.duration) && video.duration > 1 ? 1 : 0.01;
      try {
        video.currentTime = target;
      } catch {}
    },
  });
}
function ChatAttachmentImage({
  attachment,
  channelId,
  onSize,
}: {
  attachment: ChatAttachment;
  channelId: string;
  onSize?: (size: {width: number; height: number}) => void;
}) {
  const [size, setSize] = useState(() => fitChatImageSize(attachment.width, attachment.height));
  const rawSource =
    attachment.thumbnailUrl || attachment.url || chatAttachmentReadUrl(attachment.fileId);
  const cacheBacked = Platform.OS === 'web' && !!rawSource && !!attachment.fileId;
  const [source, setSource] = useState(cacheBacked ? '' : rawSource);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setSize(fitChatImageSize(attachment.width, attachment.height));
  }, [attachment.width, attachment.height]);
  useEffect(() => {
    setFailed(false);
    if (!cacheBacked) {
      setSource(rawSource);
      return;
    }
    setSource('');
    const controller = new AbortController();
    let objectUrl = '';
    downloadChatAttachment(
      {
        url: rawSource,
        fileId: attachment.fileId,
        channelId,
        etag: attachment.etag,
        hash: attachment.hash,
        variant: attachment.thumbnailUrl ? 'thumbnail' : undefined,
      },
      {signal: controller.signal},
    )
      .then((result) => {
        objectUrl = URL.createObjectURL(result.blob);
        setSource(objectUrl);
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      });
    return () => {
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [rawSource, attachment.fileId, attachment.etag, attachment.hash, channelId, cacheBacked]);
  if (failed) {
    return (
      <View style={[styles.attachImage, size, styles.attachImageLoading]}>
        <Icon name="alertTriangle" size={20} color={colors.muted} />
        <Text style={styles.attachImageFailedText}>{tt('chat.imageLoadFailedTap')}</Text>
      </View>
    );
  }
  if (!source) {
    return (
      <View style={[styles.attachImage, size, styles.attachImageLoading]}>
        <ActivityIndicator size="small" color={colors.brand} />
      </View>
    );
  }
  return (
    <Image
      source={{uri: source}}
      style={[styles.attachImage, size]}
      resizeMode="contain"
      onError={() => setFailed(true)}
      onLoad={(event) => {
        const source = (event as any)?.nativeEvent?.source;
        const target = (event as any)?.currentTarget;
        const next = fitChatImageSize(
          source?.width || target?.naturalWidth,
          source?.height || target?.naturalHeight,
        );
        setSize((current) =>
          current.width === next.width && current.height === next.height ? current : next,
        );
        onSize?.(next);
      }}
    />
  );
}
function TaskCardBubble({
  p,
  onOpenTask,
  nameOf,
}: {
  p: ChatPostUI;
  onOpenTask: () => void;
  nameOf: (u: string) => string;
}) {
  const {t, locale} = useI18n();
  const card = p.taskCard!;
  const resolved = card.state === 'resolved';
  return (
    <View style={styles.bubbleRow}>
      <Avatar name="JClaw" imageUrl={JCLAW_LOGO} size={32} />
      <View style={[styles.taskCard, resolved && styles.taskCardResolved]}>
        <View style={styles.taskCardHead}>
          <Text selectable style={styles.taskCardLabel}>
            {taskCardPhaseLabel(card.phase)}
          </Text>
          {resolved ? (
            <Text selectable style={styles.taskCardPill}>
              {t('chat.taskResolved')}
            </Text>
          ) : null}
        </View>
        {card.title ? (
          <DynamicText selectable value={card.title} locale={locale} style={styles.taskCardTitle} />
        ) : null}
        {card.owner ? (
          <Text selectable style={styles.taskCardMeta}>
            {t('chat.taskOwner', {name: nameOf(card.owner)})}
          </Text>
        ) : null}
        {card.canAct && card.taskId ? (
          <Pressable style={styles.taskCardBtn} onPress={onOpenTask}>
            <Text style={styles.taskCardBtnText}>{t('chat.openTask')}</Text>
          </Pressable>
        ) : (
          <Text selectable style={styles.taskCardTip}>
            {resolved ? t('chat.reminderResolved') : t('chat.taskActorOnly')}
          </Text>
        )}
      </View>
    </View>
  );
}
function GroupAvatar({
  channel,
  directory,
  members,
  size = 42,
}: {
  channel: ChatChannelUI;
  directory: Member[];
  members?: Member[];
  size?: number;
}) {
  const directoryByUsername = new Map(
    directory.map((member) => [member.username.toLowerCase(), member]),
  );
  const resolved = (
    members?.length
      ? members
      : (channel.memberUsernames || []).map(
          (username) => directoryByUsername.get(username.toLowerCase()) || {username},
        )
  )
    .filter((member, index, list) => {
      const username = String(member.username || '').toLowerCase();
      return (
        !!username &&
        list.findIndex((item) => String(item.username || '').toLowerCase() === username) === index
      );
    })
    .slice(0, 4);
  if (resolved.length < 2)
    return <Avatar name={channel.name || '#'} username={resolved[0]?.username} size={size} />;
  const cellSize = Math.floor((size - 6) / 2);
  return (
    <View style={[styles.groupAvatar, {width: size, height: size}]}>
      {resolved.map((member) => (
        <Avatar
          key={member.username}
          name={member.display_name || member.username}
          username={member.username}
          size={cellSize}
        />
      ))}
    </View>
  );
}
function Row({
  c,
  directory,
  members,
  summary,
  currentUsername,
  on,
  onPress,
}: {
  c: ChatChannelUI;
  directory: Member[];
  members?: Member[];
  summary?: ConversationSummary | null;
  currentUsername?: string;
  on: boolean;
  onPress: () => void;
}) {
  const {t, locale} = useI18n();
  const senderUsername = String(summary?.senderUsername || '').toLowerCase();
  const senderMember = directory.find((member) => member.username.toLowerCase() === senderUsername);
  const sender =
    senderUsername && senderUsername === String(currentUsername || '').toLowerCase()
      ? t('chat.me')
      : senderMember?.display_name || summary?.senderName || summary?.senderUsername || '';
  const content =
    summary?.message ||
    (summary?.attachmentName
      ? `${t('chat.attach')}：${summary.attachmentName}`
      : summary
        ? t('chat.attach')
        : '');
  const preview = content ? (sender ? `${sender}：${content}` : content) : c.preview;
  const time = summary?.createAt || c.time || 0;
  return (
    <Pressable onPress={onPress} style={[styles.conv, on && styles.convOn]}>
      {c.type === 'D' && !c.isBot ? (
        <PresenceAvatar
          name={c.name}
          username={c.peerUsername}
          presence={c.peerPresence}
          size={42}
        />
      ) : c.isBot ? (
        <Avatar name={c.name} size={42} />
      ) : (
        <GroupAvatar channel={c} directory={directory} members={members} size={42} />
      )}
      <View style={{flex: 1, minWidth: 0}}>
        <View style={styles.convTop}>
          <Text style={styles.convName} numberOfLines={1}>
            {c.name}
          </Text>
          {c.peerStatus === 'inactive' ? (
            <Text style={styles.formerBadge}>{t('chat.formerColleague')}</Text>
          ) : null}
          {time ? <Text style={styles.convTime}>{fmtMsgTime(time, locale, t)}</Text> : null}
        </View>
        {preview ? (
          <Text style={styles.convPreview} numberOfLines={1}>
            {preview}
          </Text>
        ) : null}
      </View>
      {c.mention > 0 ? (
        <View style={[styles.badge, styles.mention]}>
          <Text style={styles.badgeText}>@{c.mention}</Text>
        </View>
      ) : c.unread > 0 ? (
        <View style={styles.badge}>
          <Text style={styles.badgeText}>{c.unread}</Text>
        </View>
      ) : null}
    </Pressable>
  );
}
const styles = StyleSheet.create({
  root: {flex: 1, flexDirection: 'row', position: 'relative'},
  list: {
    width: 300,
    borderRightWidth: StyleSheet.hairlineWidth,
    borderRightColor: colors.border,
    backgroundColor: colors.surface,
  },
  listHead: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 18,
    paddingTop: 16,
    paddingBottom: 10,
  },
  title: {fontSize: 18, fontWeight: typography.weight.bold, color: colors.text},
  demoTag: {fontSize: 11, color: colors.muted},
  newGroupBtn: {
    width: 28,
    height: 28,
    borderRadius: 14,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  listTabs: {
    height: 38,
    marginHorizontal: 14,
    marginBottom: 8,
    padding: 3,
    flexDirection: 'row',
    borderRadius: 6,
    backgroundColor: colors.surface2,
  },
  listTab: {flex: 1, alignItems: 'center', justifyContent: 'center', borderRadius: 4},
  listTabOn: {backgroundColor: colors.surface},
  listTabText: {fontSize: 12.5, color: colors.muted},
  listTabTextOn: {color: colors.text, fontWeight: typography.weight.medium},
  contactSearchWrap: {
    height: 38,
    marginHorizontal: 14,
    marginBottom: 7,
    paddingHorizontal: 10,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    borderRadius: 6,
    backgroundColor: colors.surface2,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  contactSearchInput: {
    flex: 1,
    height: 36,
    minWidth: 0,
    paddingTop: 0,
    paddingBottom: 0,
    fontSize: 13,
    lineHeight: 20,
    color: colors.text,
    textAlignVertical: 'center' as const,
  },
  groupBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 16,
    paddingVertical: 8,
    backgroundColor: colors.surface2,
  },
  groupHint: {flex: 1, fontSize: 12, color: colors.text2},
  groupGo: {
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 6,
  },
  groupGoText: {color: '#fff', fontSize: 12, fontWeight: typography.weight.medium},
  section: {
    fontSize: 11,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    paddingHorizontal: 16,
    paddingTop: 12,
    paddingBottom: 4,
  },
  historicalSection: {
    minHeight: 38,
    paddingHorizontal: 16,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
  },
  historicalSectionText: {
    flex: 1,
    fontSize: 11.5,
    color: colors.muted,
    fontWeight: typography.weight.bold,
  },
  historicalSectionCount: {fontSize: 11, color: colors.muted},
  formerBadge: {
    fontSize: 10,
    color: '#9a6700',
    backgroundColor: '#fff7d6',
    borderRadius: 4,
    paddingHorizontal: 5,
    paddingVertical: 1,
  },
  conv: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    paddingHorizontal: 14,
    paddingVertical: 10,
  },
  convOn: {backgroundColor: colors.surface2},
  convTop: {flexDirection: 'row', alignItems: 'center', gap: 5},
  convName: {flex: 1, fontSize: 14, fontWeight: typography.weight.medium, color: colors.text},
  convTime: {fontSize: 10.5, color: colors.muted},
  convPreview: {fontSize: 12.5, color: colors.muted, marginTop: 2},
  contactMeta: {flexDirection: 'row', alignItems: 'center', gap: 6, minWidth: 0},
  presenceDot: {
    position: 'absolute' as any,
    right: -1,
    bottom: -1,
    borderWidth: 2,
    borderColor: colors.surface,
  },
  presenceText: {fontSize: 11, color: colors.muted},
  presenceTextOnline: {color: '#168647'},
  groupAvatar: {
    padding: 2,
    gap: 2,
    borderRadius: radii.avatar,
    backgroundColor: '#e7eaed',
    flexDirection: 'row',
    flexWrap: 'wrap',
    alignContent: 'center',
    justifyContent: 'center',
    overflow: 'hidden',
  },
  badge: {
    minWidth: 18,
    height: 18,
    borderRadius: 9,
    backgroundColor: colors.muted,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 5,
  },
  mention: {backgroundColor: colors.brand},
  badgeText: {color: '#fff', fontSize: 11, fontWeight: typography.weight.bold},
  thread: {flex: 1, backgroundColor: wechat.bg, minWidth: 0},
  dropMask: {
    position: 'absolute' as any,
    top: 0,
    left: 0,
    right: 0,
    bottom: 0,
    zIndex: 40,
    alignItems: 'center',
    justifyContent: 'center',
    gap: 10,
    backgroundColor: 'rgba(22,163,74,0.08)',
    borderWidth: 2,
    borderColor: colors.brand,
    borderStyle: 'dashed',
  },
  dropMaskText: {fontSize: 14, color: colors.brand, fontWeight: typography.weight.bold},
  threadHead: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 20,
    paddingVertical: 11,
    backgroundColor: colors.surface,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  announcementBanner: {
    minHeight: 58,
    paddingHorizontal: 18,
    paddingVertical: 9,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    backgroundColor: '#fffaf0',
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: '#ead9b7',
  },
  announcementIcon: {
    width: 30,
    height: 30,
    borderRadius: 6,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#fff0c7',
  },
  announcementUnreadDot: {
    position: 'absolute' as any,
    left: 42,
    top: 10,
    width: 8,
    height: 8,
    borderRadius: 4,
    backgroundColor: '#e5484d',
    borderWidth: 1.5,
    borderColor: '#fffaf0',
  },
  announcementBody: {flex: 1, minWidth: 0},
  announcementTitleRow: {flexDirection: 'row', alignItems: 'center', gap: 8},
  announcementBannerTitle: {
    fontSize: 13.5,
    fontWeight: typography.weight.medium,
    color: colors.text,
  },
  announcementMeta: {fontSize: 11.5, color: '#9a6700'},
  announcementPreview: {marginTop: 2, fontSize: 12.5, lineHeight: 18, color: colors.text2},
  announcementDetailSheet: {
    width: 480,
    maxWidth: '100%',
    maxHeight: '72%',
    backgroundColor: colors.surface,
    borderRadius: 8,
    overflow: 'hidden',
  },
  announcementDetailHead: {
    height: 58,
    paddingHorizontal: 18,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  announcementDetailTitle: {
    flex: 1,
    fontSize: 16,
    fontWeight: typography.weight.bold,
    color: colors.text,
  },
  announcementDetailScroll: {maxHeight: 420},
  announcementDetailContent: {padding: 22},
  announcementDetailText: {fontSize: 14.5, lineHeight: 24, color: colors.text},
  announcementDetailStats: {
    paddingHorizontal: 22,
    paddingVertical: 14,
    fontSize: 12,
    color: colors.muted,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  threadIdentity: {flexShrink: 1, minWidth: 0},
  threadName: {fontSize: 15, fontWeight: typography.weight.medium, color: colors.text},
  renameBtn: {padding: 4, marginLeft: 4},
  threadMoreText: {fontSize: 16, lineHeight: 16, color: colors.text2, letterSpacing: 0},
  iconBtn: {padding: 4},
  renameBackdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  renameSheet: {
    width: 360,
    maxWidth: '100%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 20,
    gap: 14,
  },
  renameTitle: {fontSize: 15, fontWeight: typography.weight.bold, color: colors.text},
  renameInput: {
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    paddingVertical: 11,
    fontSize: 14.5,
    color: colors.text,
  },
  renameFoot: {flexDirection: 'row', justifyContent: 'flex-end', gap: 10},
  renameCancel: {
    paddingHorizontal: 16,
    paddingVertical: 9,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  renameCancelText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  renameSave: {
    paddingHorizontal: 18,
    paddingVertical: 9,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
  },
  renameSaveText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.medium},
  fwdTag: {fontSize: 11, color: colors.muted, marginBottom: 3},
  quoteCard: {
    borderLeftWidth: 2,
    borderLeftColor: colors.brand,
    paddingLeft: 7,
    marginBottom: 5,
    opacity: 0.9,
  },
  quoteWho: {
    fontSize: 11,
    fontWeight: typography.weight.bold,
    color: colors.brand,
    marginBottom: 1,
  },
  quoteSnippet: {fontSize: 12, color: colors.text2},
  replyBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
    paddingHorizontal: 14,
    paddingVertical: 8,
    backgroundColor: colors.surface2,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  uploadErrorBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
    paddingHorizontal: 14,
    paddingVertical: 8,
    backgroundColor: colors.surface2,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  uploadErrorText: {flex: 1, minWidth: 0, fontSize: 12, color: colors.red},
  replyBarAccent: {width: 2, alignSelf: 'stretch', borderRadius: 1, backgroundColor: colors.brand},
  replyBarWho: {
    fontSize: 11.5,
    fontWeight: typography.weight.bold,
    color: colors.brand,
    marginBottom: 1,
  },
  replyBarSnippet: {fontSize: 12, color: colors.text2},
  fwdBackdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  fwdSheet: {
    width: 400,
    maxWidth: '100%',
    maxHeight: '80%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 16,
    gap: 10,
  },
  fwdHead: {flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between'},
  fwdTitle: {fontSize: 15, fontWeight: typography.weight.bold, color: colors.text},
  groupManageSheet: {
    width: 480,
    maxWidth: '100%',
    maxHeight: '88%',
    backgroundColor: '#f5f6f7',
    borderRadius: 8,
    padding: 0,
    overflow: 'hidden',
    gap: 0,
  },
  groupManageHead: {
    minHeight: 58,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 20,
    backgroundColor: colors.surface,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  groupManageSub: {fontSize: 12, color: colors.muted, marginTop: 2},
  groupOwnerSummary: {fontSize: 11.5, color: wechat.green, marginTop: 2},
  groupAnnouncement: {
    marginBottom: 18,
    paddingBottom: 14,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  groupAnnouncementHead: {flexDirection: 'row', alignItems: 'center', marginBottom: 6},
  groupAnnouncementTitle: {
    flex: 1,
    fontSize: 14,
    fontWeight: typography.weight.medium,
    color: colors.text,
  },
  groupAnnouncementText: {fontSize: 13, lineHeight: 19, color: colors.text2},
  groupAnnouncementEditor: {
    position: 'absolute',
    left: 0,
    right: 0,
    bottom: 0,
    padding: 18,
    backgroundColor: colors.surface,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  groupAnnouncementInput: {
    height: 120,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: 6,
    padding: 10,
    fontSize: 13.5,
    color: colors.text,
    textAlignVertical: 'top',
  },
  groupAnnouncementCount: {flex: 1, fontSize: 11.5, color: colors.muted},
  groupManageList: {maxHeight: 460, backgroundColor: colors.surface},
  groupManageListInner: {paddingHorizontal: 20, paddingVertical: 18},
  groupMemberCompany: {fontSize: 10.5, color: colors.muted, maxWidth: 76},
  groupMemberName: {fontSize: 13.5, fontWeight: typography.weight.medium, color: colors.text},
  inactiveMemberTile: {opacity: 0.62},
  inactiveMemberText: {fontSize: 10, color: '#9a6700'},
  groupCandidateOn: {backgroundColor: 'rgba(22,163,74,0.08)'},
  groupMemberGrid: {flexDirection: 'row', flexWrap: 'wrap', gap: 12},
  groupMemberTile: {width: 68, alignItems: 'center', gap: 6, paddingVertical: 2},
  groupOwnerBadge: {
    position: 'absolute',
    right: -7,
    bottom: -5,
    height: 16,
    paddingHorizontal: 4,
    borderRadius: 3,
    justifyContent: 'center',
    backgroundColor: wechat.green,
    borderWidth: 1,
    borderColor: colors.surface,
  },
  groupOwnerBadgeText: {fontSize: 8.5, color: '#fff', fontWeight: typography.weight.bold},
  groupMemberRemoveMark: {
    position: 'absolute',
    right: -4,
    top: -4,
    width: 18,
    height: 18,
    borderRadius: 9,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.red,
    borderWidth: 2,
    borderColor: colors.surface,
  },
  groupMemberRemoveMarkText: {color: '#fff', fontSize: 15, lineHeight: 15},
  groupActionTile: {width: 68, alignItems: 'center', gap: 6},
  groupActionIcon: {
    width: 48,
    height: 48,
    borderRadius: 5,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface,
  },
  groupActionMinus: {fontSize: 25, lineHeight: 25, color: colors.text2},
  groupActionLabel: {fontSize: 11.5, color: colors.muted},
  groupCandidateGrid: {
    marginTop: 18,
    paddingTop: 14,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
    gap: 6,
  },
  groupCandidateTile: {
    minHeight: 50,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 10,
    borderRadius: 6,
  },
  groupSettings: {marginTop: 10, backgroundColor: colors.surface},
  groupSettingRow: {
    minHeight: 48,
    paddingHorizontal: 20,
    flexDirection: 'row',
    alignItems: 'center',
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  groupSettingText: {flex: 1, fontSize: 14, color: colors.text},
  groupDangerRow: {
    minHeight: 48,
    marginTop: 10,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface,
  },
  disbandText: {fontSize: 13, color: colors.red, fontWeight: typography.weight.medium},
  fwdComment: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 8,
    fontSize: 13,
    color: colors.text,
  },
  fwdTabs: {
    flexDirection: 'row',
    gap: 6,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    padding: 3,
  },
  fwdTab: {flex: 1, paddingVertical: 6, borderRadius: radii.control, alignItems: 'center'},
  fwdTabOn: {backgroundColor: colors.surface},
  fwdTabTxt: {fontSize: 12.5, color: colors.text2},
  fwdTabTxtOn: {color: colors.text, fontWeight: typography.weight.medium},
  fwdSearch: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 7,
    fontSize: 13,
    color: colors.text,
  },
  fwdList: {maxHeight: 320},
  fwdRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingVertical: 8,
    paddingHorizontal: 4,
  },
  fwdIcon: {
    width: 26,
    height: 26,
    borderRadius: 8,
    backgroundColor: colors.brandSoft,
    alignItems: 'center',
    justifyContent: 'center',
  },
  fwdRowTxt: {flex: 1, minWidth: 0, fontSize: 13.5, color: colors.text},
  confirmSheet: {
    width: 320,
    maxWidth: '100%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 20,
    gap: 16,
  },
  confirmTitle: {
    fontSize: 15,
    lineHeight: 21,
    color: colors.text,
    fontWeight: typography.weight.bold,
    textAlign: 'center',
  },
  confirmText: {fontSize: 14, color: colors.text, textAlign: 'center'},
  confirmFoot: {flexDirection: 'row', gap: 10, justifyContent: 'center'},
  confirmDestructive: {backgroundColor: colors.red},
  flash: {
    position: 'absolute' as any,
    bottom: 90,
    alignSelf: 'center',
    backgroundColor: 'rgba(0,0,0,0.8)',
    borderRadius: radii.pill,
    paddingHorizontal: 16,
    paddingVertical: 9,
  },
  flashTxt: {color: '#fff', fontSize: 13},
  msgsWrap: {flex: 1, minHeight: 0, position: 'relative'},
  msgs: {flex: 1},
  msgsInner: {padding: 16, gap: 10},
  historyLoader: {height: 32, alignItems: 'center', justifyContent: 'center'},
  historyButton: {
    height: 28,
    minWidth: 120,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 12,
  },
  historyButtonText: {fontSize: 12, color: colors.brand, fontWeight: typography.weight.medium},
  historyErrorText: {color: colors.red},
  historyEndText: {fontSize: 11.5, color: colors.muted},
  searchTargetMessage: {backgroundColor: 'rgba(250,204,21,0.16)', borderRadius: 6},
  dayDivider: {alignItems: 'center', marginVertical: 10},
  dayDividerText: {
    fontSize: 11,
    color: colors.muted,
    backgroundColor: colors.surface,
    paddingHorizontal: 10,
    paddingVertical: 2,
    borderRadius: 10,
    overflow: 'hidden',
  },
  bubbleRow: {flexDirection: 'row', alignItems: 'flex-start', gap: 8},
  bubbleRowMe: {flexDirection: 'row-reverse'},
  bubble: {paddingVertical: 8, paddingHorizontal: 11, borderRadius: radii.bubble},
  voiceOnlyWrap: {maxWidth: '70%', gap: 4, alignItems: 'flex-start'},
  voiceOnlyWrapMe: {alignItems: 'flex-end'},
  bubbleIn: {backgroundColor: wechat.bubbleIn},
  bubbleOut: {backgroundColor: wechat.bubbleOut},
  bubbleMedia: {backgroundColor: 'transparent', paddingVertical: 0, paddingHorizontal: 0},
  bubbleMeta: {flexDirection: 'row', alignItems: 'center', gap: 6, marginBottom: 3, marginLeft: 2},
  bubbleMetaMe: {justifyContent: 'flex-end'},
  bubbleWho: {fontSize: 11, color: colors.muted},
  bubbleTime: {fontSize: 10.5, color: colors.muted},
  bubbleText: {fontSize: 14.5, color: wechat.bubbleText, lineHeight: 20},
  deliveryRow: {alignSelf: 'flex-end', paddingTop: 3, minHeight: 18},
  deliveryText: {fontSize: 10.5, color: colors.muted},
  deliveryFailed: {color: colors.red, fontWeight: typography.weight.medium},
  bubbleLink: {color: colors.brand, textDecorationLine: 'underline'},
  msgCard: {
    marginTop: 6,
    paddingVertical: 8,
    paddingHorizontal: 10,
    borderLeftWidth: 3,
    borderLeftColor: colors.brand,
    borderRadius: 6,
    backgroundColor: 'rgba(15,23,42,0.04)',
    gap: 2,
  },
  msgCardTitle: {fontSize: 13, fontWeight: typography.weight.bold, color: colors.text},
  msgCardText: {fontSize: 13, color: colors.text2, lineHeight: 19},
  msgCardFooter: {fontSize: 11, color: colors.muted, marginTop: 2},
  translation: {
    fontSize: 13,
    color: colors.text2,
    marginTop: 6,
    paddingTop: 6,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: 'rgba(0,0,0,.08)',
  },
  voiceTranscriptBox: {
    marginTop: 7,
    maxWidth: 280,
    paddingHorizontal: 10,
    paddingVertical: 8,
    borderRadius: 6,
    backgroundColor: colors.surface2,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
  },
  voiceTranscriptText: {fontSize: 13, lineHeight: 19, color: colors.text2, flexShrink: 1},
  voiceTranscriptError: {color: colors.red},
  voicePlaybackError: {fontSize: 11, lineHeight: 16, color: colors.red, marginTop: 3},
  attachImage: {borderRadius: 8, backgroundColor: colors.surface2},
  attachImagePressable: {marginTop: 6, borderRadius: 8, overflow: 'hidden', position: 'relative'},
  attachName: {fontSize: 13, color: colors.text, maxWidth: 200},
  voiceBubble: {
    marginTop: 0,
    height: 36,
    minHeight: 36,
    maxHeight: 36,
    paddingHorizontal: 10,
    paddingVertical: 0,
    borderRadius: 14,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    borderWidth: StyleSheet.hairlineWidth,
    overflow: 'hidden',
  },
  voiceBubbleIn: {backgroundColor: wechat.bubbleIn, borderColor: colors.border},
  voiceBubbleMe: {backgroundColor: wechat.bubbleOut, borderColor: wechat.bubbleOut},
  voiceBubbleIcon: {
    width: 22,
    height: 22,
    borderRadius: 11,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  voiceBubbleIconMe: {backgroundColor: 'rgba(7,193,96,0.16)'},
  voiceWave: {
    height: 24,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 3,
    flex: 1,
    minWidth: 38,
  },
  voiceWaveBar: {width: 3, borderRadius: 2, backgroundColor: '#94a3b8'},
  voiceWaveBarMe: {backgroundColor: '#0f8a3a'},
  voiceDuration: {fontSize: 12, color: colors.text2, minWidth: 20, textAlign: 'right'},
  voiceDurationMe: {color: '#0f5f2a'},
  attachVideo: {
    marginTop: 6,
    borderRadius: 8,
    overflow: 'hidden',
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#111827',
  },
  attachVideoPreviewHost: {width: '100%', height: '100%'},
  attachVideoThumb: {width: '100%', height: '100%', backgroundColor: '#111827'},
  attachVideoPlaceholder: {
    width: '100%',
    height: '100%',
    backgroundColor: '#1f2937',
    alignItems: 'center',
    justifyContent: 'center',
  },
  attachImageLoading: {
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  attachImageFailedText: {
    marginTop: 6,
    fontSize: 12,
    color: colors.muted,
    textAlign: 'center',
    paddingHorizontal: 8,
  },
  playOverlay: {
    position: 'absolute',
    width: 44,
    height: 44,
    borderRadius: 22,
    backgroundColor: 'rgba(0,0,0,0.5)',
    alignItems: 'center',
    justifyContent: 'center',
  },
  playIcon: {color: '#fff', fontSize: 18, marginLeft: 3},
  videoTransferOverlay: {
    position: 'absolute',
    left: 0,
    right: 0,
    top: 0,
    bottom: 0,
    alignItems: 'center',
    justifyContent: 'center',
    gap: 7,
    backgroundColor: 'rgba(15,23,42,0.58)',
  },
  videoTransferRing: {
    width: 42,
    height: 42,
    borderRadius: 21,
    padding: 2,
    alignItems: 'center',
    justifyContent: 'center',
  },
  videoTransferRingInner: {
    width: 38,
    height: 38,
    borderRadius: 19,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: 'rgba(15,23,42,0.78)',
  },
  videoTransferPercent: {
    color: '#fff',
    fontSize: 10.5,
    fontWeight: typography.weight.bold,
    fontVariant: ['tabular-nums'],
  },
  videoTransferMeta: {
    color: '#fff',
    fontSize: 10.5,
    fontWeight: typography.weight.medium,
    fontVariant: ['tabular-nums'],
    textShadowColor: 'rgba(0,0,0,0.5)',
    textShadowRadius: 2,
  },
  videoTransferCancel: {
    position: 'absolute',
    right: 8,
    top: 8,
    width: 26,
    height: 26,
    borderRadius: 13,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: 'rgba(15,23,42,0.68)',
  },
  fileCard: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    marginTop: 6,
    padding: 10,
    backgroundColor: colors.surface,
    borderRadius: 8,
    minWidth: 220,
    maxWidth: 300,
  },
  fileCardEmbedded: {
    paddingHorizontal: 0,
    paddingBottom: 0,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: 'rgba(0,0,0,0.09)',
    borderRadius: 0,
    backgroundColor: 'transparent',
  },
  fileBadge: {
    width: 38,
    height: 38,
    borderRadius: 8,
    alignItems: 'center',
    justifyContent: 'center',
  },
  fileBadgeText: {color: '#fff', fontSize: 11, fontWeight: typography.weight.bold},
  fileHint: {fontSize: 11, color: colors.muted, marginTop: 2},
  fileHintError: {color: colors.red, fontWeight: typography.weight.medium},
  fileTransferRing: {
    width: 38,
    height: 38,
    borderRadius: 19,
    padding: 3,
    alignItems: 'center',
    justifyContent: 'center',
  },
  fileTransferRingInner: {
    width: 32,
    height: 32,
    borderRadius: 16,
    backgroundColor: colors.surface,
    alignItems: 'center',
    justifyContent: 'center',
  },
  fileTransferPercent: {
    fontSize: 9.5,
    color: colors.text2,
    fontWeight: typography.weight.medium,
    fontVariant: ['tabular-nums'],
  },
  fileRetryIcon: {
    width: 38,
    height: 38,
    borderRadius: 19,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: 'rgba(220,38,38,0.08)',
  },
  taskCard: {
    flex: 1,
    maxWidth: '80%',
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    padding: 12,
    gap: 6,
  },
  taskCardResolved: {opacity: 0.7},
  taskCardHead: {flexDirection: 'row', alignItems: 'center', gap: 8},
  taskCardLabel: {fontSize: 12, fontWeight: typography.weight.bold, color: colors.brand},
  taskCardPill: {
    fontSize: 11,
    color: colors.text2,
    backgroundColor: colors.surface2,
    paddingHorizontal: 6,
    paddingVertical: 1,
    borderRadius: 6,
  },
  taskCardTitle: {
    fontSize: 14,
    color: colors.text,
    fontWeight: typography.weight.medium,
    lineHeight: 19,
  },
  taskCardMeta: {fontSize: 12.5, color: colors.text2},
  taskCardBtn: {
    alignSelf: 'flex-start',
    marginTop: 4,
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    paddingVertical: 7,
  },
  taskCardBtnText: {color: '#fff', fontSize: 13, fontWeight: typography.weight.medium},
  taskCardTip: {fontSize: 11.5, color: colors.muted, marginTop: 2},
  actionDisabled: {opacity: 0.45},
  callRecordMessageWrap: {width: 480, maxWidth: '88%'},
  callRecordCard: {
    alignSelf: 'flex-start',
    width: '100%',
    backgroundColor: colors.surface,
    borderRadius: 6,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    paddingHorizontal: 12,
    paddingTop: 11,
    paddingBottom: 8,
  },
  callRecordBody: {minWidth: 0},
  callRecordHead: {flexDirection: 'row', alignItems: 'center', gap: 9},
  callRecordIcon: {
    width: 32,
    height: 32,
    borderRadius: 6,
    backgroundColor: '#eaf8f1',
    alignItems: 'center',
    justifyContent: 'center',
  },
  callRecordIconBad: {backgroundColor: '#fff0ee'},
  callRecordHeading: {flex: 1, minWidth: 0},
  callRecordTitle: {
    fontSize: 13.5,
    lineHeight: 18,
    color: colors.text,
    fontWeight: typography.weight.bold,
  },
  callRecordMeta: {fontSize: 11.5, lineHeight: 16, color: colors.text2},
  callRecordStatus: {fontSize: 11.5, color: '#168647'},
  callRecordNote: {fontSize: 11.5, lineHeight: 16, color: colors.text2, marginTop: 6},
  callRecordStatusBad: {color: '#d92d20'},
  callRecordSummary: {
    marginTop: 9,
    paddingHorizontal: 9,
    paddingVertical: 8,
    borderRadius: 5,
    backgroundColor: colors.surface2,
  },
  callSummaryGenerating: {
    minHeight: 56,
    marginTop: 9,
    paddingHorizontal: 10,
    paddingVertical: 9,
    borderRadius: 6,
    backgroundColor: '#f1f8f4',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: '#d7eadf',
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
  },
  callSummaryGeneratingIcon: {
    width: 30,
    height: 30,
    borderRadius: 8,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#fff',
  },
  callSummaryGeneratingCopy: {flex: 1, minWidth: 0},
  callSummaryGeneratingTitle: {
    fontSize: 12.5,
    lineHeight: 17,
    color: '#146c43',
    fontWeight: typography.weight.bold,
  },
  callSummaryGeneratingHint: {marginTop: 1, fontSize: 11.5, lineHeight: 16, color: '#668076'},
  callSummaryGeneratingDots: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 3,
    paddingHorizontal: 2,
  },
  callSummaryGeneratingDot: {width: 4, height: 4, borderRadius: 2, backgroundColor: '#2aa36b'},
  callRecordSummaryExpanded: {
    paddingHorizontal: 0,
    paddingTop: 0,
    paddingBottom: 0,
    overflow: 'hidden',
  },
  callRecordExpandedBody: {width: '100%'},
  callRecordSummaryHead: {flexDirection: 'row', alignItems: 'center', gap: 5},
  callRecordSummaryLabel: {fontSize: 11.5, color: colors.text2, fontWeight: typography.weight.bold},
  callRecordSummaryCounts: {fontSize: 10.5, color: colors.muted, marginLeft: 'auto'},
  callRecordSummaryPreview: {fontSize: 12.5, lineHeight: 18, color: colors.text, marginTop: 4},
  callRecordActions: {
    flexDirection: 'row',
    justifyContent: 'space-between',
    gap: 14,
    marginTop: 7,
    paddingTop: 7,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  callRecordAction: {flexDirection: 'row', alignItems: 'center', gap: 5},
  callRecordActionText: {fontSize: 12.5, color: '#168647', fontWeight: typography.weight.medium},
  callRecordRequestError: {fontSize: 12, lineHeight: 17, color: colors.red, paddingTop: 6},
  pendingBar: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    gap: 8,
    paddingHorizontal: 12,
    paddingTop: 8,
    backgroundColor: colors.surface,
  },
  mentionPanel: {
    maxHeight: 280,
    marginHorizontal: 12,
    marginBottom: 6,
    borderRadius: 8,
    overflow: 'hidden',
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    boxShadow: '0 6px 18px rgba(15,23,42,0.10)',
  },
  mentionList: {maxHeight: 280},
  mentionItem: {
    minHeight: 54,
    paddingHorizontal: 12,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  mentionItemOn: {backgroundColor: colors.surface2},
  mentionItemBody: {flex: 1, minWidth: 0},
  mentionItemName: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  mentionItemUsername: {marginTop: 1, fontSize: 11.5, color: colors.muted},
  empty: {textAlign: 'center', color: colors.muted, fontSize: 13, marginTop: 40},
  welcome: {flex: 1, alignItems: 'center', justifyContent: 'center', gap: 10},
  welcomeText: {fontSize: 14, color: '#b4b4ba'},
  composer: {
    minHeight: 138,
    backgroundColor: colors.surface,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  composerToolbar: {
    height: 44,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 14,
  },
  composerEditor: {
    minHeight: 94,
    flexDirection: 'row',
    alignItems: 'flex-end',
    gap: 10,
    paddingHorizontal: 14,
    paddingBottom: 12,
  },
  readOnlyComposer: {
    minHeight: 60,
    justifyContent: 'center',
    paddingHorizontal: 16,
    backgroundColor: colors.surface,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  readOnlyText: {...typography.body, color: colors.muted, textAlign: 'center'},
  composerIcon: {
    width: 34,
    height: 34,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: 6,
  },
  composerIconOn: {backgroundColor: 'rgba(255,59,48,0.12)'},
  composerGlyph: {fontSize: 23, lineHeight: 26, color: colors.text2},
  emojiPanel: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    alignSelf: 'flex-start',
    width: 380,
    maxWidth: '100%',
    marginHorizontal: 12,
    marginBottom: 6,
    padding: 10,
    backgroundColor: colors.surface,
    borderRadius: 12,
    borderWidth: 1,
    borderColor: colors.border,
  },
  emojiCell: {
    width: 30,
    height: 30,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: 6,
  },
  shotPanel: {
    alignSelf: 'flex-start',
    width: 300,
    maxWidth: '100%',
    marginHorizontal: 12,
    marginBottom: 6,
    padding: 6,
    backgroundColor: colors.surface,
    borderRadius: 12,
    borderWidth: 1,
    borderColor: colors.border,
  },
  shotRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingVertical: 9,
    paddingHorizontal: 10,
    borderRadius: 8,
  },
  shotTitle: {fontSize: 13.5, color: colors.text},
  shotHint: {fontSize: 11.5, color: colors.muted, marginTop: 1},
  shotCheck: {width: 18, alignItems: 'center'},
  shotMenuToggle: {
    width: 16,
    height: 34,
    marginLeft: -4,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: 4,
  },
  shotCountBar: {
    alignSelf: 'flex-start',
    marginHorizontal: 12,
    marginBottom: 6,
    paddingVertical: 6,
    paddingHorizontal: 12,
    borderRadius: 999,
    backgroundColor: 'rgba(255,59,48,0.10)',
  },
  shotCountText: {fontSize: 12.5, color: colors.brand, fontWeight: typography.weight.medium},
  emojiCellOn: {backgroundColor: colors.surface3},
  emojiChar: {fontSize: 18, lineHeight: 24},
  voiceHint: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    flexWrap: 'wrap',
    paddingHorizontal: 14,
    paddingVertical: 8,
    backgroundColor: colors.surface,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  recordingDot: {width: 8, height: 8, borderRadius: 4, backgroundColor: colors.red},
  voiceHintText: {fontSize: 12.5, color: colors.text2, flexShrink: 1},
  voiceHintActions: {flexDirection: 'row', alignItems: 'center', gap: 6, flexWrap: 'wrap'},
  voiceActionBtn: {
    height: 30,
    paddingHorizontal: 10,
    borderRadius: 15,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    backgroundColor: colors.surface2,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  voiceActionPrimary: {backgroundColor: wechat.green, borderColor: wechat.green},
  voiceActionText: {fontSize: 12, color: colors.text2, fontWeight: typography.weight.medium},
  voiceActionTextPrimary: {color: '#fff'},
  input: {
    flex: 1,
    backgroundColor: 'transparent',
    borderRadius: 8,
    paddingHorizontal: 8,
    paddingTop: 2,
    paddingBottom: 8,
    fontSize: 14.5,
    lineHeight: 21,
    color: colors.text,
    ...({caretColor: wechat.green} as any),
    textAlignVertical: 'top' as const,
    outlineStyle: 'none' as any,
  },
  inputFocused: {
    backgroundColor: '#fff',
    outlineStyle: 'solid' as any,
    outlineWidth: 2,
    outlineColor: wechat.green,
  },
  sendOff: {opacity: 0.4},
  sendRound: {
    width: 34,
    height: 34,
    borderRadius: 17,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: wechat.green,
    marginBottom: 2,
  },
  sendRoundOff: {backgroundColor: colors.surface3},
  msgSheetBackdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  msgSheet: {
    width: 260,
    maxWidth: '100%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    paddingVertical: 4,
    overflow: 'hidden',
  },
  ctxBackdrop: {position: 'fixed' as any, top: 0, left: 0, right: 0, bottom: 0, zIndex: 999},
  ctxMenu: {
    position: 'absolute' as any,
    width: MESSAGE_MENU_WIDTH,
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    paddingVertical: 6,
    overflow: 'hidden',
    ...(Platform.OS === 'web' ? ({boxShadow: '0 10px 28px rgba(15,23,42,0.16)'} as any) : {}),
  },
  ctxMenuMeasuring: {opacity: 0},
  ctxScroll: {flexGrow: 0},
  ctxItem: {paddingHorizontal: 18, paddingVertical: 10},
  ctxItemDisabled: {opacity: 0.45},
  ctxText: {fontSize: 14, color: colors.text, fontWeight: typography.weight.medium},
  ctxLabel: {
    fontSize: 13,
    color: colors.muted,
    paddingHorizontal: 18,
    paddingTop: 9,
    paddingBottom: 5,
  },
  ctxSeparator: {
    height: StyleSheet.hairlineWidth,
    backgroundColor: colors.border,
    marginVertical: 5,
  },
});
