import { useEffect, useRef, useState } from 'react'
import logo from '../../web/src/assets/logo/wasl-logo.svg'
import { useLanguage, useReducedMotion } from './language'
import { SCENES } from './scenes'
import { Stage } from './Stage'
import styles from './App.module.css'

// The story (#164): scroll through the scenes, the map follows. The scene in
// the middle of the window is the one the map shows.
export function App() {
  const { language, setLanguage, text } = useLanguage()
  const reduced = useReducedMotion()
  const [active, setActive] = useState(0)
  const sections = useRef<(HTMLElement | null)[]>([])

  useEffect(() => {
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.isIntersecting) setActive(Number((entry.target as HTMLElement).dataset.index))
        }
      },
      { rootMargin: '-50% 0px -50% 0px' },
    )
    for (const section of sections.current) if (section) observer.observe(section)
    return () => observer.disconnect()
  }, [])

  const jump = (index: number) => sections.current[index]?.scrollIntoView({ block: 'center' })
  const other = text.ui.switchLang as 'fr' | 'ar'

  return (
    <div className={styles.page}>
      <header className={styles.bar}>
        <div className={styles.place}>
          <img className={styles.logo} src={logo} width={64} height={24} alt="وصل" />
          <p className={styles.title}>{text.ui.simulation}</p>
          <p className={styles.small}>{text.ui.invented}</p>
        </div>
        <button type="button" lang={other} className={other === 'ar' ? styles.switchAr : styles.switch} onClick={() => setLanguage(other)}>
          {text.ui.switch}
        </button>
      </header>

      <main className={styles.main}>
        <div className={styles.story}>
          {text.scenes.map((scene, i) => (
            <section
              key={`${language}-${i}`}
              ref={(el) => {
                sections.current[i] = el
              }}
              data-index={i}
              className={i === 0 ? styles.first : i === active ? styles.sceneOn : styles.scene}
              aria-labelledby={`scene-${i}`}
            >
              <p className={`overline ${styles.kicker}`}>{scene.kicker}</p>
              <h2 id={`scene-${i}`} className={i === 0 ? styles.display : styles.heading}>
                {scene.title}
              </h2>
              {scene.body.map((p) => (
                <p key={p} className={styles.body}>
                  {p}
                </p>
              ))}
              <aside className={styles.fact}>
                <p className={`overline ${styles.factLabel}`}>{text.ui.fact}</p>
                <p className={styles.factText}>{scene.fact}</p>
              </aside>
              {i === 0 && (
                <p className={styles.hint} aria-hidden="true">
                  {text.ui.scrollHint} ↓
                </p>
              )}
            </section>
          ))}
        </div>

        <div className={styles.stageSlot}>
          <Stage scene={SCENES[active]} index={active} count={SCENES.length} words={text.ui} reduced={reduced} onJump={jump} />
        </div>
      </main>
    </div>
  )
}
