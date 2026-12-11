import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { ar } from './ar'
import type { Language } from './dates'
import { fr, type TextKey } from './fr'

type Params = Record<string, string | number>

interface LanguageValue {
  language: Language
  setLanguage: (language: Language) => void
  t: (key: TextKey, params?: Params) => string
}

const texts: Record<Language, Record<TextKey, string>> = { fr, ar }
const STORAGE_KEY = 'wasl.language'

const LanguageContext = createContext<LanguageValue | null>(null)

function stored(): Language {
  return localStorage.getItem(STORAGE_KEY) === 'ar' ? 'ar' : 'fr'
}

export function LanguageProvider({ children }: { children: ReactNode }) {
  const [language, setLanguage] = useState<Language>(stored)

  useEffect(() => {
    document.documentElement.lang = language
    document.documentElement.dir = language === 'ar' ? 'rtl' : 'ltr'
    localStorage.setItem(STORAGE_KEY, language)
  }, [language])

  const t = useCallback(
    (key: TextKey, params?: Params) =>
      texts[language][key].replace(/\{(\w+)\}/g, (_, name: string) => String(params?.[name] ?? '')),
    [language],
  )

  const value = useMemo(() => ({ language, setLanguage, t }), [language, t])
  return <LanguageContext.Provider value={value}>{children}</LanguageContext.Provider>
}

export function useLanguage(): LanguageValue {
  const value = useContext(LanguageContext)
  if (!value) throw new Error('useLanguage outside LanguageProvider')
  return value
}
