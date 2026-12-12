import { useState } from 'react'
import logo from '../../web/src/assets/logo/wasl-logo.svg'
import { useLanguage } from './language'
import { Sandbox } from './sim/Sandbox'
import { SIM_TEXT } from './sim/text'
import { Tour } from './Tour'
import styles from './App.module.css'

// The simulation for the judges (#164): the sandbox first, where you build
// and break the network yourself; the guided tour beside it. ?view=tour opens
// the tour.
type View = 'sandbox' | 'tour'

export function App() {
  const { language, setLanguage, text } = useLanguage()
  const [view, setView] = useState<View>(() => (new URLSearchParams(location.search).get('view') === 'tour' ? 'tour' : 'sandbox'))
  const words = SIM_TEXT[language]
  const other = text.ui.switchLang as 'fr' | 'ar'

  return (
    <div className={styles.page}>
      <header className={styles.bar}>
        <div className={styles.place}>
          <img className={styles.logo} src={logo} width={64} height={24} alt="وصل" />
          <p className={styles.title}>{text.ui.simulation}</p>
          <nav className={styles.tabs}>
            {(['sandbox', 'tour'] as View[]).map((v) => (
              <button key={v} type="button" className={view === v ? styles.tabOn : styles.tab} aria-current={view === v ? 'page' : undefined} onClick={() => setView(v)}>
                {v === 'sandbox' ? words.tabSandbox : words.tabTour}
              </button>
            ))}
          </nav>
          <p className={styles.small}>{text.ui.invented}</p>
        </div>
        <button type="button" lang={other} className={other === 'ar' ? styles.switchAr : styles.switch} onClick={() => setLanguage(other)}>
          {text.ui.switch}
        </button>
      </header>

      {view === 'sandbox' ? <Sandbox language={language} /> : <Tour text={text} language={language} />}
    </div>
  )
}
