import { useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { ApiError, chatApi, type Channel, type ChatEvent, type ChatFile, type Post, type User, type UserSummary } from './api'
import { channelLabel, formatSize, mergePosts, removePost, sameDay, shouldSend, sortChannels } from './chat-state'
import { errorMessage, useI18n, type MessageKey, type Translate } from './i18n'

type Dialog = 'none' | 'create' | 'browse' | 'direct'

export default function ChatPage({ me }: { me: User }) {
  const { t, locale } = useI18n()
  const [channels, setChannels] = useState<Channel[] | null>(null)
  const [activeId, setActiveId] = useState<string>(() => sessionStorage.getItem('jclaw.channel') ?? '')
  const [posts, setPosts] = useState<Post[]>([])
  const [hasMore, setHasMore] = useState(false)
  const [error, setError] = useState('')
  const [dialog, setDialog] = useState<Dialog>('none')
  const activeRef = useRef(activeId)
  activeRef.current = activeId

  const loadChannels = useCallback(async () => {
    try {
      const list = sortChannels(await chatApi.channels())
      setChannels(list)
      setError('')
      setActiveId((cur) => (list.some((c) => c.id === cur) ? cur : (list[0]?.id ?? '')))
    } catch (e) {
      setError(errorMessage(t, e))
    }
  }, [t])

  useEffect(() => {
    void loadChannels()
  }, [loadChannels])

  // Load messages when the channel changes.
  useEffect(() => {
    if (!activeId) return
    sessionStorage.setItem('jclaw.channel', activeId)
    let stale = false
    setPosts([])
    chatApi.posts(activeId).then(
      (r) => {
        if (stale) return
        setPosts(r.posts)
        setHasMore(r.has_more)
        void chatApi.read(activeId).catch(() => {})
        setChannels((cs) => cs?.map((c) => (c.id === activeId ? { ...c, unread: 0 } : c)) ?? cs)
      },
      (e) => !stale && setError(errorMessage(t, e)),
    )
    return () => {
      stale = true
    }
  }, [activeId, t])

  // Live updates.
  useEffect(() => {
    const es = new EventSource('/api/chat/events')
    es.onmessage = (m) => {
      let ev: ChatEvent
      try {
        ev = JSON.parse(m.data)
      } catch {
        return
      }
      const here = ev.channel_id === activeRef.current
      switch (ev.type) {
        case 'post_created':
        case 'post_updated':
          if (here && ev.post) {
            setPosts((ps) => mergePosts(ps, [ev.post!]))
            if (ev.type === 'post_created' && document.visibilityState === 'visible') {
              void chatApi.read(ev.channel_id).catch(() => {})
            }
          } else if (ev.type === 'post_created') {
            setChannels((cs) => {
              if (!cs?.some((c) => c.id === ev.channel_id)) {
                void loadChannels()
                return cs
              }
              const mine = ev.post?.user?.id === me.id
              return sortChannels(
                cs.map((c) =>
                  c.id === ev.channel_id
                    ? { ...c, unread: mine ? c.unread : c.unread + 1, last_post_at: ev.post?.create_at ?? c.last_post_at }
                    : c,
                ),
              )
            })
          }
          break
        case 'post_deleted':
          if (here && ev.post) setPosts((ps) => removePost(ps, ev.post!.id))
          break
        case 'channel_viewed':
          setChannels((cs) => cs?.map((c) => (c.id === ev.channel_id ? { ...c, unread: 0 } : c)) ?? cs)
          break
        case 'channels_changed':
          void loadChannels()
          break
      }
    }
    return () => es.close()
  }, [loadChannels, me.id])

  const loadOlder = async () => {
    if (!posts.length) return
    try {
      const r = await chatApi.posts(activeId, posts[0].id)
      setPosts((ps) => mergePosts(ps, r.posts))
      setHasMore(r.has_more)
    } catch (e) {
      setError(errorMessage(t, e))
    }
  }

  const open = (c: Channel) => {
    setChannels((cs) => {
      const list = cs ?? []
      return list.some((x) => x.id === c.id) ? list : sortChannels([...list, c])
    })
    setActiveId(c.id)
    setDialog('none')
  }

  const active = channels?.find((c) => c.id === activeId)
  const rooms = channels?.filter((c) => !c.peer) ?? []
  const dms = channels?.filter((c) => c.peer) ?? []

  const leave = async () => {
    if (!active || !confirm(t('chat.leaveConfirm', { name: channelLabel(active) }))) return
    try {
      await chatApi.leave(active.id)
      setActiveId('')
      await loadChannels()
    } catch (e) {
      setError(errorMessage(t, e))
    }
  }

  return (
    <div className="chat">
      <aside className="chat-side" aria-label={t('chat.channels')}>
        <div className="chat-side-head">
          <span>{t('chat.channels')}</span>
          <span className="chat-side-actions">
            <button className="icon" title={t('chat.browse')} onClick={() => setDialog('browse')}>
              ⌕
            </button>
            <button className="icon" title={t('chat.create')} onClick={() => setDialog('create')}>
              +
            </button>
          </span>
        </div>
        <ChannelList list={rooms} activeId={activeId} onPick={setActiveId} prefix="#" />
        <div className="chat-side-head">
          <span>{t('chat.direct')}</span>
          <button className="icon" title={t('chat.newDirect')} onClick={() => setDialog('direct')}>
            +
          </button>
        </div>
        <ChannelList list={dms} activeId={activeId} onPick={setActiveId} prefix="@" />
      </aside>

      <section className="chat-main">
        {error && (
          <div className="notice notice-error" role="alert">
            {error}{' '}
            <button className="link" onClick={() => void loadChannels()}>
              {t('chat.retry')}
            </button>
          </div>
        )}
        {channels === null && !error && <p className="muted chat-empty">{t('common.loading')}</p>}
        {active ? (
          <>
            <header className="chat-head">
              <div>
                <strong>
                  {active.peer ? '@' : '#'}
                  {channelLabel(active)}
                </strong>
                {active.purpose && <span className="muted"> — {active.purpose}</span>}
              </div>
              {!active.peer && (
                <button className="link" onClick={leave}>
                  {t('chat.leave')}
                </button>
              )}
            </header>
            <MessageList posts={posts} hasMore={hasMore} onOlder={loadOlder} locale={locale} />
            <Composer
              key={active.id}
              channel={active}
              onSent={(p) => setPosts((ps) => mergePosts(ps, [p]))}
              onError={(e) => setError(errorMessage(t, e))}
            />
          </>
        ) : (
          channels !== null && <p className="muted chat-empty">{t('chat.pick')}</p>
        )}
      </section>

      {dialog === 'create' && <CreateDialog onClose={() => setDialog('none')} onDone={open} />}
      {dialog === 'browse' && <BrowseDialog onClose={() => setDialog('none')} onDone={open} />}
      {dialog === 'direct' && <DirectDialog me={me} onClose={() => setDialog('none')} onDone={open} />}
    </div>
  )
}

function ChannelList(props: { list: Channel[]; activeId: string; onPick: (id: string) => void; prefix: string }) {
  return (
    <ul className="chat-channels">
      {props.list.map((c) => (
        <li key={c.id}>
          <button
            className={c.unread > 0 ? 'unread' : undefined}
            aria-current={c.id === props.activeId ? 'true' : undefined}
            onClick={() => props.onPick(c.id)}
          >
            <span className="chat-prefix">{c.peer?.bot ? '✦' : c.type === 'private' ? '🔒' : props.prefix}</span>
            <span className="chat-name">{channelLabel(c)}</span>
            {c.unread > 0 && c.id !== props.activeId && <span className="badge">{c.unread > 99 ? '99+' : c.unread}</span>}
          </button>
        </li>
      ))}
    </ul>
  )
}

function MessageList(props: { posts: Post[]; hasMore: boolean; onOlder: () => void; locale: string }) {
  const { t } = useI18n()
  const ref = useRef<HTMLDivElement>(null)
  const lastId = props.posts.at(-1)?.id
  const pinned = useRef(true)

  useEffect(() => {
    const el = ref.current
    if (el && pinned.current) el.scrollTop = el.scrollHeight
  }, [lastId])

  const time = new Intl.DateTimeFormat(props.locale, { hour: '2-digit', minute: '2-digit' })
  const day = new Intl.DateTimeFormat(props.locale, { year: 'numeric', month: 'long', day: 'numeric', weekday: 'short' })

  return (
    <div
      className="chat-messages"
      ref={ref}
      onScroll={(e) => {
        const el = e.currentTarget
        pinned.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80
      }}
    >
      {props.hasMore && (
        <button className="link chat-older" onClick={props.onOlder}>
          {t('chat.older')}
        </button>
      )}
      {props.posts.map((p, i) => {
        const prev = props.posts[i - 1]
        const newDay = !prev || !sameDay(prev.create_at, p.create_at)
        const grouped =
          !newDay &&
          prev &&
          !prev.type &&
          !p.type &&
          prev.user?.id === p.user?.id &&
          p.create_at - prev.create_at < 5 * 60 * 1000
        const system = p.type !== ''
        return (
          <div key={p.id}>
            {newDay && <div className="chat-day">{day.format(p.create_at)}</div>}
            <article className={`chat-post${grouped ? ' grouped' : ''}${system ? ' system' : ''}`}>
              {!grouped && !system && (
                <div className="chat-post-head">
                  <strong>{p.user ? p.user.display_name || p.user.username : t('chat.system')}</strong>
                  {p.user?.bot && <span className="tag">AI</span>}
                  <time className="muted" dateTime={new Date(p.create_at).toISOString()}>
                    {time.format(p.create_at)}
                  </time>
                </div>
              )}
              {system ? (
                <div className="chat-text">{systemText(t, p)}</div>
              ) : p.message && (
                <div className="chat-text">
                  {p.message}
                  {p.edit_at > 0 && !p.user?.bot && <span className="muted"> {t('chat.edited')}</span>}
                </div>
              )}
              {p.files && p.files.length > 0 && (
                <div className="chat-files">
                  {p.files.map((f) => (
                    <Attachment key={f.id} file={f} />
                  ))}
                </div>
              )}
            </article>
          </div>
        )
      })}
    </div>
  )
}

const systemKeys: Record<string, MessageKey> = {
  system_join_channel: 'chat.sys.join',
  system_leave_channel: 'chat.sys.leave',
  system_add_to_channel: 'chat.sys.added',
  system_remove_from_channel: 'chat.sys.removed',
  system_join_team: 'chat.sys.joinTeam',
  system_purpose_change: 'chat.sys.purpose',
  system_displayname_change: 'chat.sys.rename',
}

/** systemText renders Mattermost system messages in the UI language. */
function systemText(t: Translate, p: Post): string {
  const key = systemKeys[p.type]
  if (!key) return p.message
  const name = p.user ? p.user.display_name || p.user.username : t('chat.system')
  return t(key, { name })
}

function Attachment({ file }: { file: ChatFile }) {
  const image = /^image\/(png|jpeg|gif|webp)$/.test(file.mime_type)
  if (image) {
    return (
      <a href={chatApi.fileURL(file.id)} target="_blank" rel="noopener noreferrer" className="chat-image">
        <img src={chatApi.fileURL(file.id, file.has_preview)} alt={file.name} loading="lazy" />
      </a>
    )
  }
  return (
    <a href={chatApi.fileURL(file.id)} className="chat-file" download={file.name}>
      📎 {file.name} <span className="muted">({formatSize(file.size)})</span>
    </a>
  )
}

function Composer(props: { channel: Channel; onSent: (p: Post) => void; onError: (e: unknown) => void }) {
  const { t } = useI18n()
  const [text, setText] = useState('')
  const [files, setFiles] = useState<ChatFile[]>([])
  const [busy, setBusy] = useState(false)
  const fileInput = useRef<HTMLInputElement>(null)

  const send = async () => {
    const message = text.trim()
    if ((!message && files.length === 0) || busy) return
    setBusy(true)
    try {
      const p = await chatApi.send(
        props.channel.id,
        message,
        files.map((f) => f.id),
      )
      props.onSent(p)
      setText('')
      setFiles([])
    } catch (e) {
      props.onError(e)
    } finally {
      setBusy(false)
    }
  }

  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (shouldSend({ key: e.key, shiftKey: e.shiftKey, isComposing: e.nativeEvent.isComposing, keyCode: e.keyCode })) {
      e.preventDefault()
      void send()
    }
  }

  const pick = async (list: FileList | null) => {
    if (!list) return
    setBusy(true)
    try {
      for (const f of Array.from(list)) {
        const up = await chatApi.upload(props.channel.id, f)
        setFiles((fs) => [...fs, up])
      }
    } catch (e) {
      props.onError(e)
    } finally {
      setBusy(false)
      if (fileInput.current) fileInput.current.value = ''
    }
  }

  return (
    <form
      className="chat-composer"
      onSubmit={(e: FormEvent) => {
        e.preventDefault()
        void send()
      }}
    >
      {files.length > 0 && (
        <div className="chat-pending">
          {files.map((f) => (
            <span key={f.id} className="chip">
              {f.name}
              <button type="button" className="icon" onClick={() => setFiles((fs) => fs.filter((x) => x.id !== f.id))}>
                ×
              </button>
            </span>
          ))}
        </div>
      )}
      <div className="chat-compose-row">
        <button type="button" className="icon" title={t('chat.attach')} onClick={() => fileInput.current?.click()} disabled={busy}>
          📎
        </button>
        <input ref={fileInput} type="file" multiple hidden onChange={(e) => void pick(e.target.files)} />
        <textarea
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={onKey}
          rows={Math.min(8, Math.max(1, text.split('\n').length))}
          placeholder={t('chat.placeholder', { name: channelLabel(props.channel) })}
          aria-label={t('chat.message')}
          maxLength={16000}
        />
        <button className="primary" type="submit" disabled={busy || (!text.trim() && files.length === 0)}>
          {t('chat.send')}
        </button>
      </div>
    </form>
  )
}

