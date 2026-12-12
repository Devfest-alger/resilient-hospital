import { useState } from 'react'
import logo from '../../web/src/assets/logo/wasl-logo.svg'
import { useLanguage } from './language'
import { Live } from './live/Live'
import { LIVE_TEXT } from './live/text'
import { Sandbox } from './sim/Sandbox'
import { SIM_TEXT } from './sim/text'
import { Tour } from './Tour'
import styles from './App.module.css'

// The simulation for the judges (#164, #121): the sandbox first, where you
// build and break a network yourself; the live view of the real demo through
// the simulator; the guided tour. ?view=live or ?view=tour opens one of them.
type View = 'sandbox' | 'live' | 'tour'
const VIEWS: View[] = ['sandbox', 'live', 'tour']

export function App() {
  const { language, setLanguage, text } = useLanguage()
  const [view, setView] = useState<View>(() => {
    const asked = new URLSearchParams(location.search).get('view')
    return asked === 'tour' || asked === 'live' ? asked : 'sandbox'
  })
  const words = SIM_TEXT[language]
  const other = text.ui.switchLang as 'fr' | 'ar'

  return (
    <div className={styles.page}>
      <header className={styles.bar}>
        <div className={styles.place}>
          <img className={styles.logo} src={logo} width={64} height={24} alt="وصل" />
          <p className={styles.title}>{text.ui.simulation}</p>
          <nav className={styles.tabs}>
            {VIEWS.map((v) => (
              <button key={v} type="button" className={view === v ? styles.tabOn : styles.tab} aria-current={view === v ? 'page' : undefined} onClick={() => setView(v)}>
                {v === 'sandbox' ? words.tabSandbox : v === 'live' ? LIVE_TEXT[language].tabLive : words.tabTour}
              </button>
            ))}
          </nav>
          <p className={styles.small}>{text.ui.invented}</p>
        </div>
        <button type="button" lang={other} className={other === 'ar' ? styles.switchAr : styles.switch} onClick={() => setLanguage(other)}>
          {text.ui.switch}
        </button>
      </header>

      {view === 'sandbox' && <Sandbox language={language} />}
      {view === 'live' && <Live language={language} />}
      {view === 'tour' && <Tour text={text} language={language} />}
    </div>
  )
}
