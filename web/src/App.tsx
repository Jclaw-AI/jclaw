import { useCallback, useEffect, useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { api, ApiError, request, type Instance, type Locale, type User } from './api'
import { detectLocale, errorMessage, I18nContext, translator, useI18n } from './i18n'
import AdminChannelsPage from './AdminChannels'
import AISettingsPage from './AISettings'
import ChatPage from './Chat'
import { apirouterSignup } from './links'
import mark from './mark.svg'

const LOCALE_KEY = 'jclaw.locale'

function readSavedLocale(): string | null {
  try {
    return localStorage.getItem(LOCALE_KEY)
  } catch {
    return null
  }
}

function saveLocale(l: Locale) {
  try {
    localStorage.setItem(LOCALE_KEY, l)
  } catch {
    /* storage unavailable */
  }
}

type Route = 'chat' | 'home' | 'profile' | 'admin' | 'channels' | 'ai'

function readRoute(): Route {
  const h = window.location.hash.replace(/^#\/?/, '')
  return (['home', 'profile', 'admin', 'channels', 'ai'] as const).find((r) => r === h) ?? 'chat'
}

export default function App() {
  const [instance, setInstance] = useState<Instance | null>(null)
  const [user, setUser] = useState<User | null>(null)
  const [loading, setLoading] = useState(true)
  const [fatal, setFatal] = useState(false)
  const [locale, setLocaleState] = useState<Locale>(() => detectLocale(readSavedLocale(), navigator.languages, 'ja'))

  const setLocale = useCallback((l: Locale) => {
    setLocaleState(l)
    saveLocale(l)
    document.documentElement.lang = l
  }, [])

  const i18n = useMemo(() => ({ locale, t: translator(locale), setLocale }), [locale, setLocale])

  const load = useCallback(async () => {
    try {
      const inst = await api.instance()
      setInstance(inst)
      if (!readSavedLocale()) setLocaleState(detectLocale(null, navigator.languages, inst.default_locale))
      if (!inst.needs_setup) {
        try {
          const me = await api.me()
          setUser(me)
          setLocale(me.locale)
        } catch (e) {
          if (!(e instanceof ApiError && e.status === 401)) throw e
          setUser(null)
        }
      }
    } catch {
      setFatal(true)
    } finally {
      setLoading(false)
    }
  }, [setLocale])

  useEffect(() => {
    void load()
  }, [load])

  const onSignedIn = (u: User) => {
    setUser(u)
    setLocale(u.locale)
    setInstance((i) => (i ? { ...i, needs_setup: false } : i))
  }

  let body: ReactNode
  if (loading) body = <Centered>{i18n.t('common.loading')}</Centered>
  else if (fatal || !instance) body = <Centered>{i18n.t('error.network')}</Centered>
  else if (instance.needs_setup) body = <SetupPage instance={instance} onDone={onSignedIn} />
  else if (!user) body = <LoginPage onDone={onSignedIn} />
  else body = <Shell user={user} onUser={setUser} onLogout={() => setUser(null)} />

  return <I18nContext.Provider value={i18n}>{body}</I18nContext.Provider>
}

function Centered({ children }: { children: ReactNode }) {
  return <div className="centered">{children}</div>
}

function LangSwitch() {
  const { locale, setLocale, t } = useI18n()
  return (
    <select
      className="lang"
      aria-label={t('field.language')}
      value={locale}
      onChange={(e) => setLocale(e.target.value as Locale)}
    >
      <option value="ja">{t('lang.ja')}</option>
      <option value="en">{t('lang.en')}</option>
    </select>
  )
}

function Brand() {
  const { t } = useI18n()
  return (
    <div className="brand">
      <img src={mark} alt="" width={36} height={36} />
      <div>
        <div className="brand-name">{t('app.name')}</div>
        <div className="brand-tagline">{t('app.tagline')}</div>
      </div>
    </div>
  )
}

function Field(props: {
  label: string
  hint?: string
  type?: string
  value: string
  onChange: (v: string) => void
  autoComplete?: string
  required?: boolean
  optional?: boolean
}) {
  const { t } = useI18n()
  return (
    <label className="field">
      <span className="field-label">
        {props.label}
        {props.optional && <span className="muted">（{t('common.optional')}）</span>}
      </span>
      <input
        type={props.type ?? 'text'}
        value={props.value}
        onChange={(e) => props.onChange(e.target.value)}
        autoComplete={props.autoComplete}
        required={props.required}
      />
      {props.hint && <span className="field-hint">{props.hint}</span>}
    </label>
  )
}

function Notice({ kind, children }: { kind: 'error' | 'ok'; children: ReactNode }) {
  return (
    <p className={`notice notice-${kind}`} role={kind === 'error' ? 'alert' : 'status'}>
      {children}
    </p>
  )
}

function SetupPage({ instance, onDone }: { instance: Instance; onDone: (u: User) => void }) {
  const { t, locale } = useI18n()
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [token, setToken] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      onDone(
        await api.setup({
          username,
          display_name: displayName,
          email: email || undefined,
          password,
          locale,
          setup_token: instance.setup_token_required ? token : undefined,
        }),
      )
    } catch (err) {
      setError(errorMessage(t, err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="auth-page">
      <form className="card auth-card" onSubmit={submit}>
        <div className="auth-head">
          <Brand />
          <LangSwitch />
        </div>
        <h1>{t('setup.title')}</h1>
        <p className="muted">{t('setup.lead')}</p>
        {instance.setup_token_required && (
          <Field label={t('field.setupToken')} hint={t('field.setupToken.hint')} value={token} onChange={setToken} required />
        )}
        <Field label={t('field.username')} hint={t('field.username.hint')} value={username} onChange={setUsername} autoComplete="username" required />
        <Field label={t('field.displayName')} value={displayName} onChange={setDisplayName} autoComplete="name" />
        <Field label={t('field.email')} type="email" value={email} onChange={setEmail} autoComplete="email" optional />
        <Field
          label={t('field.password')}
          hint={t('field.password.hint', { n: instance.min_password_length })}
          type="password"
          value={password}
          onChange={setPassword}
          autoComplete="new-password"
          required
        />
        {error && <Notice kind="error">{error}</Notice>}
        <button className="primary" disabled={busy}>
          {t('setup.submit')}
        </button>
        <p className="field-hint setup-ai">
          {t('setup.ai')}{' '}
          <a href={apirouterSignup('setup')} target="_blank" rel="noopener">
            {t('ai.getKey')}
          </a>
        </p>
      </form>
    </div>
  )
}

function LoginPage({ onDone }: { onDone: (u: User) => void }) {
  const { t } = useI18n()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      onDone(await api.login(username, password))
    } catch (err) {
      setError(errorMessage(t, err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="auth-page">
      <form className="card auth-card" onSubmit={submit}>
        <div className="auth-head">
          <Brand />
          <LangSwitch />
        </div>
        <h1>{t('login.title')}</h1>
        <Field label={t('field.username')} value={username} onChange={setUsername} autoComplete="username" required />
        <Field label={t('field.password')} type="password" value={password} onChange={setPassword} autoComplete="current-password" required />
        {error && <Notice kind="error">{error}</Notice>}
        <button className="primary" disabled={busy}>
          {t('login.submit')}
        </button>
      </form>
    </div>
  )
}

function Shell({ user, onUser, onLogout }: { user: User; onUser: (u: User) => void; onLogout: () => void }) {
  const { t } = useI18n()
  const [route, setRoute] = useState<Route>(readRoute)

  useEffect(() => {
    const onHash = () => setRoute(readRoute())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  const logout = async () => {
    try {
      await api.logout()
    } finally {
      onLogout()
    }
  }

  const nav: [Route, string][] = [
    ['chat', t('nav.chat')],
    ['profile', t('nav.profile')],
  ]
  if (user.role === 'admin') nav.push(['admin', t('nav.admin')], ['channels', t('nav.channels')], ['ai', t('nav.ai')])
  nav.push(['home', t('nav.home')])

  return (
    <div className={`shell${route === 'chat' ? ' shell-chat' : ''}`}>
      <header className="topbar">
        <Brand />
        <nav>
          {nav.map(([r, label]) => (
            <a key={r} href={`#/${r}`} aria-current={route === r ? 'page' : undefined}>
              {label}
            </a>
          ))}
        </nav>
        <div className="topbar-right">
          <span className="muted">{user.display_name || user.username}</span>
          <button onClick={logout}>{t('nav.logout')}</button>
        </div>
      </header>
      <main>
        {route === 'chat' && <ChatPage me={user} />}
        {route === 'home' && <HomePage user={user} />}
        {route === 'profile' && <ProfilePage user={user} onUser={onUser} />}
        {route === 'admin' && user.role === 'admin' && <AdminPage me={user} />}
        {route === 'channels' && user.role === 'admin' && <AdminChannelsPage />}
        {route === 'ai' && user.role === 'admin' && <AISettingsPage />}
      </main>
    </div>
  )
}

interface Health {
  status: string
  checks: Record<string, string>
}

function HomePage({ user }: { user: User }) {
  const { t } = useI18n()
  const [health, setHealth] = useState<Health | null>(null)

  useEffect(() => {
    request<Health>('GET', '/api/health').then(setHealth, () => setHealth(null))
  }, [])

  return (
    <section className="card">
      <h1>{t('home.welcome', { name: user.display_name || user.username })}</h1>
      <p className="muted">{t('home.next')}</p>
      {health && (
        <>
          <h2>{t('home.status')}</h2>
          <ul className="checks">
            {Object.entries(health.checks).map(([name, status]) => (
              <li key={name}>
                <span className={`dot dot-${status === 'ok' ? 'ok' : 'error'}`} />
                {name in { database: 1, valkey: 1, chat: 1 } ? t(`health.${name}` as 'health.database') : name}
                <span className="muted">{status === 'ok' ? t('health.ok') : t('health.error')}</span>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  )
}

function ProfilePage({ user, onUser }: { user: User; onUser: (u: User) => void }) {
  const { t, setLocale } = useI18n()
  const [displayName, setDisplayName] = useState(user.display_name)
  const [email, setEmail] = useState(user.email ?? '')
  const [locale, setLoc] = useState<Locale>(user.locale)
  const [msg, setMsg] = useState<{ kind: 'ok' | 'error'; text: string } | null>(null)
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [pwMsg, setPwMsg] = useState<{ kind: 'ok' | 'error'; text: string } | null>(null)

  const save = async (e: FormEvent) => {
    e.preventDefault()
    try {
      const u = await api.updateMe({ display_name: displayName, email, locale })
      onUser(u)
      setLocale(u.locale)
      setMsg({ kind: 'ok', text: t('common.saved') })
    } catch (err) {
      setMsg({ kind: 'error', text: errorMessage(t, err) })
    }
  }

  const changePw = async (e: FormEvent) => {
    e.preventDefault()
    try {
      await api.changePassword(current, next)
      setCurrent('')
      setNext('')
      setPwMsg({ kind: 'ok', text: t('profile.passwordChanged') })
    } catch (err) {
      setPwMsg({ kind: 'error', text: errorMessage(t, err) })
    }
  }

  return (
    <>
      <form className="card" onSubmit={save}>
        <h1>{t('profile.title')}</h1>
        <p className="muted">
          {t('field.username')}: <code>{user.username}</code> · {t(`role.${user.role}`)}
        </p>
        <Field label={t('field.displayName')} value={displayName} onChange={setDisplayName} />
        <Field label={t('field.email')} type="email" value={email} onChange={setEmail} optional />
        <label className="field">
          <span className="field-label">{t('field.language')}</span>
          <select value={locale} onChange={(e) => setLoc(e.target.value as Locale)}>
            <option value="ja">{t('lang.ja')}</option>
            <option value="en">{t('lang.en')}</option>
          </select>
        </label>
        {msg && <Notice kind={msg.kind}>{msg.text}</Notice>}
        <button className="primary">{t('common.save')}</button>
      </form>
      <form className="card" onSubmit={changePw}>
        <h2>{t('profile.password')}</h2>
        <Field label={t('field.currentPassword')} type="password" value={current} onChange={setCurrent} autoComplete="current-password" required />
        <Field label={t('field.newPassword')} type="password" value={next} onChange={setNext} autoComplete="new-password" required />
        {pwMsg && <Notice kind={pwMsg.kind}>{pwMsg.text}</Notice>}
        <button className="primary">{t('common.save')}</button>
      </form>
    </>
  )
}

function AdminPage({ me }: { me: User }) {
  const { t, locale } = useI18n()
  const [users, setUsers] = useState<User[]>([])
  const [msg, setMsg] = useState<{ kind: 'ok' | 'error'; text: string } | null>(null)
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [password, setPassword] = useState('')
  const [role, setRole] = useState<'admin' | 'member'>('member')

  const reload = useCallback(() => {
    api.listUsers().then(setUsers, (err) => setMsg({ kind: 'error', text: errorMessage(t, err) }))
  }, [t])

  useEffect(reload, [reload])

  const run = async (fn: () => Promise<unknown>, ok?: string) => {
    try {
      await fn()
      if (ok) setMsg({ kind: 'ok', text: ok })
      reload()
    } catch (err) {
      setMsg({ kind: 'error', text: errorMessage(t, err) })
    }
  }

  const add = async (e: FormEvent) => {
    e.preventDefault()
    await run(async () => {
      const u = await api.createUser({ username, display_name: displayName, password, role, locale })
      setUsername('')
      setDisplayName('')
      setPassword('')
      setMsg({ kind: 'ok', text: t('admin.added', { name: u.username }) })
    })
  }

  const reset = (u: User) => {
    const pw = window.prompt(t('admin.resetPrompt', { name: u.username }))
    if (pw) void run(() => api.resetPassword(u.id, pw), t('admin.resetDone'))
  }

  return (
    <>
      <section className="card">
        <h1>{t('admin.title')}</h1>
        {msg && <Notice kind={msg.kind}>{msg.text}</Notice>}
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>{t('field.username')}</th>
                <th>{t('field.displayName')}</th>
                <th>{t('field.role')}</th>
                <th>{t('field.status')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {users.map((u) => (
                <tr key={u.id}>
                  <td>
                    <code>{u.username}</code> {u.id === me.id && <span className="muted">{t('admin.you')}</span>}
                  </td>
                  <td>{u.display_name}</td>
                  <td>{t(`role.${u.role}`)}</td>
                  <td>{t(`status.${u.status}`)}</td>
                  <td className="actions">
                    <button onClick={() => run(() => api.updateUser(u.id, { role: u.role === 'admin' ? 'member' : 'admin' }))}>
                      {u.role === 'admin' ? t('admin.makeMember') : t('admin.makeAdmin')}
                    </button>
                    {u.id !== me.id && (
                      <button
                        onClick={() => run(() => api.updateUser(u.id, { status: u.status === 'active' ? 'disabled' : 'active' }))}
                      >
                        {u.status === 'active' ? t('admin.disable') : t('admin.enable')}
                      </button>
                    )}
                    <button onClick={() => reset(u)}>{t('admin.resetPassword')}</button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
      <form className="card" onSubmit={add}>
        <h2>{t('admin.add')}</h2>
        <Field label={t('field.username')} hint={t('field.username.hint')} value={username} onChange={setUsername} required />
        <Field label={t('field.displayName')} value={displayName} onChange={setDisplayName} />
        <Field label={t('field.password')} type="password" value={password} onChange={setPassword} autoComplete="new-password" required />
        <label className="field">
          <span className="field-label">{t('field.role')}</span>
          <select value={role} onChange={(e) => setRole(e.target.value as 'admin' | 'member')}>
            <option value="member">{t('role.member')}</option>
            <option value="admin">{t('role.admin')}</option>
          </select>
        </label>
        <button className="primary">{t('admin.add')}</button>
      </form>
    </>
  )
}
