import accepted from '../../assets/glyphs/accepted.svg'
import admitted from '../../assets/glyphs/admitted.svg'
import declined from '../../assets/glyphs/declined.svg'
import delivered from '../../assets/glyphs/delivered.svg'
import draft from '../../assets/glyphs/draft.svg'
import failed from '../../assets/glyphs/failed.svg'
import queued from '../../assets/glyphs/queued.svg'
import styles from './StateGlyph.module.css'

// Figma "State glyph" (103:833): shape first, colour second, readable in
// black and white. Never alone where a word is needed.
export type Glyph = 'draft' | 'queued' | 'delivered' | 'accepted' | 'admitted' | 'failed' | 'declined'

const SOURCES: Record<Glyph, { src: string; width: number }> = {
  draft: { src: draft, width: 14 },
  queued: { src: queued, width: 14 },
  delivered: { src: delivered, width: 14.5219 },
  accepted: { src: accepted, width: 14 },
  admitted: { src: admitted, width: 14 },
  failed: { src: failed, width: 14 },
  declined: { src: declined, width: 14 },
}

// `faded`: a step not reached yet, as in the "Suivi" timeline.
export function StateGlyph({ glyph, faded = false }: { glyph: Glyph; faded?: boolean }) {
  const { src, width } = SOURCES[glyph]
  return <img className={faded ? styles.faded : styles.glyph} src={src} width={width} height={14} alt="" />
}
