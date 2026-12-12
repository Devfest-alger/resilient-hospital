import { useLanguage } from '../i18n/i18n'
import { useSession } from '../session/SessionProvider'
import { InboxScreen } from './inbox/InboxScreen'
import { LabDetail } from './inbox/LabDetail'
import { PharmacyDetail } from './inbox/PharmacyDetail'
import { NetworkScreen } from './network/NetworkScreen'
import { FindPatient } from './patients/FindPatient'
import { MaternityWorkList } from './work-list/MaternityWorkList'
import styles from './Home.module.css'

// "#/": each post opens on its own work. Care departments see what they sent
// (S2a, S2d in Arabic); the pharmacy and the laboratory what they receive
// (S2c, S2b); the gateway the network (S9); admission finds and registers
// patients (S3, #38). Other departments get their screens in their issues.
export function Home() {
  const { t } = useLanguage()
  const { person } = useSession()
  const department = person?.roles[0]?.department
  if (department === 'maternity' || department === 'surgery') return <MaternityWorkList />
  if (department === 'pharmacy') {
    return (
      <InboxScreen
        department="pharmacy"
        hint="pharmacy.hint"
        detail={(r, patient) => <PharmacyDetail key={r.id} request={r} patient={patient} />}
      />
    )
  }
  if (department === 'laboratory') {
    return <InboxScreen department="laboratory" hint="lab.hint" detail={(r) => <LabDetail key={r.id} request={r} />} />
  }
  if (department === 'gateway') return <NetworkScreen />
  if (department === 'admission') return <FindPatient />
  return <p className={styles.soon}>{t('home.soon')}</p>
}
