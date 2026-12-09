import { describe, expect, it } from 'vitest'
import { ApiError } from './api'
import { detectLocale, errorMessage, messages, translator } from './i18n'

describe('i18n', () => {
  it('has the same keys in every locale', () => {
    expect(Object.keys(messages.en).sort()).toEqual(Object.keys(messages.ja).sort())
  })

  it('has no empty strings', () => {
    for (const dict of Object.values(messages)) {
      for (const [k, v] of Object.entries(dict)) expect(v, k).not.toBe('')
    }
  })

  it('interpolates variables', () => {
    expect(translator('ja')('home.welcome', { name: '太郎' })).toBe('ようこそ、太郎 さん')
    expect(translator('en')('field.password.hint', { n: 10 })).toBe('At least 10 characters')
  })

  it('maps API error codes', () => {
    const t = translator('en')
    expect(errorMessage(t, new ApiError(401, 'invalid_credentials', 'x'))).toBe('Wrong username or password')
    expect(errorMessage(t, new ApiError(500, 'something_new', 'x'))).toBe('Something went wrong')
    expect(errorMessage(t, new Error('boom'))).toBe('Something went wrong')
  })

  it('detects the locale', () => {
    expect(detectLocale('en', ['ja-JP'], 'ja')).toBe('en')
    expect(detectLocale(null, ['ja-JP', 'en'], 'en')).toBe('ja')
    expect(detectLocale(null, ['en-US'], 'ja')).toBe('en')
    expect(detectLocale(null, ['fr-FR'], 'ja')).toBe('ja')
  })
})
