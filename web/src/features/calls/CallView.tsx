import React, {useCallback, useEffect, useMemo, useRef, useState} from 'react';
import {
  Animated,
  Easing,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import {WebView, WebViewMessageEvent} from 'react-native-webview';
import {Icon} from '../../components/Icon';
import {Avatar} from '../../components/Avatar';
import {colors} from '../../theme/tokens';
import {playEndTone, playRingback} from '../../shared/callAudio';
import {getCallRealtimeTranscriptionToken} from '../../shared/api/endpoints';
import {shouldStartRealtimeOnConnect} from './callTranscriptionGate';
import {useI18n} from '../../i18n';
import {
  callElapsedMs,
  callUiView,
  formatCallDuration,
  fromLiveKitQuality,
  initialCallUiState,
  reduceCallUi,
  type CallEndReason,
  type CallFailReason,
  type CallQuality,
  type CallUiEvent,
  type CallUiState,
} from './callUiState';
import {
  callToneColor,
  connectFailReason,
  groupAudioDevices,
  signalBarsColor,
  worstCallQuality,
  type CallAudioDevice,
} from './callUiWeb';
import {
  callCaptionOffsetMs,
  callCaptionSequence,
  callCaptionTimelineMs,
  audioContextNeedsResume,
  downsampleFloat32ToInt16Pcm,
  formatCallOffset,
  REALTIME_MAX_ATTEMPTS,
  REALTIME_SOCKET_TIMEOUT_MS,
  REALTIME_TOKEN_TIMEOUT_MS,
  realtimeFrameAction,
  realtimeRetryDelayMs,
  shouldRebindMicSource,
} from './callRealtimeTranscription';
export type CallBridgeMessage =
  | {
      type: 'ready';
    }
  | {
      type: 'connected';
    }
  | {
      type: 'disconnected';
      notifyServer?: boolean;
      reason?: string;
    }
  | {
      type: 'participant';
      sid: string;
      remoteCount?: number;
    }
  | {
      type: 'screen-share';
      active: boolean;
      participant?: string;
      local?: boolean;
    }
  | {
      type: 'error';
      message: string;
      failReason?: CallFailReason;
    };
export type CallViewHandle = {
  connect: (url: string, token: string, realtime?: CallRealtimeContext) => void;
  hangup: (reason?: CallEndReason) => void;
};
export type CallRealtimeContext = {
  room: string;
  channelId: string;
  callSessionId: string;
  enabled: boolean;
  isIncoming?: boolean;
  currentUsername?: string;
  participants?: {
    username: string;
    displayName?: string;
  }[];
};
type CallRosterPerson = {
  username: string;
  displayName: string;
  state: 'ringing' | 'connected' | 'left';
  muted?: boolean;
};
const FLOATING_WINDOW_MARGIN = 16;
const FLOATING_WINDOW_WIDTH = 360;
const MINIMIZED_WINDOW_WIDTH = 292;
function isLivePhase(phase: CallUiState['phase']) {
  return phase === 'connected' || phase === 'reconnecting' || phase === 'peer_unstable';
}
function isTerminalPhase(phase: CallUiState['phase']) {
  return phase === 'ended' || phase === 'failed';
}
function SignalBars({bars, label}: {bars: number; label: string}) {
  if (bars < 0) return null;
  const lit = signalBarsColor(bars);
  return (
    <View style={styles.signal} accessibilityRole="image" accessibilityLabel={label}>
      {[0, 1, 2].map((index) => (
        <View
          key={index}
          style={[
            styles.signalBar,
            {height: 4 + index * 4, backgroundColor: index < bars ? lit : colors.callDivider},
          ]}
        />
      ))}
    </View>
  );
}
function StatusDot({tone, pulse}: {tone: Parameters<typeof callToneColor>[0]; pulse: boolean}) {
  const opacity = useRef(new Animated.Value(1)).current;
  useEffect(() => {
    if (!pulse) {
      opacity.setValue(1);
      return undefined;
    }
    const loop = Animated.loop(
      Animated.sequence([
        Animated.timing(opacity, {
          toValue: 0.3,
          duration: 700,
          easing: Easing.inOut(Easing.quad),
          useNativeDriver: false,
        }),
        Animated.timing(opacity, {
          toValue: 1,
          duration: 700,
          easing: Easing.inOut(Easing.quad),
          useNativeDriver: false,
        }),
      ]),
    );
    loop.start();
    return () => loop.stop();
  }, [opacity, pulse]);
  return (
    <Animated.View style={[styles.floatDot, {backgroundColor: callToneColor(tone), opacity}]} />
  );
}
function canonicalCallUsername(identity: string) {
  return String(identity || '')
    .replace(/^@+/, '')
    .trim()
    .replace(/-[0-9a-f]{6}$/i, '');
}
type RealtimeCaption = {
  username: string;
  text: string;
  startMs: number;
  timelineMs: number;
  streamId: string;
  sequence: number;
  final: boolean;
};
type RealtimeSession = {
  ws: WebSocket;
  audioContext: AudioContext;
  source: MediaStreamAudioSourceNode;
  processor: ScriptProcessorNode;
  silenceGain: GainNode;
  heartbeat: ReturnType<typeof setInterval>;
  micTrack: MediaStreamTrack;
  micTrackWatch: ReturnType<typeof setInterval>;
  onTrackEnded: () => void;
  onContextStateChange: () => void;
  cleaned: boolean;
};
type RealtimeRun = {
  id: number;
  cancelled: boolean;
  permanentFailure: boolean;
  session: RealtimeSession | null;
};
export const LIVEKIT_CLIENT_ASSET = 'livekit-client.js';
const BUNDLE_SCRIPT_SRC =
  typeof document !== 'undefined' && document.currentScript && 'src' in document.currentScript
    ? String((document.currentScript as HTMLScriptElement).src || '')
    : '';
export function liveKitScriptSources(baseHref?: string): string[] {
  const base =
    baseHref ?? (BUNDLE_SCRIPT_SRC || (typeof location !== 'undefined' ? location.href : ''));
  try {
    if (base) return [new URL(LIVEKIT_CLIENT_ASSET, base).toString()];
  } catch {}
  return [LIVEKIT_CLIENT_ASSET];
}
const MICROPHONE_OPTIONS = {
  echoCancellation: true,
  noiseSuppression: true,
  autoGainControl: true,
};
const REALTIME_MIC_TRACK_WATCH_MS = 1000;
const REALTIME_MAX_BUFFERED_BYTES = 512 * 1024;
const REALTIME_BOOTSTRAP_SAMPLES = 1600;
const LIVEKIT_CONNECT_OPTIONS = {
  rtcConfig: {iceTransportPolicy: 'relay'},
} as const;
function localMicrophoneTrack(room: any, LK: any): MediaStreamTrack | null {
  const source = LK?.Track?.Source?.Microphone || 'microphone';
  const direct = room?.localParticipant?.getTrackPublication?.(source)?.track?.mediaStreamTrack;
  if (direct) return direct;
  const publications = room?.localParticipant?.audioTrackPublications?.values?.() || [];
  for (const publication of publications) {
    if (publication?.source === source && publication?.track?.mediaStreamTrack) {
      return publication.track.mediaStreamTrack;
    }
  }
  return null;
}
async function waitForLocalMicrophoneTrack(room: any, LK: any): Promise<MediaStreamTrack | null> {
  for (let attempt = 0; attempt < 10; attempt += 1) {
    const track = localMicrophoneTrack(room, LK);
    if (track) return track;
    await new Promise((resolve) => setTimeout(resolve, 120));
  }
  return null;
}
let lkPromise: Promise<any> | null = null;
function loadLiveKit(): Promise<any> {
  const w = window as any;
  if (w.LivekitClient) return Promise.resolve(w.LivekitClient);
  if (!lkPromise) {
    const sources = liveKitScriptSources();
    lkPromise = new Promise((resolve, reject) => {
      const tryLoad = (index: number) => {
        const s = document.createElement('script');
        s.src = sources[index];
        s.async = true;
        s.onload = () =>
          w.LivekitClient ? resolve(w.LivekitClient) : reject(new Error('LiveKit is not loaded'));
        s.onerror = () => {
          s.remove();
          if (index + 1 < sources.length) {
            tryLoad(index + 1);
            return;
          }
          lkPromise = null;
          reject(new Error('Failed to load the LiveKit SDK'));
        };
        document.head.appendChild(s);
      };
      tryLoad(0);
    });
  }
  return lkPromise;
}
const BRIDGE_HTML = `<!DOCTYPE html><html><head>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>html,body{margin:0;height:100%;background:#0f0f14;color:#fff;font-family:-apple-system,system-ui}
#stage{display:flex;align-items:center;justify-content:center;height:100%;font-size:14px;color:#a1a1aa}</style>
</head><body>
<div id="stage">Ready</div>
<script src="${liveKitScriptSources()[0]}"></script>
<script>
  function post(m){ window.ReactNativeWebView && window.ReactNativeWebView.postMessage(JSON.stringify(m)); }
  let room=null;
  window.JCLAW = {
    async connect(url, token){
      try{
        const {Room, RoomEvent} = window.LivekitClient;
        room = new Room({adaptiveStream:true, dynacast:true});
        room.on(RoomEvent.Connected, ()=>{
          document.getElementById('stage').textContent='Connected';
          post({type:'connected'});
          if ((room.remoteParticipants&&room.remoteParticipants.size||0)>0) post({type:'participant', sid:'existing', remoteCount:room.remoteParticipants.size});
        });
        room.on(RoomEvent.ParticipantConnected, (p)=>{
          post({type:'participant', sid:p&&p.sid||p&&p.identity||'', remoteCount:room.remoteParticipants&&room.remoteParticipants.size||1});
        });
        room.on(RoomEvent.Disconnected, ()=>post({type:'disconnected'}));
        room.on(RoomEvent.TrackSubscribed, (track)=>{ if(track.kind==='audio'){ const el=track.attach(); el.autoplay=true; document.body.appendChild(el); } });
        await room.connect(url, token, {rtcConfig:{iceTransportPolicy:'relay'}});
        await room.localParticipant.setMicrophoneEnabled(true);
      }catch(e){ post({type:'error', message:String(e&&e.message||e)}); }
    },
    async hangup(){ if(room){ await room.disconnect(); room=null; } }
  };
  post({type:'ready'});
</script>
</body></html>`;
export type CallFailureView = {
  id: number;
  outcome: Extract<
    CallUiEvent,
    | {
        type: 'end';
      }
    | {
        type: 'fail';
      }
  >;
  message: string;
  onRedial?: () => void;
  onDismiss: () => void;
};
export const CallView = React.forwardRef<
  CallViewHandle,
  {
    visible?: boolean;
    onEvent?: (m: CallBridgeMessage) => void;
    joinRequests?: {
      username: string;
      displayName: string;
    }[];
    onJoinDecision?: (username: string, approved: boolean) => void;
    failure?: CallFailureView | null;
    notice?: string;
  }
>(
  (
    {visible = false, onEvent, joinRequests = [], onJoinDecision, failure = null, notice = ''},
    ref,
  ) => {
    const webRef = useRef<React.ComponentRef<typeof WebView>>(null);
    const roomRef = useRef<any>(null);
    const audioEls = useRef<HTMLAudioElement[]>([]);
    const screenHostRef = useRef<HTMLElement | null>(null);
    const screenVideoEls = useRef(
      new Map<
        string,
        {
          element: HTMLVideoElement;
          participant: string;
        }
      >(),
    );
    const hadRemoteRef = useRef(false);
    const isGroupRef = useRef(false);
    const peerQualityRef = useRef(new Map<string, CallQuality>());
    const ringbackRef = useRef<(() => void) | null>(null);
    const hangupStartedRef = useRef(false);
    const micEnabledRef = useRef(true);
    const roomConnectedRef = useRef(false);
    const realtimeRunRef = useRef<RealtimeRun | null>(null);
    const realtimeRunIdRef = useRef(0);
    const {t} = useI18n();
    const uiRef = useRef<CallUiState>(initialCallUiState(Date.now()));
    const [ui, setUi] = useState<CallUiState>(uiRef.current);
    const [now, setNow] = useState(() => Date.now());
    const [selfUsername, setSelfUsername] = useState('');
    const [captionsHidden, setCaptionsHidden] = useState(false);
    const [deviceMenuOpen, setDeviceMenuOpen] = useState(false);
    const [audioDevices, setAudioDevices] = useState<{
      inputs: CallAudioDevice[];
      outputs: CallAudioDevice[];
    }>({inputs: [], outputs: []});
    const [activeDevices, setActiveDevices] = useState<{
      input: string;
      output: string;
    }>({input: '', output: ''});
    const [deviceError, setDeviceError] = useState('');
    const onEventRef = useRef(onEvent);
    onEventRef.current = onEvent;
    const dispatchUi = useCallback((event: CallUiEvent): CallUiState => {
      const previous = uiRef.current;
      if (event.type === 'reconnecting' && previous.phase === 'reconnecting') return previous;
      const at = Date.now();
      const next = reduceCallUi(previous, event, at);
      if (next === previous) return previous;
      uiRef.current = next;
      setUi(next);
      setNow(at);
      return next;
    }, []);
    const [micEnabled, setMicEnabled] = useState(true);
    const [micChanging, setMicChanging] = useState(false);
    const [micError, setMicError] = useState('');
    const [screenSharing, setScreenSharing] = useState(false);
    const [screenShareChanging, setScreenShareChanging] = useState(false);
    const [remoteScreenShare, setRemoteScreenShare] = useState<{
      count: number;
      participant: string;
    }>({count: 0, participant: ''});
    const [screenShareError, setScreenShareError] = useState('');
    const [realtimeStatus, setRealtimeStatus] = useState('');
    const [realtimeTone, setRealtimeTone] = useState<'pending' | 'live' | 'degraded'>('pending');
    const [captions, setCaptions] = useState<RealtimeCaption[]>([]);
    const [roster, setRoster] = useState<CallRosterPerson[]>([]);
    const [rosterOpen, setRosterOpen] = useState(false);
    const [minimized, setMinimized] = useState(false);
    const [floatingPosition, setFloatingPosition] = useState(() => ({
      x:
        typeof window === 'undefined'
          ? FLOATING_WINDOW_MARGIN
          : Math.max(
              FLOATING_WINDOW_MARGIN,
              window.innerWidth - FLOATING_WINDOW_WIDTH - FLOATING_WINDOW_MARGIN,
            ),
      y: FLOATING_WINDOW_MARGIN,
    }));
    const floatingPositionRef = useRef(floatingPosition);
    floatingPositionRef.current = floatingPosition;
    const floatingGroupRef = useRef<HTMLElement | null>(null);
    const floatingDragHandleRef = useRef<HTMLElement | null>(null);
    const clampFloatingPosition = useCallback(
      (x: number, y: number) => {
        if (typeof window === 'undefined') return {x, y};
        const bounds = floatingGroupRef.current?.getBoundingClientRect();
        const width = bounds?.width || (minimized ? MINIMIZED_WINDOW_WIDTH : FLOATING_WINDOW_WIDTH);
        const height = bounds?.height || 58;
        const maxX = Math.max(
          FLOATING_WINDOW_MARGIN,
          window.innerWidth - width - FLOATING_WINDOW_MARGIN,
        );
        const maxY = Math.max(
          FLOATING_WINDOW_MARGIN,
          window.innerHeight - height - FLOATING_WINDOW_MARGIN,
        );
        return {
          x: Math.max(FLOATING_WINDOW_MARGIN, Math.min(x, maxX)),
          y: Math.max(FLOATING_WINDOW_MARGIN, Math.min(y, maxY)),
        };
      },
      [minimized],
    );
    useEffect(() => {
      if (Platform.OS !== 'web') return undefined;
      const handle = floatingDragHandleRef.current;
      if (!handle) return undefined;
      const down = (event: PointerEvent) => {
        if (event.button !== 0) return;
        event.preventDefault();
        const startClientX = event.clientX;
        const startClientY = event.clientY;
        const start = floatingPositionRef.current;
        handle.setPointerCapture?.(event.pointerId);
        const move = (moveEvent: PointerEvent) => {
          setFloatingPosition(
            clampFloatingPosition(
              start.x + moveEvent.clientX - startClientX,
              start.y + moveEvent.clientY - startClientY,
            ),
          );
        };
        const stop = (stopEvent: PointerEvent) => {
          handle.releasePointerCapture?.(stopEvent.pointerId);
          handle.removeEventListener('pointermove', move);
          handle.removeEventListener('pointerup', stop);
          handle.removeEventListener('pointercancel', stop);
        };
        handle.addEventListener('pointermove', move);
        handle.addEventListener('pointerup', stop);
        handle.addEventListener('pointercancel', stop);
      };
      handle.addEventListener('pointerdown', down);
      return () => handle.removeEventListener('pointerdown', down);
    }, [clampFloatingPosition, minimized]);
    useEffect(() => {
      if (Platform.OS !== 'web' || typeof window === 'undefined') return undefined;
      const onResize = () =>
        setFloatingPosition((current) => clampFloatingPosition(current.x, current.y));
      const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(onResize);
      if (floatingGroupRef.current) observer?.observe(floatingGroupRef.current);
      window.addEventListener('resize', onResize);
      onResize();
      return () => {
        observer?.disconnect();
        window.removeEventListener('resize', onResize);
      };
    }, [clampFloatingPosition, visible]);
    const updateRosterParticipant = useCallback(
      (username: string, state: CallRosterPerson['state'], muted?: boolean) => {
        const normalized = canonicalCallUsername(username);
        if (!normalized) return;
        setRoster((previous) => {
          const found = previous.find(
            (person) => person.username.toLowerCase() === normalized.toLowerCase(),
          );
          if (!found)
            return [...previous, {username: normalized, displayName: normalized, state, muted}];
          return previous.map((person) =>
            person === found
              ? {...person, state, ...(typeof muted === 'boolean' ? {muted} : {})}
              : person,
          );
        });
      },
      [],
    );
    const refreshRemoteScreenShare = useCallback(() => {
      const values = [...screenVideoEls.current.values()];
      if (screenHostRef.current) {
        screenHostRef.current.style.display = 'grid';
        screenHostRef.current.style.gridTemplateColumns =
          values.length > 1 ? 'repeat(2, minmax(0, 1fr))' : 'minmax(0, 1fr)';
        screenHostRef.current.style.gap = values.length > 1 ? '2px' : '0';
      }
      setRemoteScreenShare({
        count: values.length,
        participant: values[0]?.participant || '',
      });
    }, []);
    const setScreenHost = useCallback(
      (node: any) => {
        screenHostRef.current = node as HTMLElement | null;
        if (!node) return;
        screenVideoEls.current.forEach(({element}) => {
          if (element.parentElement !== node) node.appendChild(element);
        });
        refreshRemoteScreenShare();
      },
      [refreshRemoteScreenShare],
    );
    const clearScreenVideos = useCallback(() => {
      screenVideoEls.current.forEach(({element}) => element.remove());
      screenVideoEls.current.clear();
      refreshRemoteScreenShare();
    }, [refreshRemoteScreenShare]);
    const stopRingback = useCallback(() => {
      ringbackRef.current?.();
      ringbackRef.current = null;
    }, []);
    const applyMicState = useCallback((enabled: boolean) => {
      micEnabledRef.current = enabled;
      setMicEnabled(enabled);
    }, []);
    const cleanupRealtimeSession = useCallback(
      (session: RealtimeSession | null, finish: boolean) => {
        if (!session || session.cleaned) return;
        session.cleaned = true;
        clearInterval(session.heartbeat);
        clearInterval(session.micTrackWatch);
        try {
          session.micTrack.removeEventListener('ended', session.onTrackEnded);
        } catch {}
        try {
          session.audioContext.removeEventListener('statechange', session.onContextStateChange);
        } catch {}
        if (finish) {
          try {
            if (session.ws.readyState === WebSocket.OPEN) {
              session.ws.send(JSON.stringify({type: 'finish'}));
            }
          } catch {}
        }
        session.processor.onaudioprocess = null;
        try {
          session.processor.disconnect();
        } catch {}
        try {
          session.source.disconnect();
        } catch {}
        try {
          session.silenceGain.disconnect();
        } catch {}
        session.audioContext.close().catch(() => {});
        try {
          session.ws.close();
        } catch {}
      },
      [],
    );
    const stopRealtimeTranscription = useCallback(() => {
      const run = realtimeRunRef.current;
      realtimeRunRef.current = null;
      realtimeRunIdRef.current += 1;
      if (!run) return;
      run.cancelled = true;
      cleanupRealtimeSession(run.session, true);
      run.session = null;
    }, [cleanupRealtimeSession]);
    const startRealtimeTranscription = useCallback(
      async (room: any, LK: any, context?: CallRealtimeContext) => {
        if (
          Platform.OS !== 'web' ||
          !context?.enabled ||
          !context.room ||
          !context.channelId ||
          !context.callSessionId ||
          realtimeRunRef.current
        )
          return;
        const run: RealtimeRun = {
          id: ++realtimeRunIdRef.current,
          cancelled: false,
          permanentFailure: false,
          session: null,
        };
        realtimeRunRef.current = run;
        const active = () =>
          realtimeRunRef.current === run &&
          realtimeRunIdRef.current === run.id &&
          !run.cancelled &&
          roomConnectedRef.current;
        const waitForOpen = (ws: WebSocket) =>
          new Promise<void>((resolve, reject) => {
            const timeout = setTimeout(
              () => finish(new Error('transcription websocket timeout')),
              REALTIME_SOCKET_TIMEOUT_MS,
            );
            const finish = (error?: Error) => {
              clearTimeout(timeout);
              ws.removeEventListener('open', onOpen);
              ws.removeEventListener('error', onError);
              ws.removeEventListener('close', onClose);
              if (error) reject(error);
              else resolve();
            };
            const onOpen = () => finish();
            const onError = () => finish(new Error('transcription websocket failed'));
            const onClose = () => finish(new Error('transcription websocket closed'));
            ws.addEventListener('open', onOpen);
            ws.addEventListener('error', onError);
            ws.addEventListener('close', onClose);
          });
        void (async () => {
          for (let attempt = 0; attempt < REALTIME_MAX_ATTEMPTS && active(); attempt += 1) {
            if (attempt > 0) {
              setRealtimeTone('pending');
              setRealtimeStatus(t('call.liveCaptionsRetrying'));
              await new Promise((resolve) =>
                setTimeout(resolve, realtimeRetryDelayMs(attempt - 1)),
              );
              if (!active()) break;
            } else {
              setRealtimeTone('pending');
              setRealtimeStatus(t('call.liveCaptionsConnecting'));
            }
            let session: RealtimeSession | null = null;
            let pendingWs: WebSocket | null = null;
            let pendingAudioContext: AudioContext | null = null;
            let pendingSource: MediaStreamAudioSourceNode | null = null;
            let pendingProcessor: ScriptProcessorNode | null = null;
            let pendingSilenceGain: GainNode | null = null;
            try {
              const mediaTrack = await waitForLocalMicrophoneTrack(room, LK);
              if (!mediaTrack) throw new Error('local microphone track unavailable');
              const token = await getCallRealtimeTranscriptionToken(
                {
                  room: context.room,
                  channel_id: context.channelId,
                  call_session_id: context.callSessionId,
                },
                REALTIME_TOKEN_TIMEOUT_MS,
              );
              if (!active()) break;
              const wsUrl = String(token.ws_url || '');
              if (!wsUrl) throw new Error(token.error || 'websocket URL missing');
              const ws = new WebSocket(wsUrl);
              pendingWs = ws;
              ws.binaryType = 'arraybuffer';
              await waitForOpen(ws);
              if (!active()) {
                ws.close();
                break;
              }
              const AudioContextCtor = window.AudioContext || (window as any).webkitAudioContext;
              if (!AudioContextCtor) throw new Error('AudioContext unavailable');
              const audioContext: AudioContext = new AudioContextCtor();
              pendingAudioContext = audioContext;
              if (audioContext.state === 'suspended') await audioContext.resume().catch(() => {});
              if (!active()) throw new Error('transcription cancelled');
              const source = audioContext.createMediaStreamSource(new MediaStream([mediaTrack]));
              pendingSource = source;
              const processor = audioContext.createScriptProcessor(4096, 1, 1);
              pendingProcessor = processor;
              const silenceGain = audioContext.createGain();
              pendingSilenceGain = silenceGain;
              silenceGain.gain.value = 0;
              source.connect(processor);
              processor.connect(silenceGain);
              silenceGain.connect(audioContext.destination);
              const onContextStateChange = () => {
                if (audioContextNeedsResume(audioContext.state as string))
                  audioContext.resume().catch(() => {});
              };
              audioContext.addEventListener('statechange', onContextStateChange);
              const rebindMicSource = () => {
                const current = session;
                if (!current || current.cleaned) return;
                const next = localMicrophoneTrack(room, LK);
                if (!next || !shouldRebindMicSource(current.micTrack, next)) return;
                try {
                  const nextSource = audioContext.createMediaStreamSource(new MediaStream([next]));
                  try {
                    current.source.disconnect();
                  } catch {}
                  try {
                    current.micTrack.removeEventListener('ended', current.onTrackEnded);
                  } catch {}
                  nextSource.connect(processor);
                  current.source = nextSource;
                  current.micTrack = next;
                  next.addEventListener('ended', current.onTrackEnded);
                } catch {}
              };
              const onTrackEnded = () => rebindMicSource();
              mediaTrack.addEventListener('ended', onTrackEnded);
              session = {
                ws,
                audioContext,
                source,
                processor,
                silenceGain,
                micTrack: mediaTrack,
                micTrackWatch: setInterval(rebindMicSource, REALTIME_MIC_TRACK_WATCH_MS),
                onTrackEnded,
                onContextStateChange,
                heartbeat: setInterval(() => {
                  try {
                    if (
                      ws.readyState === WebSocket.OPEN &&
                      ws.bufferedAmount > REALTIME_MAX_BUFFERED_BYTES
                    ) {
                      ws.close();
                    } else if (ws.readyState === WebSocket.OPEN) {
                      ws.send(JSON.stringify({type: 'ping', at_ms: Date.now()}));
                    }
                  } catch {
                    try {
                      ws.close();
                    } catch {}
                  }
                }, 15000),
                cleaned: false,
              };
              run.session = session;
              pendingAudioContext = null;
              pendingSource = null;
              pendingProcessor = null;
              pendingSilenceGain = null;
              setRealtimeTone('live');
              setRealtimeStatus(t('call.liveCaptionsReady'));
              let disconnected!: () => void;
              const disconnectedPromise = new Promise<void>((resolve) => {
                disconnected = resolve;
              });
              const handleDisconnect = () => disconnected();
              ws.addEventListener('close', handleDisconnect, {once: true});
              ws.addEventListener('error', handleDisconnect, {once: true});
              ws.addEventListener('message', (event) => {
                if (!active() || run.session !== session) return;
                let message: Record<string, any>;
                try {
                  message = JSON.parse(String(event.data || '{}'));
                } catch {
                  return;
                }
                if (message.type === 'realtime_transcription_status') {
                  const backendStatus = String(message.status || '').toLowerCase();
                  if (backendStatus === 'listening') {
                    setRealtimeTone('live');
                    setRealtimeStatus(t('call.liveCaptionsListening'));
                  } else if (backendStatus === 'connected' || backendStatus === 'starting') {
                    setRealtimeTone('live');
                    setRealtimeStatus(t('call.liveCaptionsReady'));
                  } else if (backendStatus === 'disabled') {
                    run.permanentFailure = true;
                    setRealtimeTone('degraded');
                    setRealtimeStatus(t('call.liveCaptionsDegraded'));
                    try {
                      ws.close();
                    } catch {}
                  } else if (backendStatus === 'error' || backendStatus === 'failed') {
                    setRealtimeTone('pending');
                    setRealtimeStatus(t('call.liveCaptionsRetrying'));
                    try {
                      ws.close();
                    } catch {}
                  }
                  return;
                }
                if (message.type !== 'realtime_caption') return;
                const text = String(message.text || '')
                  .replace(/\s+/g, ' ')
                  .trim();
                if (!text) return;
                const next: RealtimeCaption = {
                  username:
                    String(message.username || '').replace(/^@+/, '') || t('call.unknownSpeaker'),
                  text,
                  startMs: callCaptionOffsetMs(message),
                  timelineMs: callCaptionTimelineMs(message),
                  streamId: String(message.stream_id || ''),
                  sequence: callCaptionSequence(message),
                  final: message.final !== false,
                };
                setCaptions((previous) => {
                  const withoutInterim = previous.filter(
                    (item) =>
                      item.final ||
                      item.streamId !== next.streamId ||
                      item.username !== next.username,
                  );
                  const merged =
                    next.final &&
                    withoutInterim.some(
                      (item) =>
                        item.streamId === next.streamId &&
                        item.sequence === next.sequence &&
                        item.timelineMs === next.timelineMs &&
                        item.text === next.text,
                    )
                      ? withoutInterim
                      : [...withoutInterim, next];
                  return merged
                    .sort((a, b) => a.timelineMs - b.timelineMs || a.sequence - b.sequence)
                    .slice(-8);
                });
              });
              processor.onaudioprocess = (event) => {
                if (!active() || run.session !== session) return;
                const action = realtimeFrameAction({
                  wsOpen: ws.readyState === WebSocket.OPEN,
                  micEnabled: micEnabledRef.current,
                  bufferedAmount: ws.bufferedAmount,
                  maxBufferedBytes: REALTIME_MAX_BUFFERED_BYTES,
                });
                if (action === 'skip') return;
                if (action === 'close') {
                  try {
                    ws.close();
                  } catch {}
                  return;
                }
                const pcm = downsampleFloat32ToInt16Pcm(
                  event.inputBuffer.getChannelData(0),
                  audioContext.sampleRate,
                );
                if (!pcm.byteLength) return;
                if (action === 'send-silence') new Int16Array(pcm).fill(0);
                try {
                  ws.send(pcm);
                } catch {
                  try {
                    ws.close();
                  } catch {}
                }
              };
              ws.send(new Int16Array(REALTIME_BOOTSTRAP_SAMPLES).buffer);
              await disconnectedPromise;
            } catch {
            } finally {
              cleanupRealtimeSession(session, false);
              if (!session && pendingWs) {
                try {
                  pendingWs.close();
                } catch {}
              }
              if (!session) {
                if (pendingProcessor) pendingProcessor.onaudioprocess = null;
                try {
                  pendingProcessor?.disconnect();
                } catch {}
                try {
                  pendingSource?.disconnect();
                } catch {}
                try {
                  pendingSilenceGain?.disconnect();
                } catch {}
                pendingAudioContext?.close().catch(() => {});
              }
              if (run.session === session) run.session = null;
            }
            if (run.permanentFailure) break;
          }
          if (active()) {
            setRealtimeTone('degraded');
            setRealtimeStatus(t('call.liveCaptionsDegraded'));
          }
          if (realtimeRunRef.current === run) realtimeRunRef.current = null;
        })();
      },
      [cleanupRealtimeSession, t],
    );
    useEffect(
      () => () => {
        roomConnectedRef.current = false;
        stopRealtimeTranscription();
        const room = roomRef.current;
        roomRef.current = null;
        if (room) Promise.resolve(room.disconnect()).catch(() => {});
        audioEls.current.forEach((element) => element.remove());
        audioEls.current = [];
        screenVideoEls.current.forEach(({element}) => element.remove());
        screenVideoEls.current.clear();
      },
      [stopRealtimeTranscription],
    );
    const toggleMicrophone = useCallback(async () => {
      if (Platform.OS !== 'web' || micChanging) return;
      const next = !micEnabledRef.current;
      applyMicState(next);
      setMicError('');
      const room = roomRef.current;
      if (!roomConnectedRef.current || !room) return;
      setMicChanging(true);
      try {
        await room.localParticipant.setMicrophoneEnabled(
          next,
          next ? MICROPHONE_OPTIONS : undefined,
        );
        const actual = room.localParticipant.isMicrophoneEnabled;
        applyMicState(typeof actual === 'boolean' ? actual : next);
      } catch (error: any) {
        const actual = room.localParticipant?.isMicrophoneEnabled;
        applyMicState(typeof actual === 'boolean' ? actual : !next);
        setMicError(
          t('call.microphoneFailed', {
            message: String(error?.message || error),
          }),
        );
      } finally {
        setMicChanging(false);
      }
    }, [applyMicState, micChanging, t]);
    const teardownRoom = useCallback(async () => {
      hangupStartedRef.current = true;
      roomConnectedRef.current = false;
      stopRealtimeTranscription();
      stopRingback();
      const room = roomRef.current;
      try {
        await room?.localParticipant?.setScreenShareEnabled(false);
      } catch {}
      try {
        await room?.disconnect();
      } catch {}
      if (roomRef.current === room) roomRef.current = null;
      audioEls.current.forEach((el) => el.remove());
      audioEls.current = [];
      clearScreenVideos();
      setScreenSharing(false);
      setScreenShareChanging(false);
      setScreenShareError('');
      setMicChanging(false);
      setMicError('');
      setDeviceMenuOpen(false);
      setDeviceError('');
    }, [clearScreenVideos, stopRealtimeTranscription, stopRingback]);
    const doHangup = useCallback(
      async (reason: CallEndReason = 'hangup') => {
        if (hangupStartedRef.current) return;
        hangupStartedRef.current = true;
        const phase = uiRef.current.phase;
        const finalReason: CallEndReason =
          reason === 'hangup' && phase === 'dialing'
            ? 'cancelled'
            : reason === 'peer_hangup' && !hadRemoteRef.current
              ? 'no_answer'
              : reason;
        dispatchUi({type: 'end', reason: finalReason});
        if (Platform.OS !== 'web') {
          stopRingback();
          webRef.current?.injectJavaScript('window.JCLAW.hangup();true;');
          onEvent?.({type: 'disconnected', notifyServer: true, reason: 'user-hangup'});
          return;
        }
        if (!hadRemoteRef.current) playEndTone();
        await teardownRoom();
        onEvent?.({type: 'disconnected', notifyServer: true, reason: 'user-hangup'});
      },
      [dispatchUi, onEvent, stopRingback, teardownRoom],
    );
    const abandonCall = useCallback(
      async (reason: 'reconnect-timeout' | 'peer-lost') => {
        if (hangupStartedRef.current) return;
        await teardownRoom();
        onEventRef.current?.({type: 'disconnected', notifyServer: reason === 'peer-lost', reason});
      },
      [teardownRoom],
    );
    const abandonCallRef = useRef(abandonCall);
    abandonCallRef.current = abandonCall;
    const uiActive = ui.phase !== 'idle';
    useEffect(() => {
      if (!uiActive) return undefined;
      const timer = setInterval(() => {
        const previous = uiRef.current;
        const next = dispatchUi({type: 'tick'});
        setNow(Date.now());
        if (previous.phase === 'reconnecting' && next.phase === 'failed')
          void abandonCallRef.current('reconnect-timeout');
        else if (previous.phase === 'peer_unstable' && next.phase === 'ended')
          void abandonCallRef.current('peer-lost');
      }, 1000);
      return () => clearInterval(timer);
    }, [dispatchUi, uiActive]);
    useEffect(() => {
      if (visible || !isTerminalPhase(ui.phase)) return undefined;
      const view = callUiView(ui);
      if (!view.dismissAfter) return undefined;
      const timer = setTimeout(
        () => {
          if (uiRef.current === ui) dispatchUi({type: 'reset'});
        },
        Math.max(0, view.dismissAfter - Date.now()),
      );
      return () => clearTimeout(timer);
    }, [dispatchUi, ui, visible]);
    useEffect(() => {
      if (!visible && ui.phase !== 'idle' && !isTerminalPhase(ui.phase))
        dispatchUi({type: 'reset'});
    }, [dispatchUi, ui.phase, visible]);
    const refreshAudioDevices = useCallback(async () => {
      const mediaDevices = typeof navigator === 'undefined' ? undefined : navigator.mediaDevices;
      if (!mediaDevices?.enumerateDevices) return;
      try {
        const list = await mediaDevices.enumerateDevices();
        setAudioDevices(groupAudioDevices(list, (index) => t('call.deviceUnnamed', {index})));
      } catch {
        setAudioDevices({inputs: [], outputs: []});
      }
      const room = roomRef.current;
      setActiveDevices({
        input: String(room?.getActiveDevice?.('audioinput') || ''),
        output: String(room?.getActiveDevice?.('audiooutput') || ''),
      });
    }, [t]);
    const switchAudioDevice = useCallback(
      async (device: CallAudioDevice) => {
        const room = roomRef.current;
        if (!room?.switchActiveDevice) return;
        setDeviceError('');
        try {
          await room.switchActiveDevice(device.kind, device.deviceId);
          setActiveDevices((current) =>
            device.kind === 'audioinput'
              ? {...current, input: device.deviceId}
              : {...current, output: device.deviceId},
          );
        } catch (error: any) {
          setDeviceError(t('call.deviceSwitchFailed', {message: String(error?.message || error)}));
        }
      },
      [t],
    );
    useEffect(() => {
      if (!deviceMenuOpen) return undefined;
      void refreshAudioDevices();
      const mediaDevices = typeof navigator === 'undefined' ? undefined : navigator.mediaDevices;
      const onChange = () => {
        void refreshAudioDevices();
      };
      mediaDevices?.addEventListener?.('devicechange', onChange);
      return () => mediaDevices?.removeEventListener?.('devicechange', onChange);
    }, [deviceMenuOpen, refreshAudioDevices]);
    const toggleScreenShare = useCallback(async () => {
      const room = roomRef.current;
      if (Platform.OS !== 'web' || !room || screenShareChanging) return;
      const next = !screenSharing;
      setScreenShareChanging(true);
      setScreenShareError('');
      try {
        await room.localParticipant.setScreenShareEnabled(next, next ? {audio: true} : undefined);
        setScreenSharing(next);
        onEvent?.({type: 'screen-share', active: next, local: true});
      } catch (error: any) {
        setScreenShareError(
          t('call.screenShareFailed', {
            message: String(error?.message || error),
          }),
        );
      } finally {
        setScreenShareChanging(false);
      }
    }, [onEvent, screenShareChanging, screenSharing, t]);
    React.useImperativeHandle(
      ref,
      () => ({
        connect: async (url, token, realtimeContext) => {
          const resuming = isLivePhase(uiRef.current.phase);
          hangupStartedRef.current = false;
          roomConnectedRef.current = false;
          stopRealtimeTranscription();
          peerQualityRef.current.clear();
          if (resuming) {
            dispatchUi({type: 'reconnecting'});
          } else {
            dispatchUi({type: 'reset'});
            if (realtimeContext?.isIncoming) dispatchUi({type: 'incoming'});
            else dispatchUi({type: 'dial'});
            if (realtimeContext?.isIncoming) dispatchUi({type: 'accept'});
            hadRemoteRef.current = false;
            isGroupRef.current = (realtimeContext?.participants?.length ?? 0) > 2;
            setSelfUsername(canonicalCallUsername(String(realtimeContext?.currentUsername || '')));
            setCaptions([]);
            setRealtimeStatus('');
            setRealtimeTone('pending');
            setRosterOpen(false);
            setMinimized(false);
            setCaptionsHidden(false);
            setDeviceMenuOpen(false);
            setRoster(
              (realtimeContext?.participants || []).map((person) => ({
                username: canonicalCallUsername(person.username),
                displayName: person.displayName || person.username,
                state:
                  person.username.toLowerCase() ===
                  String(realtimeContext?.currentUsername || '').toLowerCase()
                    ? 'connected'
                    : 'ringing',
              })),
            );
            applyMicState(true);
          }
          setMicChanging(false);
          setMicError('');
          if (Platform.OS !== 'web') {
            webRef.current?.injectJavaScript(
              `window.JCLAW.connect(${JSON.stringify(url)}, ${JSON.stringify(token)});true;`,
            );
            return;
          }
          let stage: 'sdk' | 'connect' = 'sdk';
          let room: any = null;
          try {
            stopRingback();
            if (!resuming && !realtimeContext?.isIncoming) ringbackRef.current = playRingback();
            const LK = await loadLiveKit();
            stage = 'connect';
            room = new LK.Room({adaptiveStream: true, dynacast: true});
            roomRef.current = room;
            const stale = () => roomRef.current !== room;
            const syncPresence = () => {
              if (stale()) return;
              const remote = room.remoteParticipants?.size ?? 0;
              if (remote > 1) isGroupRef.current = true;
              if (remote > 0) {
                hadRemoteRef.current = true;
                stopRingback();
                dispatchUi(
                  uiRef.current.phase === 'peer_unstable'
                    ? {type: 'peer_joined'}
                    : {type: 'connected'},
                );
              } else if (hadRemoteRef.current && !isGroupRef.current) {
                dispatchUi({type: 'peer_left'});
              }
            };
            room.on(LK.RoomEvent.Connected, () => {
              syncPresence();
              onEvent?.({type: 'connected'});
            });
            room.on(LK.RoomEvent.ParticipantConnected, (participant: any) => {
              void startRealtimeTranscription(room, LK, realtimeContext);
              syncPresence();
              updateRosterParticipant(
                String(participant?.identity || participant?.name || ''),
                'connected',
                false,
              );
              onEvent?.({
                type: 'participant',
                sid: String(participant?.sid || participant?.identity || ''),
                remoteCount: room.remoteParticipants?.size ?? 1,
              });
            });
            room.on(LK.RoomEvent.ParticipantDisconnected, (participant: any) => {
              updateRosterParticipant(
                String(participant?.identity || participant?.name || ''),
                'left',
              );
              peerQualityRef.current.delete(
                String(participant?.identity || participant?.sid || ''),
              );
              syncPresence();
            });
            room.on(LK.RoomEvent.Reconnecting, () => {
              if (!stale()) dispatchUi({type: 'reconnecting'});
            });
            room.on(LK.RoomEvent.SignalReconnecting, () => {
              if (!stale()) dispatchUi({type: 'reconnecting'});
            });
            room.on(LK.RoomEvent.Reconnected, () => {
              if (stale()) return;
              dispatchUi({type: 'reconnected'});
              syncPresence();
            });
            room.on(LK.RoomEvent.ConnectionQualityChanged, (quality: unknown, participant: any) => {
              if (stale()) return;
              const value = fromLiveKitQuality(quality);
              if (participant === room.localParticipant || participant?.isLocal) {
                dispatchUi({type: 'quality', self: value});
                return;
              }
              peerQualityRef.current.set(
                String(participant?.identity || participant?.sid || ''),
                value,
              );
              dispatchUi({
                type: 'quality',
                peer: worstCallQuality(peerQualityRef.current.values()),
              });
            });
            room.on(LK.RoomEvent.Disconnected, () => {
              if (stale()) return;
              roomConnectedRef.current = false;
              stopRealtimeTranscription();
              stopRingback();
              roomRef.current = null;
              audioEls.current.forEach((el) => el.remove());
              audioEls.current = [];
              clearScreenVideos();
              setScreenSharing(false);
              setScreenShareChanging(false);
              if (!hangupStartedRef.current) {
                dispatchUi({type: 'reconnecting'});
                onEvent?.({
                  type: 'disconnected',
                  notifyServer: false,
                  reason: 'network-disconnected',
                });
              }
            });
            room.on(
              LK.RoomEvent.TrackSubscribed,
              (track: any, publication: any, participant: any) => {
                if (track.kind === 'audio')
                  updateRosterParticipant(
                    String(participant?.identity || participant?.name || ''),
                    'connected',
                    !!publication?.isMuted,
                  );
                if (track.kind === 'audio' && typeof document !== 'undefined') {
                  const el = track.attach() as HTMLAudioElement;
                  el.autoplay = true;
                  (el as any).playsInline = true;
                  document.body.appendChild(el);
                  audioEls.current.push(el);
                }
                const source = publication?.source ?? track?.source;
                const isScreenVideo =
                  track.kind === 'video' &&
                  (source === LK.Track?.Source?.ScreenShare ||
                    source === 3 ||
                    ['screen_share', 'screenshare'].includes(String(source || '').toLowerCase()));
                if (isScreenVideo && typeof document !== 'undefined') {
                  const key = String(
                    track.sid ||
                      publication?.trackSid ||
                      `${participant?.sid || participant?.identity || 'remote'}-screen`,
                  );
                  const el = track.attach() as HTMLVideoElement;
                  el.autoplay = true;
                  el.playsInline = true;
                  el.style.width = '100%';
                  el.style.height = '100%';
                  el.style.minWidth = '0';
                  el.style.minHeight = '0';
                  el.style.objectFit = 'contain';
                  el.style.background = colors.surfaceCall;
                  screenVideoEls.current.get(key)?.element.remove();
                  screenVideoEls.current.set(key, {
                    element: el,
                    participant: String(participant?.identity || participant?.name || ''),
                  });
                  if (screenHostRef.current) screenHostRef.current.appendChild(el);
                  refreshRemoteScreenShare();
                  onEvent?.({
                    type: 'screen-share',
                    active: true,
                    participant: String(participant?.identity || participant?.name || ''),
                  });
                }
              },
            );
            room.on(
              LK.RoomEvent.TrackUnsubscribed,
              (track: any, publication: any, participant: any) => {
                const key = String(
                  track?.sid ||
                    publication?.trackSid ||
                    `${participant?.sid || participant?.identity || 'remote'}-screen`,
                );
                const screen = screenVideoEls.current.get(key);
                if (screen) {
                  screen.element.remove();
                  screenVideoEls.current.delete(key);
                  refreshRemoteScreenShare();
                  onEvent?.({
                    type: 'screen-share',
                    active: false,
                    participant: screen.participant,
                  });
                }
                track?.detach?.().forEach((element: HTMLElement) => element.remove());
              },
            );
            room.on(LK.RoomEvent.TrackMuted, (_publication: any, participant: any) => {
              updateRosterParticipant(
                String(participant?.identity || participant?.name || ''),
                'connected',
                true,
              );
            });
            room.on(LK.RoomEvent.TrackUnmuted, (_publication: any, participant: any) => {
              updateRosterParticipant(
                String(participant?.identity || participant?.name || ''),
                'connected',
                false,
              );
            });
            room.on(LK.RoomEvent.LocalTrackPublished, (publication: any) => {
              const source = publication?.source;
              if (
                source === LK.Track?.Source?.ScreenShare ||
                source === 3 ||
                String(source || '').toLowerCase() === 'screen_share'
              ) {
                setScreenSharing(true);
              }
            });
            room.on(LK.RoomEvent.LocalTrackUnpublished, (publication: any) => {
              const source = publication?.source;
              if (
                source === LK.Track?.Source?.ScreenShare ||
                source === 3 ||
                String(source || '').toLowerCase() === 'screen_share'
              ) {
                setScreenSharing(false);
                onEvent?.({type: 'screen-share', active: false, local: true});
              }
            });
            await room.connect(url, token, LIVEKIT_CONNECT_OPTIONS);
            roomConnectedRef.current = true;
            const desiredMicEnabled = micEnabledRef.current;
            try {
              await room.localParticipant.setMicrophoneEnabled(
                desiredMicEnabled,
                desiredMicEnabled ? MICROPHONE_OPTIONS : undefined,
              );
              const actual = room.localParticipant.isMicrophoneEnabled;
              applyMicState(typeof actual === 'boolean' ? actual : desiredMicEnabled);
            } catch (error: any) {
              const actual = room.localParticipant?.isMicrophoneEnabled;
              applyMicState(typeof actual === 'boolean' ? actual : false);
              setMicError(
                t('call.microphoneFailed', {
                  message: String(error?.message || error),
                }),
              );
            }
            if (
              shouldStartRealtimeOnConnect({
                isIncoming: realtimeContext?.isIncoming,
                remoteCount: room.remoteParticipants?.size ?? 0,
              })
            ) {
              void startRealtimeTranscription(room, LK, realtimeContext);
            }
            syncPresence();
            room.remoteParticipants?.forEach?.((participant: any) =>
              updateRosterParticipant(
                String(participant?.identity || participant?.name || ''),
                'connected',
              ),
            );
            if ((room.remoteParticipants?.size ?? 0) > 0) {
              onEvent?.({
                type: 'participant',
                sid: 'existing',
                remoteCount: room.remoteParticipants?.size ?? 0,
              });
            }
          } catch (e: any) {
            roomConnectedRef.current = false;
            stopRingback();
            const message = String(e?.message || e);
            if (room && roomRef.current === room) {
              roomRef.current = null;
              Promise.resolve(room.disconnect()).catch(() => {});
            }
            if (resuming && !hangupStartedRef.current) {
              onEvent?.({
                type: 'disconnected',
                notifyServer: false,
                reason: 'network-disconnected',
              });
              return;
            }
            playEndTone();
            const failReason = connectFailReason(e, stage);
            dispatchUi({type: 'fail', reason: failReason});
            onEvent?.({type: 'error', message, failReason});
          }
        },
        hangup: doHangup,
      }),
      [
        applyMicState,
        clearScreenVideos,
        dispatchUi,
        doHangup,
        onEvent,
        refreshRemoteScreenShare,
        startRealtimeTranscription,
        stopRealtimeTranscription,
        stopRingback,
        t,
        updateRosterParticipant,
      ],
    );
    const failureRef = useRef(failure);
    failureRef.current = failure;
    const failureId = failure?.id ?? 0;
    const failureState = useMemo(() => {
      const current = failureRef.current;
      if (!current) return null;
      const at = Date.now();
      return reduceCallUi(
        reduceCallUi(initialCallUiState(at), {type: 'dial'}, at),
        current.outcome,
        at,
      );
    }, [failureId]);
    useEffect(() => {
      if (failureId && isTerminalPhase(uiRef.current.phase)) dispatchUi({type: 'reset'});
    }, [dispatchUi, failureId]);
    useEffect(() => {
      if (!failureState) return undefined;
      const view = callUiView(failureState);
      const timer = setTimeout(
        () => failureRef.current?.onDismiss(),
        Math.max(0, view.dismissAfter - Date.now()),
      );
      return () => clearTimeout(timer);
    }, [failureState]);
    function handleMessage(e: WebViewMessageEvent) {
      try {
        onEvent?.(JSON.parse(e.nativeEvent.data) as CallBridgeMessage);
      } catch {}
    }
    const view = callUiView(ui);
    const others = roster.filter(
      (person) => person.username.toLowerCase() !== selfUsername.toLowerCase(),
    );
    const groupCall = isGroupRef.current || others.length > 1;
    const peer = others[0];
    const callTitle = groupCall
      ? t('call.groupCallTitle', {count: Math.max(roster.length, others.length + 1)})
      : peer?.displayName || t('call.noticeTitle');
    function renderTerminal(
      state: CallUiState,
      options: {
        name?: string;
        message?: string;
        onRedial?: () => void;
        onDismiss: () => void;
      },
    ) {
      const terminalView = callUiView(state);
      const duration =
        state.connectedAt > 0 ? formatCallDuration(state.since - state.connectedAt) : '';
      const message = state.phase === 'failed' ? options.message || '' : '';
      return (
        <View style={styles.callLayer} pointerEvents="box-none">
          <View style={[styles.floatGroup, {left: floatingPosition.x, top: floatingPosition.y}]}>
            <View style={styles.float}>
              <StatusDot tone={terminalView.tone} pulse={false} />
              <View style={styles.headerText}>
                {options.name ? (
                  <Text style={styles.callName} numberOfLines={1}>
                    {options.name}
                  </Text>
                ) : null}
                <Text
                  style={[
                    styles.terminalLabel,
                    terminalView.tone === 'danger' && styles.terminalLabelDanger,
                  ]}
                  accessibilityRole="alert"
                  numberOfLines={2}
                >
                  {t(terminalView.labelKey)}
                  {duration ? ` · ${duration}` : ''}
                </Text>
              </View>
              {terminalView.canRedial && options.onRedial ? (
                <Pressable
                  accessibilityRole="button"
                  accessibilityLabel={t('call.redial')}
                  style={styles.floatRedial}
                  onPress={options.onRedial}
                >
                  <Icon name="phone" size={15} color={colors.onCall} />
                  <Text style={styles.floatRedialText}>{t('call.redial')}</Text>
                </Pressable>
              ) : null}
              <Pressable
                accessibilityRole="button"
                accessibilityLabel={t('common.close')}
                style={styles.floatControl}
                onPress={options.onDismiss}
              >
                <Icon name="close" size={16} color={colors.onCall} />
              </Pressable>
            </View>
            {message ? <Text style={styles.failureMessage}>{message}</Text> : null}
          </View>
        </View>
      );
    }
    const deviceIsActive = (list: CallAudioDevice[], active: string, device: CallAudioDevice) => {
      if (active) return active === device.deviceId;
      return list.some((item) => item.deviceId === 'default')
        ? device.deviceId === 'default'
        : list[0] === device;
    };
    function renderDeviceGroup(heading: string, list: CallAudioDevice[], active: string) {
      if (!list.length) return null;
      return (
        <View style={styles.deviceGroup}>
          <Text style={styles.deviceHeading}>{heading}</Text>
          {list.map((device) => {
            const selected = deviceIsActive(list, active, device);
            return (
              <Pressable
                key={`${device.kind}-${device.deviceId}`}
                accessibilityRole="button"
                accessibilityState={{selected}}
                style={styles.deviceRow}
                onPress={() => {
                  void switchAudioDevice(device);
                }}
              >
                <Text
                  style={[styles.deviceLabel, selected && styles.deviceLabelActive]}
                  numberOfLines={1}
                >
                  {device.label}
                </Text>
                {selected ? <Icon name="check" size={14} color={colors.green} /> : null}
              </Pressable>
            );
          })}
        </View>
      );
    }
    if (Platform.OS === 'web') {
      if (failure && !visible) {
        if (!failureState) return null;
        return renderTerminal(failureState, {
          message: failure.message,
          onRedial: failure.onRedial,
          onDismiss: failure.onDismiss,
        });
      }
      if (!visible) {
        if (isTerminalPhase(ui.phase)) {
          return renderTerminal(ui, {
            name: callTitle,
            onDismiss: () => dispatchUi({type: 'reset'}),
          });
        }
        return null;
      }
      const canStartScreenShare =
        typeof navigator !== 'undefined' &&
        typeof navigator.mediaDevices?.getDisplayMedia === 'function';
      const statusText = view.showTimer
        ? formatCallDuration(callElapsedMs(ui, now))
        : t(view.labelKey);
      const showCaptions = !captionsHidden && !!(realtimeStatus || captions.length);
      const connectedPeople = roster.filter(
        (person) =>
          person.state === 'connected' &&
          person.username.toLowerCase() !== selfUsername.toLowerCase(),
      );
      const micButton = (
        <Pressable
          accessibilityLabel={micEnabled ? t('call.mute') : t('call.unmute')}
          accessibilityRole="button"
          disabled={micChanging}
          style={[
            styles.floatControl,
            !micEnabled && styles.floatMicMuted,
            micChanging && styles.floatControlDisabled,
          ]}
          onPress={toggleMicrophone}
        >
          <Icon
            name={micEnabled ? 'mic' : 'micOff'}
            size={18}
            color={micEnabled ? colors.onCall : colors.surfaceCall}
          />
        </Pressable>
      );
      const hangupButton = (
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={t('call.hangup')}
          style={styles.floatHangup}
          onPress={() => {
            void doHangup();
          }}
        >
          <Icon name="phone" size={18} color={colors.onCall} />
        </Pressable>
      );
      return (
        <View style={styles.callLayer} pointerEvents="box-none">
          {!minimized && remoteScreenShare.count > 0 ? (
            <View style={styles.screenStage}>
              <View ref={setScreenHost} style={styles.screenHost} />
              {remoteScreenShare.participant ? (
                <Text style={styles.screenParticipant} numberOfLines={1}>
                  {remoteScreenShare.participant}
                </Text>
              ) : null}
            </View>
          ) : null}
          {screenShareError || micError ? (
            <Text style={styles.screenError}>{screenShareError || micError}</Text>
          ) : null}
          <View
            ref={(node) => {
              floatingGroupRef.current = node as unknown as HTMLElement | null;
            }}
            style={[
              styles.floatGroup,
              minimized && styles.floatGroupMinimized,
              {left: floatingPosition.x, top: floatingPosition.y},
            ]}
          >
            <View style={[styles.float, minimized && styles.floatMinimized]}>
              <View
                ref={(node) => {
                  floatingDragHandleRef.current = node as unknown as HTMLElement | null;
                }}
                style={styles.floatDragHandle}
              >
                {!minimized ? (
                  groupCall && connectedPeople.length > 1 ? (
                    <View style={styles.avatarStack}>
                      {connectedPeople.slice(0, 3).map((person, index) => (
                        <View
                          key={person.username}
                          style={[
                            styles.avatarStackItem,
                            {marginLeft: index ? -10 : 0, zIndex: 3 - index},
                          ]}
                        >
                          <Avatar name={person.displayName} username={person.username} size={30} />
                        </View>
                      ))}
                    </View>
                  ) : (
                    <Avatar name={callTitle} username={peer?.username} size={36} />
                  )
                ) : null}
                <View style={styles.headerText}>
                  <Text style={styles.callName} numberOfLines={1}>
                    {callTitle}
                  </Text>
                  <View style={styles.statusRow}>
                    <StatusDot tone={view.tone} pulse={view.pulse} />
                    <Text
                      style={[
                        styles.floatStatus,
                        view.tone === 'pending' && styles.floatStatusPending,
                      ]}
                      accessibilityLabel={t(view.labelKey)}
                      numberOfLines={1}
                    >
                      {statusText}
                    </Text>
                  </View>
                </View>
              </View>
              {!minimized ? (
                <SignalBars
                  bars={view.bars}
                  label={t('call.signal', {bars: Math.max(0, view.bars)})}
                />
              ) : null}
              {minimized ? micButton : null}
              <Pressable
                accessibilityRole="button"
                accessibilityLabel={minimized ? t('call.expand') : t('call.minimize')}
                style={styles.floatMinimize}
                onPress={() => {
                  setMinimized((value) => !value);
                  setRosterOpen(false);
                  setDeviceMenuOpen(false);
                }}
              >
                <Icon
                  name={minimized ? 'chevronUp' : 'chevronDown'}
                  size={17}
                  color={colors.onCall}
                />
              </Pressable>
              {minimized ? hangupButton : null}
            </View>
            {view.bannerKey ? (
              <View style={styles.banner} accessibilityRole="alert">
                <Text style={styles.bannerText} numberOfLines={1}>
                  {t(view.bannerKey)}
                </Text>
              </View>
            ) : null}
            {!minimized ? (
              <>
                <View style={styles.controls}>
                  {micButton}
                  <Pressable
                    accessibilityRole="button"
                    accessibilityLabel={t('call.audioDevices')}
                    style={[
                      styles.floatControl,
                      styles.floatControlWide,
                      deviceMenuOpen && styles.floatControlActive,
                    ]}
                    onPress={() => setDeviceMenuOpen((open) => !open)}
                  >
                    <Icon
                      name="volume"
                      size={18}
                      color={deviceMenuOpen ? colors.surfaceCall : colors.onCall}
                    />
                    <Icon
                      name="chevronDown"
                      size={11}
                      color={deviceMenuOpen ? colors.surfaceCall : colors.onCallMuted}
                    />
                  </Pressable>
                  <Pressable
                    accessibilityRole="button"
                    accessibilityLabel={t('call.viewMembers')}
                    style={[styles.floatControl, rosterOpen && styles.floatControlActive]}
                    onPress={() => setRosterOpen((open) => !open)}
                  >
                    <Icon
                      name="user"
                      size={18}
                      color={rosterOpen ? colors.surfaceCall : colors.onCall}
                    />
                    {roster.length > 1 ? (
                      <Text style={styles.memberBadge}>{roster.length}</Text>
                    ) : null}
                  </Pressable>
                  <Pressable
                    accessibilityRole="button"
                    accessibilityLabel={t('call.captions')}
                    style={[styles.floatControl, showCaptions && styles.floatControlActive]}
                    onPress={() => setCaptionsHidden((hidden) => !hidden)}
                  >
                    <Icon
                      name="message"
                      size={18}
                      color={showCaptions ? colors.surfaceCall : colors.onCall}
                    />
                  </Pressable>
                  {canStartScreenShare ? (
                    <Pressable
                      accessibilityRole="button"
                      accessibilityLabel={
                        screenSharing ? t('call.stopScreenShare') : t('call.startScreenShare')
                      }
                      disabled={screenShareChanging}
                      style={[
                        styles.floatControl,
                        screenSharing && styles.floatControlActive,
                        screenShareChanging && styles.floatControlDisabled,
                      ]}
                      onPress={toggleScreenShare}
                    >
                      <Icon
                        name="monitor"
                        size={18}
                        color={screenSharing ? colors.surfaceCall : colors.onCall}
                      />
                    </Pressable>
                  ) : null}
                  <View style={styles.controlsSpacer} />
                  {hangupButton}
                </View>
                <View style={styles.floatContent}>
                  {deviceMenuOpen ? (
                    <View style={styles.devicePanel}>
                      {renderDeviceGroup(
                        t('call.microphoneDevices'),
                        audioDevices.inputs,
                        activeDevices.input,
                      )}
                      {renderDeviceGroup(
                        t('call.speakerDevices'),
                        audioDevices.outputs,
                        activeDevices.output,
                      )}
                      {!audioDevices.inputs.length && !audioDevices.outputs.length ? (
                        <Text style={styles.captionStatus}>{t('call.noAudioDevices')}</Text>
                      ) : null}
                      {deviceError ? <Text style={styles.deviceError}>{deviceError}</Text> : null}
                    </View>
                  ) : null}
                  {joinRequests.length ? (
                    <View style={styles.joinRequestPanel}>
                      <Text style={styles.joinRequestTitle}>{t('calls.join_request_title')}</Text>
                      {joinRequests.map((request) => (
                        <View key={request.username} style={styles.joinRequestRow}>
                          <Avatar
                            name={request.displayName}
                            username={request.username}
                            size={32}
                          />
                          <Text style={styles.joinRequestName} numberOfLines={1}>
                            {request.displayName}
                          </Text>
                          <Pressable
                            style={styles.joinRequestDecline}
                            onPress={() => onJoinDecision?.(request.username, false)}
                          >
                            <Icon name="close" size={15} color={colors.onCallMuted} />
                          </Pressable>
                          <Pressable
                            style={styles.joinRequestApprove}
                            onPress={() => onJoinDecision?.(request.username, true)}
                          >
                            <Text style={styles.joinRequestApproveText}>
                              {t('calls.join_approve')}
                            </Text>
                          </Pressable>
                        </View>
                      ))}
                    </View>
                  ) : null}
                  {notice ? (
                    <View style={styles.captionPanel}>
                      <Text style={styles.captionStatus}>{notice}</Text>
                    </View>
                  ) : null}
                  {showCaptions ? (
                    <View style={styles.captionPanel}>
                      <View style={styles.sectionHeader}>
                        <View
                          style={[
                            styles.captionLiveDot,
                            realtimeTone === 'pending' && styles.captionLiveDotPending,
                            realtimeTone === 'degraded' && styles.captionLiveDotDegraded,
                          ]}
                        />
                        <Text style={styles.captionStatus}>
                          {realtimeStatus || t('call.liveCaptionsListening')}
                        </Text>
                      </View>
                      {captions.slice(-5).map((caption, index) => (
                        <View
                          key={`${caption.username}-${caption.startMs}-${index}`}
                          style={styles.captionLine}
                        >
                          <Text style={styles.captionTime}>
                            {formatCallOffset(caption.startMs)}
                          </Text>
                          <Text style={styles.captionText} numberOfLines={2}>
                            <Text style={styles.captionSpeaker}>{caption.username}：</Text>
                            {caption.text}
                          </Text>
                        </View>
                      ))}
                    </View>
                  ) : null}
                  {rosterOpen ? (
                    <View style={styles.rosterPanel}>
                      <View style={styles.rosterHeader}>
                        <Text style={styles.rosterTitle}>{t('call.members')}</Text>
                        <Text style={styles.rosterCount}>
                          {roster.filter((person) => person.state === 'connected').length}/
                          {roster.length}
                        </Text>
                      </View>
                      <ScrollView
                        style={styles.rosterList}
                        contentContainerStyle={styles.rosterListContent}
                      >
                        {roster.map((person) => (
                          <View key={person.username} style={styles.rosterRow}>
                            <View>
                              <Avatar
                                name={person.displayName}
                                username={person.username}
                                size={34}
                              />
                              <View
                                style={[
                                  styles.rosterPresence,
                                  person.state === 'connected' && styles.rosterPresenceConnected,
                                ]}
                              />
                            </View>
                            <View style={styles.rosterIdentity}>
                              <Text style={styles.rosterName} numberOfLines={1}>
                                {person.displayName}
                              </Text>
                              <Text style={styles.rosterUsername} numberOfLines={1}>
                                @{person.username}
                              </Text>
                            </View>
                            <Text
                              style={[
                                styles.rosterState,
                                person.state === 'connected' && styles.rosterStateConnected,
                              ]}
                            >
                              {person.state === 'connected'
                                ? t(person.muted ? 'call.memberMuted' : 'call.memberConnected')
                                : t(
                                    person.state === 'left'
                                      ? 'call.memberLeft'
                                      : 'call.memberRinging',
                                  )}
                            </Text>
                          </View>
                        ))}
                      </ScrollView>
                    </View>
                  ) : null}
                </View>
              </>
            ) : null}
          </View>
        </View>
      );
    }
    return (
      <View
        style={[styles.host, !visible && styles.hidden]}
        pointerEvents={visible ? 'auto' : 'none'}
      >
        <WebView
          ref={webRef}
          originWhitelist={['*']}
          source={{html: BRIDGE_HTML}}
          onMessage={handleMessage}
          style={styles.web}
        />
      </View>
    );
  },
);
const CALL_BUTTON = 40;
const styles = StyleSheet.create({
  host: {...StyleSheet.absoluteFillObject, backgroundColor: colors.surfaceCall},
  hidden: {width: 0, height: 0, opacity: 0},
  web: {flex: 1, backgroundColor: colors.surfaceCall},
  callLayer: {...StyleSheet.absoluteFillObject, zIndex: 100},
  joinRequestPanel: {
    width: '100%',
    padding: 12,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.callDivider,
  },
  joinRequestTitle: {fontSize: 12, color: colors.onCallMuted, marginBottom: 8},
  joinRequestRow: {height: 42, flexDirection: 'row', alignItems: 'center', gap: 8},
  joinRequestName: {flex: 1, fontSize: 14, color: colors.onCall},
  joinRequestDecline: {width: 30, height: 30, alignItems: 'center', justifyContent: 'center'},
  joinRequestApprove: {
    height: 30,
    paddingHorizontal: 12,
    borderRadius: 15,
    backgroundColor: colors.green,
    alignItems: 'center',
    justifyContent: 'center',
  },
  joinRequestApproveText: {fontSize: 12, fontWeight: '600', color: colors.onCall},
  screenStage: {
    position: 'absolute',
    right: 20,
    bottom: 84,
    width: 'min(720px, calc(100vw - 40px))' as any,
    maxHeight: 'calc(100vh - 124px)' as any,
    aspectRatio: 16 / 9,
    backgroundColor: colors.surfaceCall,
    borderRadius: 6,
    overflow: 'hidden',
    shadowColor: colors.text,
    shadowOpacity: 0.35,
    shadowRadius: 18,
    shadowOffset: {width: 0, height: 8},
  },
  screenHost: {...StyleSheet.absoluteFillObject},
  screenParticipant: {
    position: 'absolute',
    left: 12,
    bottom: 10,
    maxWidth: '70%',
    color: colors.onCall,
    fontSize: 12,
    backgroundColor: colors.surfaceCall,
    paddingVertical: 5,
    paddingHorizontal: 8,
    borderRadius: 4,
  },
  screenError: {
    position: 'absolute',
    right: 20,
    bottom: 82,
    maxWidth: 360,
    color: colors.onCall,
    fontSize: 12,
    backgroundColor: colors.red,
    paddingVertical: 7,
    paddingHorizontal: 10,
    borderRadius: 4,
  },
  captionPanel: {
    width: '100%',
    maxHeight: 220,
    overflow: 'hidden',
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.callDivider,
    paddingVertical: 10,
    paddingHorizontal: 14,
  },
  sectionHeader: {height: 20, flexDirection: 'row', alignItems: 'center', gap: 7, marginBottom: 3},
  captionLiveDot: {width: 7, height: 7, borderRadius: 4, backgroundColor: colors.green},
  captionLiveDotPending: {backgroundColor: colors.orange},
  captionLiveDotDegraded: {backgroundColor: colors.muted},
  captionStatus: {color: colors.onCallMuted, fontSize: 11},
  captionLine: {flexDirection: 'row', alignItems: 'flex-start', gap: 7, marginTop: 3},
  captionTime: {width: 38, color: colors.onCallMuted, fontSize: 11, lineHeight: 17},
  captionText: {flex: 1, minWidth: 0, color: colors.onCall, fontSize: 12, lineHeight: 17},
  captionSpeaker: {fontWeight: '600', color: colors.onCall},
  floatGroup: {
    position: 'absolute',
    width: 360,
    maxWidth: 'calc(100vw - 32px)' as any,
    maxHeight: 'calc(100vh - 32px)' as any,
    borderRadius: 14,
    overflow: 'hidden',
    backgroundColor: colors.surfaceCall,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.callDivider,
    shadowColor: colors.text,
    shadowOpacity: 0.32,
    shadowRadius: 22,
    shadowOffset: {width: 0, height: 10},
  },
  floatGroupMinimized: {width: 292, maxWidth: 'calc(100vw - 32px)' as any},
  floatContent: {
    flexShrink: 1,
    maxHeight: 'calc(100vh - 90px)' as any,
    overflow: 'auto' as any,
  },
  float: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingVertical: 12,
    paddingHorizontal: 14,
    width: '100%',
  },
  floatMinimized: {paddingVertical: 10, paddingHorizontal: 12, gap: 8},
  floatDragHandle: {
    flex: 1,
    minWidth: 0,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    cursor: 'move' as any,
  },
  headerText: {flex: 1, minWidth: 0},
  callName: {color: colors.onCall, fontSize: 14.5, fontWeight: '600'},
  statusRow: {flexDirection: 'row', alignItems: 'center', gap: 6, marginTop: 2},
  floatDot: {width: 8, height: 8, borderRadius: 4},
  avatarStack: {flexDirection: 'row', alignItems: 'center'},
  avatarStackItem: {
    borderWidth: 2,
    borderColor: colors.surfaceCall,
    borderRadius: 8,
    overflow: 'hidden',
  },
  floatStatus: {
    flexShrink: 1,
    color: colors.onCallMuted,
    fontSize: 12.5,
    fontVariant: ['tabular-nums'],
  },
  floatStatusPending: {color: colors.orange},
  terminalLabel: {color: colors.onCall, fontSize: 13, lineHeight: 18},
  terminalLabelDanger: {color: colors.red},
  failureMessage: {
    color: colors.onCallMuted,
    fontSize: 12.5,
    lineHeight: 18,
    paddingHorizontal: 14,
    paddingBottom: 12,
    marginTop: -4,
  },
  floatRedial: {
    height: 32,
    paddingHorizontal: 12,
    borderRadius: 16,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    backgroundColor: colors.green,
  },
  floatRedialText: {color: colors.onCall, fontSize: 13, fontWeight: '600'},
  signal: {height: 12, flexDirection: 'row', alignItems: 'flex-end', gap: 2},
  signalBar: {width: 3, borderRadius: 1},
  floatMinimize: {
    width: 28,
    height: 28,
    borderRadius: 14,
    alignItems: 'center',
    justifyContent: 'center',
  },
  banner: {
    height: 26,
    paddingHorizontal: 14,
    justifyContent: 'center',
    backgroundColor: colors.orange,
  },
  bannerText: {color: colors.surfaceCall, fontSize: 12, fontWeight: '600'},
  controls: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 14,
    paddingTop: 2,
    paddingBottom: 14,
  },
  controlsSpacer: {flex: 1},
  floatControl: {
    width: CALL_BUTTON,
    height: CALL_BUTTON,
    borderRadius: CALL_BUTTON / 2,
    backgroundColor: colors.surfaceCallRaised,
    alignItems: 'center',
    justifyContent: 'center',
  },
  floatControlWide: {width: CALL_BUTTON + 14, flexDirection: 'row', gap: 1},
  floatControlActive: {backgroundColor: colors.onCall},
  memberBadge: {
    position: 'absolute',
    right: -3,
    top: -3,
    minWidth: 16,
    height: 16,
    borderRadius: 8,
    paddingHorizontal: 3,
    textAlign: 'center',
    lineHeight: 16,
    fontSize: 9,
    color: colors.onCall,
    backgroundColor: colors.green,
  },
  floatMicMuted: {backgroundColor: colors.onCall},
  floatControlDisabled: {opacity: 0.55},
  floatHangup: {
    width: CALL_BUTTON,
    height: CALL_BUTTON,
    borderRadius: CALL_BUTTON / 2,
    backgroundColor: colors.red,
    alignItems: 'center',
    justifyContent: 'center',
    transform: [{rotate: '135deg'}],
  },
  devicePanel: {
    paddingHorizontal: 14,
    paddingVertical: 8,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.callDivider,
  },
  deviceGroup: {paddingVertical: 4},
  deviceHeading: {color: colors.onCallMuted, fontSize: 11, marginBottom: 2},
  deviceRow: {height: 32, flexDirection: 'row', alignItems: 'center', gap: 8},
  deviceLabel: {flex: 1, minWidth: 0, color: colors.onCall, fontSize: 13},
  deviceLabelActive: {color: colors.green, fontWeight: '600'},
  deviceError: {color: colors.red, fontSize: 12, marginTop: 4},
  rosterPanel: {
    width: '100%',
    maxHeight: 310,
    overflow: 'hidden',
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.callDivider,
  },
  rosterHeader: {
    height: 44,
    paddingHorizontal: 14,
    flexDirection: 'row',
    alignItems: 'center',
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.callDivider,
  },
  rosterTitle: {flex: 1, color: colors.onCall, fontSize: 14, fontWeight: '700'},
  rosterCount: {color: colors.onCallMuted, fontSize: 12},
  rosterList: {maxHeight: 320},
  rosterListContent: {paddingVertical: 7},
  rosterRow: {
    height: 54,
    paddingHorizontal: 12,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
  },
  rosterPresence: {
    position: 'absolute',
    right: -2,
    bottom: -2,
    width: 10,
    height: 10,
    borderRadius: 5,
    backgroundColor: colors.muted,
    borderWidth: 2,
    borderColor: colors.surfaceCall,
  },
  rosterPresenceConnected: {backgroundColor: colors.green},
  rosterIdentity: {flex: 1, minWidth: 0},
  rosterName: {color: colors.onCall, fontSize: 13, fontWeight: '600'},
  rosterUsername: {color: colors.onCallMuted, fontSize: 10.5, marginTop: 2},
  rosterState: {color: colors.orange, fontSize: 11},
  rosterStateConnected: {color: colors.green},
});
