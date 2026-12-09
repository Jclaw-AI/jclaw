// Pure helpers for chat state, kept apart from React so they can be tested.
import type { Channel, Post } from './api'

/** mergePosts adds or replaces posts by id and keeps them oldest first. */
export function mergePosts(current: Post[], incoming: Post[]): Post[] {
  const byId = new Map(current.map((p) => [p.id, p]))
  for (const p of incoming) byId.set(p.id, p)
  return [...byId.values()].sort((a, b) => a.create_at - b.create_at || a.id.localeCompare(b.id))
}

/** removePost drops a post by id. */
export function removePost(current: Post[], id: string): Post[] {
  return current.filter((p) => p.id !== id)
}

/** channelLabel is the name shown for a channel; DMs use the peer's name. */
export function channelLabel(c: Channel): string {
  if (c.peer) return c.peer.display_name || c.peer.username
  return c.display_name || c.name
}

/** sortChannels puts open/private channels first (by name), then DMs (newest first). */
export function sortChannels(list: Channel[]): Channel[] {
  const rooms = list.filter((c) => !c.peer).sort((a, b) => channelLabel(a).localeCompare(channelLabel(b), 'ja'))
  const dms = list.filter((c) => c.peer).sort((a, b) => b.last_post_at - a.last_post_at)
  return [...rooms, ...dms]
}

/** sameDay reports whether two timestamps (ms) fall on the same local day. */
export function sameDay(a: number, b: number): boolean {
  const x = new Date(a)
  const y = new Date(b)
  return x.getFullYear() === y.getFullYear() && x.getMonth() === y.getMonth() && x.getDate() === y.getDate()
}

/** formatSize renders a byte count for humans. */
export function formatSize(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

/**
 * shouldSend reports whether a keydown in the composer should send the
 * message: Enter without Shift, and never while an IME is composing
 * (Japanese input confirms conversion with Enter).
 */
export function shouldSend(e: { key: string; shiftKey: boolean; isComposing: boolean; keyCode?: number }): boolean {
  if (e.key !== 'Enter' || e.shiftKey) return false
  if (e.isComposing || e.keyCode === 229) return false
  return true
}