function Modal(props: { title: string; onClose: () => void; children: React.ReactNode }) {
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => e.key === 'Escape' && props.onClose()
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [props])
  return (
    <div className="modal-back" onClick={props.onClose}>
      <div className="modal card" role="dialog" aria-modal="true" aria-label={props.title} onClick={(e) => e.stopPropagation()}>
        <h2>{props.title}</h2>
        {props.children}
      </div>
    </div>
  )
}

function CreateDialog(props: { onClose: () => void; onDone: (c: Channel) => void }) {
  const { t } = useI18n()
  const [name, setName] = useState('')
  const [purpose, setPurpose] = useState('')
  const [priv, setPriv] = useState(false)
  const [error, setError] = useState('')
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    try {
      props.onDone(await chatApi.create(name, purpose, priv))
    } catch (err) {
      setError(errorMessage(t, err))
    }
  }
  return (
    <Modal title={t('chat.create')} onClose={props.onClose}>
      <form onSubmit={submit}>
        {error && <div className="notice notice-error">{error}</div>}
        <label className="field">
          <span className="field-label">{t('chat.channelName')}</span>
          <input value={name} onChange={(e) => setName(e.target.value)} maxLength={64} required autoFocus />
        </label>
        <label className="field">
          <span className="field-label">
            {t('chat.purpose')} <span className="muted">({t('common.optional')})</span>
          </span>
          <input value={purpose} onChange={(e) => setPurpose(e.target.value)} maxLength={250} />
        </label>
        <label className="check">
          <input type="checkbox" checked={priv} onChange={(e) => setPriv(e.target.checked)} /> {t('chat.private')}
        </label>
        <div className="modal-actions">
          <button type="button" onClick={props.onClose}>
            {t('common.cancel')}
          </button>
          <button className="primary" type="submit">
            {t('chat.create')}
          </button>
        </div>
      </form>
    </Modal>
  )
}

