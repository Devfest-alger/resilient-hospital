import { useMutation } from '@tanstack/react-query'
import jsQR from 'jsqr'
import { useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { readPaper, submitPaper, type PaperView } from '../../api/paper'
import { Button } from '../../components/Button/Button'
import { SectionLabel } from '../../components/SectionLabel/SectionLabel'
import type { TextKey } from '../../i18n/fr'
import { useLanguage } from '../../i18n/i18n'
import { formatDate } from '../patients/patients'
import { addCode, complete, entriesOf, scannedCount, type Group } from './paperCodes'
import styles from './Transfers.module.css'

// #46: the receiving hospital reads form n°03's codes, offline: from the
// camera, a photo, or their text. It sees who signed each entry and, if it
// is locked for this hospital, what it says; then submits them, to be agreed
// when the other hospitals answer. The gateway checks every byte again.

type Detector = { detect(src: CanvasImageSource): Promise<{ rawValue: string }[]> }
const detector = (): Detector | null => {
  const D = (globalThis as { BarcodeDetector?: new (o: { formats: string[] }) => Detector }).BarcodeDetector
  return D ? new D({ formats: ['qr_code'] }) : null
}

// Every code an image holds: the browser's detector finds several; jsQR finds
// one, so it also looks at each half (a page holds two codes side by side).
async function codesIn(canvas: HTMLCanvasElement): Promise<string[]> {
  const d = detector()
  if (d) {
    try {
      const found = await d.detect(canvas)
      if (found.length) return found.map((f) => f.rawValue)
    } catch {
      // fall through to jsQR
    }
  }
  const ctx = canvas.getContext('2d', { willReadFrequently: true })!
  const out = new Set<string>()
  const { width: w, height: h } = canvas
  for (const [x, y, cw, ch] of [
    [0, 0, w, h],
    [0, 0, w / 2, h],
    [w / 2, 0, w / 2, h],
    [0, 0, w, h / 2],
    [0, h / 2, w, h / 2],
  ]) {
    const img = ctx.getImageData(x, y, Math.floor(cw), Math.floor(ch))
    const r = jsQR(img.data, img.width, img.height)
    if (r?.data) out.add(r.data)
  }
  return [...out]
}

export function ScanPaper() {
  const { t } = useLanguage()
  const [groups, setGroups] = useState<Group[]>([])
  const [text, setText] = useState('')
  const [note, setNote] = useState('')
  const [camera, setCamera] = useState(false)
  const video = useRef<HTMLVideoElement>(null)
  const canvas = useRef<HTMLCanvasElement>(document.createElement('canvas'))

  const add = (codes: string[]) =>
    setGroups((g) => {
      let next = g
      for (const c of codes) next = addCode(next, c).groups
      return next
    })

  const read = useMutation({ mutationFn: () => readPaper(entriesOf(groups)) })
  const submit = useMutation({ mutationFn: () => submitPaper(entriesOf(groups)) })

  // The camera: a frame every 300 ms, until stopped or the screen is left.
  useEffect(() => {
    if (!camera) return
    let stream: MediaStream | null = null
    let timer = 0
    let stopped = false
    navigator.mediaDevices
      .getUserMedia({ video: { facingMode: 'environment' } })
      .then((s) => {
        if (stopped) return s.getTracks().forEach((x) => x.stop())
        stream = s
        const v = video.current!
        v.srcObject = s
        v.play()
        timer = window.setInterval(async () => {
          if (!v.videoWidth) return
          const c = canvas.current
          c.width = v.videoWidth
          c.height = v.videoHeight
          c.getContext('2d')!.drawImage(v, 0, 0)
          add(await codesIn(c))
        }, 300)
      })
      .catch(() => {
        setNote(t('paper.noCamera'))
        setCamera(false)
      })
    return () => {
      stopped = true
      window.clearInterval(timer)
      stream?.getTracks().forEach((x) => x.stop())
    }
  }, [camera, t])

  const photo = (file: File | undefined) => {
    if (!file) return
    const url = URL.createObjectURL(file)
    const img = new Image()
    img.onload = async () => {
      const c = canvas.current
      c.width = img.naturalWidth
      c.height = img.naturalHeight
      c.getContext('2d')!.drawImage(img, 0, 0)
      URL.revokeObjectURL(url)
      const found = await codesIn(c)
      if (!found.length) setNote(t('paper.notFound'))
      add(found)
    }
    img.src = url
  }

  const views: PaperView[] | undefined = submit.data ?? read.data
  const error = (submit.error ?? read.error) as Error | null
  const ready = entriesOf(groups).length > 0

  return (
    <div className={styles.screen}>
      <section className={styles.column} aria-labelledby="scan">
        <SectionLabel number="01" id="scan" title={t('paper.title')} />
        <p className={styles.sub}>{t('paper.hint')}</p>
        <div className={styles.actions}>
          <Button
            kind="secondary"
            onClick={() => {
              if (!camera && !navigator.mediaDevices) return setNote(t('paper.noCamera'))
              setCamera(!camera)
            }}
          >
            {camera ? t('paper.stopCamera') : t('paper.camera')}
          </Button>
          <label className={styles.file}>
            {t('paper.photo')}
            <input type="file" accept="image/*" onChange={(e) => photo(e.target.files?.[0])} />
          </label>
        </div>
        {camera && <video ref={video} className={styles.video} muted playsInline />}
        <label className={styles.sub} htmlFor="paper-text">
          {t('paper.paste')}
        </label>
        <textarea id="paper-text" className={styles.paste} rows={4} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} />
        <div className={styles.actions}>
          <Button
            kind="secondary"
            onClick={() => {
              add(text.split(/\s*\n\s*/).filter(Boolean))
              setText('')
            }}
          >
            {t('paper.add')}
          </Button>
        </div>
        {note && <p className={styles.sub}>{note}</p>}
        <ul className={styles.list}>
          {groups.map((g, k) => (
            <li key={g.tag}>
              {complete(g) ? '✓ ' : '… '}
              {t('paper.entry', { k: String(k + 1), got: String(scannedCount(g)), n: String(g.n) })} · <span className="data">{g.tag}</span>
            </li>
          ))}
        </ul>
        <div className={styles.actions}>
          <Button kind="secondary" disabled={!ready || read.isPending} onClick={() => read.mutate()}>
            {t('paper.read')}
          </Button>
          <Button disabled={!ready || !read.data || submit.isPending || !!submit.data} onClick={() => submit.mutate()}>
            {t('paper.submit')}
          </Button>
          <Button
            kind="secondary"
            onClick={() => {
              setGroups([])
              setNote('')
              read.reset()
              submit.reset()
            }}
          >
            {t('paper.clear')}
          </Button>
        </div>
        {error && <p className={styles.error}>{error instanceof ApiError ? error.message : String(error)}</p>}
      </section>
      <section className={styles.column} aria-labelledby="entries">
        <SectionLabel number="02" id="entries" title={t('nav.paper')} count={views?.length ?? 0} />
        {views?.map((v) => (
          <article key={v.entry_id} className={styles.row}>
            <h3>
              {t(`paper.type.${v.type}` as TextKey) ?? v.type} · <strong>{t('paper.signedBy', { h: v.signed_by })}</strong>
            </h3>
            <p className={styles.sub}>{t('paper.author', { who: v.author, at: formatDate(new Date(v.created_at * 1000).toISOString()) })}</p>
            {v.readable ? (
              <>
                {v.text && <p>{v.text}</p>}
                {v.patient && (
                  <p>
                    {v.patient.name_fr} {v.patient.name_ar && <span dir="rtl">· {v.patient.name_ar}</span>}
                  </p>
                )}
                {!!v.keys && <p className={styles.sub}>{t('paper.keys', { n: String(v.keys) })}</p>}
              </>
            ) : (
              <p className={styles.sub}>{t('paper.unreadable')}</p>
            )}
            <p className={styles.sub}>
              {v.result ? t(`paper.result.${v.result.answer}` as TextKey) || v.result.answer : t(`paper.here.${v.here}` as TextKey)}
              {v.result?.reason && v.result.answer === 'rejected' ? ` · ${v.result.reason}` : ''}
            </p>
          </article>
        ))}
        {submit.data && <p className={styles.sub}>{t('paper.admit')}</p>}
      </section>
    </div>
  )
}
