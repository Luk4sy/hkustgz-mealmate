import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react'
import type { Locale } from '../contracts/domain.ts'
import { MESSAGES, format } from './messages.ts'
import type { MessageKey } from './messages.ts'

const LOCALE_KEY = 'mealmate.v2.locale'

export type Translate = (key: MessageKey, vars?: Record<string, string | number>) => string

interface I18nValue {
  locale: Locale
  setLocale: (locale: Locale) => void
  t: Translate
}

const I18nContext = createContext<I18nValue | null>(null)

export function readStoredLocale(): Locale {
  try {
    const stored = globalThis.localStorage?.getItem(LOCALE_KEY)
    if (stored === 'zh' || stored === 'en') return stored
  } catch { /* storage may be blocked */ }
  const language = globalThis.navigator?.language ?? 'zh'
  return language.toLowerCase().startsWith('zh') ? 'zh' : 'en'
}

export function translator(locale: Locale): Translate {
  const table = MESSAGES[locale]
  return (key, vars) => format(table[key] ?? MESSAGES.zh[key] ?? key, vars)
}

export function I18nProvider({ initial, onChange, children }: {
  initial: Locale
  onChange?: (locale: Locale) => void
  children: React.ReactNode
}): React.JSX.Element {
  const [locale, setLocaleState] = useState<Locale>(initial)
  const setLocale = useCallback((next: Locale) => {
    setLocaleState(next)
    try { globalThis.localStorage?.setItem(LOCALE_KEY, next) } catch { /* ignore */ }
    onChange?.(next)
  }, [onChange])
  useEffect(() => {
    document.documentElement.lang = locale === 'zh' ? 'zh-CN' : 'en'
  }, [locale])
  const value = useMemo(() => ({ locale, setLocale, t: translator(locale) }), [locale, setLocale])
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>
}

export function useI18n(): I18nValue {
  const value = useContext(I18nContext)
  if (!value) throw new Error('useI18n must be used inside I18nProvider')
  return value
}
