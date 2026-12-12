import accepted from '../../web/src/assets/glyphs/accepted.svg'
import draft from '../../web/src/assets/glyphs/draft.svg'
import queued from '../../web/src/assets/glyphs/queued.svg'
import offline from '../../web/src/assets/icons/offline-link.svg'
import online from '../../web/src/assets/icons/online.svg'
import { Map } from './Map'
import type { Scene } from './scenes'
import type { TEXT } from './text'
import styles from './Stage.module.css'

// What stays on screen while the story scrolls: the scene's number, the
// connection banner as the screens show it, the map, and what waits.
type Words = (typeof TEXT)['fr']['ui']

type Props = {
  scene: Scene
  index: number
  count: number
  words: Words
  reduced: boolean
  onJump: (index: number) => void
}

export function Stage({ scene, index, count, words, reduced, onJump }: Props) {
  const banner = scene.banner
  return (
    <div className={styles.stage}>
      <nav className={styles.steps} aria-label={words.simulation}>
        {Array.from({ length: count }, (_, i) => (
          <button
            key={i}
            type="button"
            className={i === index ? styles.stepOn : styles.step}
            aria-current={i === index ? 'step' : undefined}
            onClick={() => onJump(i)}
          >
            <span className="data">{String(i).padStart(2, '0')}</span>
          </button>
        ))}
      </nav>

      <div className={styles.bannerSlot} aria-live="polite">
        {banner && (
          <p className={banner === 'back' ? styles.bannerBack : styles.banner}>
            <img src={banner === 'back' ? online : offline} width={18} height={18} alt="" />
            <span className={styles.bannerText}>
              {banner === 'pharmacy' ? words.bannerPharmacy : banner === 'hospitals' ? words.bannerHospitals : words.bannerBack}
            </span>
          </p>
        )}
      </div>

      <div className={styles.mapSlot}>
        <Map scene={scene} words={words} reduced={reduced} />
      </div>

      <div className={styles.panels}>
        {scene.agreement && (
          <section className={styles.panel}>
            <h3 className={`overline ${styles.panelTitle}`}>{words.agreement}</h3>
            <p className={styles.voters}>
              {(['a', 'b', 'c'] as const).map((h) => (
                <span key={h} className={scene.agreement![h] ? styles.voterOn : styles.voterOff}>
                  {h.toUpperCase()}
                </span>
              ))}
            </p>
            <p className={styles.state}>
              <img src={scene.agreement.state === 'agreed' ? accepted : scene.agreement.state === 'waiting' ? queued : draft} width={14} height={14} alt="" />
              <span>{scene.agreement.state === 'agreed' ? words.agreed : scene.agreement.state === 'waiting' ? words.waiting : words.local}</span>
            </p>
          </section>
        )}

        {scene.outbox !== null && (
          <section className={styles.panel}>
            <h3 className={`overline ${styles.panelTitle}`}>{words.outbox}</h3>
            <p className={styles.big}>
              {scene.outbox === 0 ? (
                words.outboxEmpty
              ) : (
                <>
                  <span className="data">{scene.outbox}</span> <img src={queued} width={14} height={14} alt="" />
                </>
              )}
            </p>
            {scene.outbox > 0 && <p className={styles.small}>{words.retry}</p>}
          </section>
        )}

        {scene.counters && (
          <section className={styles.panel}>
            <p className={styles.counter}>
              <span>{words.lost}</span>
              <span className={`data ${styles.zero}`}>0</span>
            </p>
            <p className={styles.counter}>
              <span>{words.duplicates}</span>
              <span className={`data ${styles.zero}`}>0</span>
            </p>
          </section>
        )}
      </div>

      <p className={styles.legend}>
        <span className={styles.legendLan}>{words.legendLan}</span>
        <span className={styles.legendInternet}>{words.legendInternet}</span>
        <span className={styles.legendRequest}>{words.legendMessage}</span>
      </p>
    </div>
  )
}
