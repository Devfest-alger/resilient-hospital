export type Language = 'fr' | 'ar'

const TIME_ZONE = 'Africa/Algiers'

// Algeria uses Western digits and the Maghreb month names (ديسمبر, أفريل).
const locales: Record<Language, string> = { fr: 'fr-DZ', ar: 'ar-DZ-u-nu-latn' }

export function formatTime(date: Date): string {
  return new Intl.DateTimeFormat('fr-DZ', {
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
    timeZone: TIME_ZONE,
  }).format(date)
}

export function formatDay(date: Date, language: Language): string {
  const text = new Intl.DateTimeFormat(locales[language], {
    weekday: 'long',
    day: 'numeric',
    month: 'long',
    timeZone: TIME_ZONE,
  }).format(date)
  return language === 'fr' ? text.charAt(0).toUpperCase() + text.slice(1) : text
}
