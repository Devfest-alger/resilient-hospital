import { useQuery } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useParams } from 'react-router'
import { bloodGroup, medicineName, medicineQuantity } from '../../api/directory'
import { getNodeInfo } from '../../api/node'
import { getCare, getPatient } from '../../api/patients'
import { listRequests } from '../../api/requests'
import { getSharedFile } from '../../api/shared'
import { getPaper } from '../../api/paper'
import { getTransfer } from '../../api/transfers'
import { Button } from '../../components/Button/Button'
import { QrCode } from '../../components/QrCode/QrCode'
import { ageOf, formatNin } from '../../i18n/patient'
import { useSession } from '../../session/SessionProvider'
import { formatDate } from '../patients/patients'
import styles from './TransferForm.module.css'

// M4-02 (#45): the evacuation form n°03, filled from the record. Every label
// is in French and Arabic at once, whatever the screen's language: the form
// travels with the patient, and is read by people who did not choose the
// language. Everything important is written in full, readable without
// scanning anything.

const dateTime = (at: string) => {
  const d = new Date(at)
  return `${formatDate(at)} ${d.toLocaleTimeString('fr-DZ', { hour: '2-digit', minute: '2-digit' })}`
}

function Line({ fr, ar, children }: { fr: string; ar: string; children: ReactNode }) {
  return (
    <div className={styles.line}>
      <p className={styles.label}>
        <span lang="fr">{fr}</span>
        <span lang="ar" dir="rtl">
          {ar}
        </span>
      </p>
      <div className={styles.value}>{children}</div>
    </div>
  )
}

const urgency = {
  urgent: ['Urgent', 'مستعجل'],
  very_urgent: ['Très urgent', 'مستعجل جدا'],
  life_threatening: ['Urgence vitale', 'خطر على الحياة'],
} as const

const how = {
  screen: ['Accord à l’écran', 'موافقة على الشاشة'],
  phone: ['Accord par téléphone', 'موافقة هاتفية'],
  none: ['Sans accord : urgence vitale', 'دون موافقة: خطر على الحياة'],
} as const

