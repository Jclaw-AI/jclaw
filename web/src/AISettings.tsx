import { useEffect, useState, type FormEvent } from 'react'
import { aiApi, type AISettings } from './api'
import { errorMessage, useI18n } from './i18n'
import { apirouterSignup } from './links'

const defaults: Record<AISettings['protocol'], string> = {
  openai: 'https://apirouter.jp/v1',
  anthropic: 'https://apirouter.jp',
}

export default function AISettingsPage() {
  const { t } = useI18n()
  const [s, setS] = useState<AISettings | null>(null)
  const [apiKey, setApiKey] = useState('')
  const [error, setError] = useState('')
  const [ok, setOk] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    aiApi.get().then(setS, (e) => setError(errorMessage(t, e)))
  }, [t])

  if (!s) return <section className="card">{error ? <p className="notice notice-error">{error}</p> : t('common.loading')}</section>

  const set = (patch: Partial<AISettings>) => setS({ ...s, ...patch })
  const body = () => ({
    enabled: s.enabled,
    protocol: s.protocol,
    base_url: s.base_url,
    model: s.model,
    system_prompt: s.system_prompt,
    ...(apiKey ? { api_key: apiKey } : {}),
  })

  const save = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    setOk('')
    try {
      setS(await aiApi.put(body()))
      setApiKey('')
      setOk(t('common.saved'))
    } catch (err) {
      setError(errorMessage(t, err))
    } finally {
      setBusy(false)
    }
  }

  const test = async () => {
    setBusy(true)
    setError('')
    setOk('')
    try {
      const r = await aiApi.test(body())
      if (r.ok) setOk(t('ai.testOk', { reply: r.reply ?? '' }))
      else setError(t('ai.testFailed', { error: r.error ?? '' }))
    } catch (err) {
      setError(errorMessage(t, err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="card">
      <h1>{t('ai.title')}</h1>
      <p className="muted">{t('ai.lead')}</p>
      {s.source === 'env' && <p className="muted">{t('ai.fromEnv')}</p>}
      <form onSubmit={save}>
        <label className="check">
          <input type="checkbox" checked={s.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
          {t('ai.enabled')}
        </label>
        <label className="field">
          <span className="field-label">{t('ai.protocol')}</span>
          <select
            value={s.protocol}
            onChange={(e) => {
              const protocol = e.target.value as AISettings['protocol']
              // Switch the default endpoint along with the protocol.
              const base = Object.values(defaults).includes(s.base_url) ? defaults[protocol] : s.base_url
              set({ protocol, base_url: base })
            }}
          >
            <option value="openai">{t('ai.protocol.openai')}</option>
            <option value="anthropic">{t('ai.protocol.anthropic')}</option>
          </select>
        </label>
        <label className="field">
          <span className="field-label">{t('ai.baseURL')}</span>
          <input value={s.base_url} onChange={(e) => set({ base_url: e.target.value })} required />
          <span className="field-hint">{t('ai.baseURL.hint')}</span>
        </label>
        <label className="field">
          <span className="field-label">{t('ai.apiKey')}</span>
          <input
            type="password"
            value={apiKey}
            onChange={(e) => setApiKey(e.target.value)}
            placeholder={s.has_api_key ? t('ai.apiKey.keep') : ''}
            autoComplete="off"
          />
          <span className="field-hint">
            {t('ai.apiKey.hint')}{' '}
            <a href={apirouterSignup('admin')} target="_blank" rel="noopener">
              {t('ai.getKey')}
            </a>
          </span>
        </label>
        <label className="field">
          <span className="field-label">{t('ai.model')}</span>
          <input value={s.model} onChange={(e) => set({ model: e.target.value })} placeholder="gpt-4.1-mini / claude-sonnet-4-5" />
          <span className="field-hint">{t('ai.model.hint')}</span>
        </label>
        <label className="field">
          <span className="field-label">
            {t('ai.systemPrompt')} <span className="muted">（{t('common.optional')}）</span>
          </span>
          <textarea
            className="textarea"
            rows={4}
            value={s.system_prompt}
            maxLength={4000}
            onChange={(e) => set({ system_prompt: e.target.value })}
            placeholder={t('ai.systemPrompt.hint')}
          />
        </label>
        {error && (
          <p className="notice notice-error" role="alert">
            {error}
          </p>
        )}
        {ok && (
          <p className="notice notice-ok" role="status">
            {ok}
          </p>
        )}
        <div className="modal-actions">
          <button type="button" onClick={() => void test()} disabled={busy || !s.model}>
            {t('ai.test')}
          </button>
          <button className="primary" disabled={busy}>
            {t('common.save')}
          </button>
        </div>
      </form>
      <h2>{t('ai.howTo')}</h2>
      <ul className="muted">
        <li>{t('ai.howTo.dm')}</li>
        <li>{t('ai.howTo.mention')}</li>
      </ul>
    </section>
  )
}
