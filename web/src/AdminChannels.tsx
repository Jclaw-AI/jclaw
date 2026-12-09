import { useCallback, useEffect, useState } from 'react'
import { adminChatApi, type AdminChannel } from './api'
import { errorMessage, useI18n } from './i18n'

export default function AdminChannelsPage() {
  const { t, locale } = useI18n()
  const [list, setList] = useState<AdminChannel[] | null>(null)
  const [error, setError] = useState('')

  const load = useCallback(() => {
    adminChatApi.channels().then(setList, (e) => setError(errorMessage(t, e)))
  }, [t])
  useEffect(load, [load])

  const archive = async (c: AdminChannel) => {
    if (!confirm(t('channels.archiveConfirm', { name: c.display_name }))) return
    try {
      await adminChatApi.archive(c.id)
      load()
    } catch (e) {
      setError(errorMessage(t, e))
    }
  }

  const date = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' })

  return (
    <section className="card">
      <h1>{t('channels.title')}</h1>
      <p className="muted">{t('channels.lead')}</p>
      {error && (
        <p className="notice notice-error" role="alert">
          {error}
        </p>
      )}
      {list === null && !error && <p className="muted">{t('common.loading')}</p>}
      {list && (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>{t('channels.name')}</th>
                <th>{t('channels.type')}</th>
                <th>{t('channels.members')}</th>
                <th>{t('channels.messages')}</th>
                <th>{t('channels.lastPost')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {list.map((c) => (
                <tr key={c.id}>
                  <td>
                    <strong>{c.display_name}</strong>
                    {c.purpose && <div className="muted">{c.purpose}</div>}
                  </td>
                  <td>{c.type === 'private' ? t('channels.private') : t('channels.public')}</td>
                  <td>{c.members}</td>
                  <td>{c.messages}</td>
                  <td>{c.last_post_at ? date.format(c.last_post_at) : '—'}</td>
                  <td className="actions">
                    {!c.default && <button onClick={() => void archive(c)}>{t('channels.archive')}</button>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
