import { describe, expect, it } from 'vitest'
import type { Channel, Post } from './api'
import { channelLabel, formatSize, mergePosts, removePost, shouldSend, sortChannels } from './chat-state'

const post = (id: string, at: number, message = id): Post => ({
  id,
  channel_id: 'c',
  message,
  type: '',
  root_id: '',
  create_at: at,
  edit_at: 0,
  files: null,
  user: null,
})

const channel = (id: string, name: string, peer?: string, last = 0): Channel => ({
  id,
  type: peer ? 'direct' : 'public',
  name: id,
  display_name: name,
  purpose: '',
  last_post_at: last,
  unread: 0,
  member: true,
  peer: peer ? { id: peer, username: peer, display_name: '' } : null,
})

describe('chat state', () => {
  it('merges posts by id, oldest first', () => {
    const merged = mergePosts([post('b', 2), post('a', 1)], [post('c', 3), post('b', 2, 'edited')])
    expect(merged.map((p) => p.id)).toEqual(['a', 'b', 'c'])
    expect(merged[1].message).toBe('edited')
    expect(removePost(merged, 'b').map((p) => p.id)).toEqual(['a', 'c'])
  })

  it('labels and sorts channels', () => {
    const list = sortChannels([channel('d1', '', 'taro', 5), channel('x', 'random'), channel('y', 'general'), channel('d2', '', 'hanako', 9)])
    expect(list.map(channelLabel)).toEqual(['general', 'random', 'hanako', 'taro'])
  })

  it('does not send while an IME is composing', () => {
    expect(shouldSend({ key: 'Enter', shiftKey: false, isComposing: false })).toBe(true)
    expect(shouldSend({ key: 'Enter', shiftKey: true, isComposing: false })).toBe(false)
    expect(shouldSend({ key: 'Enter', shiftKey: false, isComposing: true })).toBe(false)
    expect(shouldSend({ key: 'Enter', shiftKey: false, isComposing: false, keyCode: 229 })).toBe(false)
    expect(shouldSend({ key: 'a', shiftKey: false, isComposing: false })).toBe(false)
  })

  it('formats sizes', () => {
    expect(formatSize(512)).toBe('512 B')
    expect(formatSize(2048)).toBe('2.0 KB')
    expect(formatSize(5 * 1024 * 1024)).toBe('5.0 MB')
  })
})