function BrowseDialog(props: { onClose: () => void; onDone: (c: Channel) => void }) {
  const { t } = useI18n()
  const [list, setList] = useState<Channel[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    chatApi.browse().then(setList, (e) => setError(errorMessage(t, e)))
  }, [t])
  const join = async (c: Channel) => {
    try {
      if (!c.member) await chatApi.join(c.id)
      props.onDone({ ...c, member: true })
    } catch (e) {
      setError(errorMessage(t, e))
    }
  }
  return (
    <Modal title={t('chat.browse')} onClose={props.onClose}>
      {error && <div className="notice notice-error">{error}</div>}
      {list === null && !error && <p className="muted">{t('common.loading')}</p>}
      {list?.length === 0 && <p className="muted">{t('chat.noChannels')}</p>}
      <ul className="pick-list">
        {list?.map((c) => (
          <li key={c.id}>
            <div>
              <strong>#{channelLabel(c)}</strong>
              {c.purpose && <div className="muted">{c.purpose}</div>}
            </div>
            <button onClick={() => void join(c)}>{c.member ? t('chat.open') : t('chat.join')}</button>
          </li>
        ))}
      </ul>
    </Modal>
  )
}

function DirectDialog(props: { me: User; onClose: () => void; onDone: (c: Channel) => void }) {
  const { t } = useI18n()
  const [list, setList] = useState<UserSummary[] | null>(null)
  const [q, setQ] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    chatApi.users().then(
      (us) => setList(us.filter((u) => u.id !== props.me.id)),
      (e) => setError(errorMessage(t, e)),
    )
  }, [t, props.me.id])
  const start = async (u: UserSummary) => {
    try {
      props.onDone(await chatApi.direct(u.id))
    } catch (e) {
      setError(e instanceof ApiError ? errorMessage(t, e) : String(e))
    }
  }
  const needle = q.trim().toLowerCase()
  const shown = list?.filter(
    (u) => !needle || u.username.includes(needle) || u.display_name.toLowerCase().includes(needle),
  )
  return (
    <Modal title={t('chat.newDirect')} onClose={props.onClose}>
      {error && <div className="notice notice-error">{error}</div>}
      <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t('chat.searchPeople')} autoFocus />
      {list === null && !error && <p className="muted">{t('common.loading')}</p>}
      <ul className="pick-list">
        {shown?.map((u) => (
          <li key={u.id}>
            <div>
              <strong>{u.display_name || u.username}</strong> <span className="muted">@{u.username}</span>
              {u.bot && <span className="tag">AI</span>}
            </div>
            <button onClick={() => void start(u)}>{t('chat.message')}</button>
          </li>
        ))}
      </ul>
    </Modal>
  )
}