export function TransferForm() {
  const { id = '' } = useParams()
  const { person } = useSession()
  const transfer = useQuery({ queryKey: ['transfer', 'out', id], queryFn: () => getTransfer('out', id) })
  const patientId = transfer.data?.patient ?? ''
  const patient = useQuery({ queryKey: ['patient', patientId], queryFn: () => getPatient(patientId), enabled: !!patientId })
  const care = useQuery({ queryKey: ['care', patientId], queryFn: () => getCare(patientId), enabled: !!patientId })
  const shared = useQuery({ queryKey: ['shared', patientId], queryFn: () => getSharedFile(patientId), enabled: !!patientId })
  const requests = useQuery({ queryKey: ['requests', 'out'], queryFn: () => listRequests('out') })
  const state = transfer.data?.state
  const printed = state === 'confirmed' || state === 'arrived' || state === 'to_check'
  const paper = useQuery({ queryKey: ['paper', id], queryFn: () => getPaper(id), enabled: printed, retry: false })

  if (transfer.isError) return <p className={styles.missing}>Transfert introuvable · التحويل غير موجود</p>
  if (!transfer.data || !patient.data) return null

  const x = transfer.data
  const p = patient.data
  const r = x.request
  const age = ageOf(p)
  const allergies = care.data?.allergies
  const given = (care.data?.entries ?? []).filter((e) => e.medicine).sort((a, b) => a.at.localeCompare(b.at))
  const released = (shared.data?.entries ?? []).filter((e) => (e.type === 'lab' || e.type === 'imaging') && e.readable && e.label === 'agreed')
  const pending = (requests.data ?? []).filter(
    (q) => q.patient === p.id && (q.kind === 'lab' || q.kind === 'imaging') && q.state !== 'done' && q.state !== 'cancelled' && q.state !== 'declined',
  )
  const confirmed = x.steps.find((s) => s.what === 'confirmed')

  return (
    <article className={styles.form}>
      <header className={styles.header}>
        <p className={styles.number}>N° 03</p>
        <h1>
          <span lang="fr">Fiche d’évacuation sanitaire</span>
          <span lang="ar" dir="rtl">
            بطاقة الإجلاء الصحي
          </span>
        </h1>
        <Button kind="secondary" className={styles.print} onClick={() => window.print()}>
          Imprimer · طباعة
        </Button>
        <p className="data">{x.id}</p>
      </header>

      <section>
        <Line fr="Établissement d’origine" ar="المؤسسة المرسلة">
          {getNodeInfo(person, 'fr').hospital}
        </Line>
        <Line fr="Établissement d’accueil" ar="المؤسسة المستقبلة">
          {x.peer}
        </Line>
        <Line fr="Degré d’urgence" ar="درجة الاستعجال">
          {urgency[r.urgency][0]} · <span dir="rtl">{urgency[r.urgency][1]}</span>
        </Line>
      </section>

      <section>
        <h2>Patient · المريض</h2>
        <Line fr="Nom, prénom" ar="الاسم واللقب">
          {p.name_fr || '—'} {p.name_ar && <span dir="rtl"> · {p.name_ar}</span>}
        </Line>
        <Line fr="Sexe, âge" ar="الجنس، السن">
          {p.sex} · {age === null ? '—' : `${age} ans`}
          {p.birth_date ? ` · ${p.birth_date}` : ''}
        </Line>
        <Line fr="NIN" ar="رقم التعريف الوطني">
          <span className="data">{p.nin ? formatNin(p.nin) : 'Non confirmé · غير مؤكد'}</span>
        </Line>
        <Line fr="Groupe sanguin" ar="فصيلة الدم">
          <strong>{bloodGroup(p.id)}</strong> — À recontrôler avant transfusion · <span dir="rtl">يجب إعادة التحقق قبل نقل الدم</span>
        </Line>
        <Line fr="Allergies" ar="الحساسية">
          <strong>
            {allergies?.status === 'known'
              ? (allergies.items ?? []).join(', ')
              : allergies?.status === 'none'
                ? 'Aucune connue · لا توجد'
                : 'Inconnues · غير معروفة'}
          </strong>
        </Line>
      </section>

      <section>
        <h2>Motif et état · السبب والحالة</h2>
        <Line fr="Motif de l’évacuation" ar="سبب الإجلاء">
          {r.reason}
        </Line>
        <Line fr="État du patient" ar="حالة المريض">
          {r.condition}
        </Line>
        <Line fr="Besoins à l’arrivée" ar="الاحتياجات عند الوصول">
          {r.needs || '—'}
        </Line>
      </section>

      <section>
        <h2>Traitements reçus · العلاجات المقدمة</h2>
        {given.length === 0 && <p>—</p>}
        <ul className={styles.list}>
          {given.map((e, i) => (
            <li key={i}>
              <span className="data">{dateTime(e.at)}</span> · {medicineName(e.medicine!.medicine, 'fr')} ·{' '}
              {medicineQuantity(e.medicine!.medicine, e.medicine!.quantity, 'fr')} · {e.by}
            </li>
          ))}
        </ul>
      </section>

      <section>
        <h2>Résultats · النتائج</h2>
        <Line fr="Résultats validés" ar="النتائج المصادق عليها">
          {released.length === 0 ? (
            '—'
          ) : (
            <ul className={styles.list}>
              {released.map((e) => (
                <li key={e.entry_id}>
                  {e.type === 'lab' ? 'Biologie' : 'Imagerie'} · {e.text || '—'} ·{' '}
                  <span className="data">{dateTime(new Date(e.created_at * 1000).toISOString())}</span>
                </li>
              ))}
            </ul>
          )}
        </Line>
        <Line fr="Résultats en attente" ar="النتائج المنتظرة">
          {pending.length === 0 ? (
            '—'
          ) : (
            <ul className={styles.list}>
              {pending.map((q) => (
                <li key={q.id}>
                  {q.kind === 'lab' ? 'Biologie' : 'Imagerie'} · {q.reason} · demandé le <span className="data">{dateTime(q.created_at)}</span>
                </li>
              ))}
            </ul>
          )}
        </Line>
      </section>

      <section>
        <h2>Accord de l’établissement d’accueil · موافقة المؤسسة المستقبلة</h2>
        {x.agreement ? (
          <>
            <Line fr="Mode" ar="الطريقة">
              {how[x.agreement.how][0]} · <span dir="rtl">{how[x.agreement.how][1]}</span>
            </Line>
            {x.agreement.who && (
              <Line fr="Accordé par" ar="الموافق">
                {x.agreement.who}
              </Line>
            )}
            {x.agreement.number && (
              <Line fr="Numéro appelé" ar="الرقم المتصل به">
                <span className="data">{x.agreement.number}</span>
              </Line>
            )}
            <Line fr="Date et heure" ar="التاريخ والساعة">
              <span className="data">{dateTime(x.agreement.at)}</span>
            </Line>
            {x.agreement.note && (
              <Line fr="Observation" ar="ملاحظة">
                {x.agreement.note}
              </Line>
            )}
          </>
        ) : (
          <p>En attente · في الانتظار</p>
        )}
      </section>

      <section className={styles.signatures}>
        <div>
          <p>
            Médecin demandeur · الطبيب الطالب
            <br />
            <span className="data">
              {r.asked_by} · {dateTime(r.asked_at)}
            </span>
          </p>
          <div className={styles.sign} />
        </div>
        <div>
          <p>
            Directeur de garde · مدير المناوبة
            <br />
            <span className="data">{confirmed ? `${confirmed.by} · ${dateTime(confirmed.at)}` : 'Non confirmé · غير مؤكد'}</span>
          </p>
          <div className={styles.sign} />
        </div>
      </section>
      {paper.data && <PaperCodes printed={paper.data} />}
      <footer className={styles.footer}>Données inventées pour la démonstration · بيانات وهمية للعرض</footer>
    </article>
  )
}

