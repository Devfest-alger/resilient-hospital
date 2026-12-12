import type { ReactNode } from 'react'
import type { AllergyState } from '../../api/types'
import { Allergy } from '../Allergy/Allergy'
import { SectionLabel } from '../SectionLabel/SectionLabel'
import styles from './PatientStrip.module.css'

// Figma "Patient strip" (112:1085): the top of the record, always visible
// once a patient is selected. Name, age, sex, group, NIN, reason, allergies.
export interface StripField {
  label: string
  value: ReactNode
  kind?: 'name' | 'data' | 'wide'
}

type Props = { number: string; title: string; fields: StripField[]; allergies: AllergyState | undefined }

export function PatientStrip({ number, title, fields, allergies }: Props) {
  return (
    <section className={styles.strip} aria-labelledby="patient-strip">
      <SectionLabel number={number} title={title} id="patient-strip" />
      <div className={styles.row}>
        <dl className={styles.fields}>
          {fields.map((f) => (
            <div key={f.label} className={f.kind === 'wide' ? styles.wide : styles.field}>
              <dt className={`overline ${styles.label}`}>{f.label}</dt>
              <dd className={f.kind === 'name' ? styles.name : f.kind === 'data' ? `data ${styles.data}` : styles.value}>{f.value}</dd>
            </div>
          ))}
        </dl>
        <Allergy allergies={allergies} />
      </div>
    </section>
  )
}
