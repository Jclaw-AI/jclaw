let ctx: AudioContext | null = null;
function audioCtx(): AudioContext | null {
  if (typeof window === 'undefined') return null;
  const AC = (window as any).AudioContext || (window as any).webkitAudioContext;
  if (!AC) return null;
  if (!ctx) {
    try {
      ctx = new AC();
    } catch {
      return null;
    }
  }
  if (ctx && ctx.state === 'suspended') ctx.resume().catch(() => {});
  return ctx;
}
let unlockInstalled = false;
export function unlockAudioOnce(): boolean {
  const c = audioCtx();
  if (!c) return false;
  try {
    const buffer = c.createBuffer(1, 1, c.sampleRate || 22050);
    const node = c.createBufferSource();
    node.buffer = buffer;
    node.connect(c.destination);
    node.start(0);
  } catch {}
  return true;
}
export function installAudioUnlockOnFirstGesture(): () => void {
  if (typeof window === 'undefined' || unlockInstalled) return () => {};
  unlockInstalled = true;
  const events = ['pointerdown', 'keydown', 'touchend'] as const;
  const remove = () => {
    events.forEach((name) => window.removeEventListener(name, onGesture, true));
  };
  function onGesture() {
    remove();
    unlockAudioOnce();
  }
  events.forEach((name) =>
    window.addEventListener(name, onGesture, {capture: true, passive: true}),
  );
  return () => {
    remove();
    unlockInstalled = false;
  };
}
function beep(c: AudioContext, freq: number, startT: number, dur: number, gain = 0.14) {
  const osc = c.createOscillator();
  const g = c.createGain();
  osc.type = 'sine';
  osc.frequency.value = freq;
  g.gain.setValueAtTime(0, startT);
  g.gain.linearRampToValueAtTime(gain, startT + 0.02);
  g.gain.setValueAtTime(gain, startT + Math.max(dur - 0.05, 0.05));
  g.gain.linearRampToValueAtTime(0, startT + dur);
  osc.connect(g);
  g.connect(c.destination);
  osc.start(startT);
  osc.stop(startT + dur + 0.03);
}
export function playRingback(): () => void {
  const c = audioCtx();
  if (!c) return () => {};
  let stopped = false;
  const tick = () => {
    if (stopped || !ctx) return;
    beep(c, 450, c.currentTime, 1.0, 0.1);
  };
  tick();
  const iv = setInterval(tick, 5000);
  return () => {
    stopped = true;
    clearInterval(iv);
  };
}
export function playRingtone(): () => void {
  const c = audioCtx();
  if (!c) return () => {};
  let stopped = false;
  const tick = () => {
    if (stopped || !ctx) return;
    const t = c.currentTime;
    beep(c, 880, t, 0.4, 0.16);
    beep(c, 660, t + 0.55, 0.4, 0.16);
  };
  tick();
  const iv = setInterval(tick, 1800);
  return () => {
    stopped = true;
    clearInterval(iv);
  };
}
export function playEndTone() {
  const c = audioCtx();
  if (!c) return;
  const t = c.currentTime;
  beep(c, 480, t, 0.22, 0.1);
  beep(c, 480, t + 0.32, 0.22, 0.1);
}
export function playMessageChime() {
  const c = audioCtx();
  if (!c) return;
  const t = c.currentTime;
  beep(c, 660, t, 0.12, 0.06);
  beep(c, 880, t + 0.14, 0.12, 0.06);
}