const what = {
  access_grant: ['Accès au dossier partagé', 'الإذن بالاطلاع على الملف المشترك'],
  transfer: ['Transfert', 'التحويل'],
} as const

// #46: the signed entries, as QR codes, two to a page, each at least 7 cm.
// With the network dead they travel with the patient: the receiving hospital
// scans them all, the access first, and submits them when it can.
function PaperCodes({ printed }: { printed: { what: 'access_grant' | 'transfer'; codes: string[] }[] }) {
  const all = printed.flatMap((e, k) => e.codes.map((c, i) => ({ c, label: `${k + 1}. ${what[e.what][0]} · ${i + 1}/${e.codes.length}`, ar: what[e.what][1] })))
  const pages: (typeof all)[] = []
  for (let i = 0; i < all.length; i += 2) pages.push(all.slice(i, i + 2))
  return (
    <section className={styles.codes} aria-label="Codes à scanner · رموز للمسح">
      <h2>Codes à scanner si le réseau est coupé · رموز للمسح عند انقطاع الشبكة</h2>
      <p>
        Scanner tous les codes à l’hôpital d’accueil, écran « Fiche papier ». Signés par cet hôpital : un code modifié est refusé.
        <br />
        <span dir="rtl">تمسح كل الرموز في المستشفى المستقبل، شاشة «البطاقة الورقية». موقعة من هذا المستشفى: يرفض كل رمز معدل.</span>
      </p>
      {pages.map((page, p) => (
        <div key={p} className={styles.codePage}>
          {page.map(({ c, label, ar }) => (
            <figure key={c} className={styles.code}>
              <QrCode text={c} label={label} className={styles.qr} />
              <figcaption>
                {label} · <span dir="rtl">{ar}</span>
                <br />
                <span className="data">{c.slice(0, 9)}</span>
              </figcaption>
            </figure>
          ))}
        </div>
      ))}
    </section>
  )
}
