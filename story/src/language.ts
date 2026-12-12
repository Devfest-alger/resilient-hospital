import { useEffect, useState } from 'react'
import { TEXT, type Language } from './text'

// The same choice as the screens (web/): kept under wasl.language, French by
// default. ?lang=ar in the address wins, so a link can open in Arabic.
const KEY = 'wasl.language'

function first(): Language {
  const asked = new URLSearchParams(location.search).get('lang')
  if (asked === 'fr' || asked === 'ar') return asked
  return localStorage.getItem(KEY) === 'ar' ? 'ar' : 'fr'
}

export function useLanguage() {
  const [language, setLanguage] = useState<Language>(first)
  useEffect(() => {
    localStorage.setItem(KEY, language)
    document.documentElement.lang = language
    document.documentElement.dir = language === 'ar' ? 'rtl' : 'ltr'
  }, [language])
  return { language, setLanguage, text: TEXT[language] }
}

// "Reduce motion": no moving dots, every scene still reads.
export function useReducedMotion(): boolean {
  const query = '(prefers-reduced-motion: reduce)'
  const [reduced, setReduced] = useState(() => matchMedia(query).matches)
  useEffect(() => {
    const list = matchMedia(query)
    const change = () => setReduced(list.matches)
    list.addEventListener('change', change)
    return () => list.removeEventListener('change', change)
  }, [])
  return reduced
}
