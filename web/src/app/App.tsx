import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createHashRouter, Navigate } from 'react-router'
import { RouterProvider } from 'react-router/dom'
import { MockTag } from '../components/MockTag/MockTag'
import { LanguageProvider } from '../i18n/i18n'
import { Home } from '../screens/Home'
import { Audit } from '../screens/admin/Audit'
import { Hospitals } from '../screens/admin/Hospitals'
import { Staff } from '../screens/admin/Staff'
import { Beds } from '../screens/beds/Beds'
import { NetworkScreen } from '../screens/network/NetworkScreen'
import { FindPatient } from '../screens/patients/FindPatient'
import { PatientPage } from '../screens/patients/PatientPage'
import { SharedFile } from '../screens/shared/SharedFile'
import { Stock } from '../screens/stock/Stock'
import { TransferForm } from '../screens/transfers/TransferForm'
import { ScanPaper } from '../screens/transfers/ScanPaper'
import { Transfers } from '../screens/transfers/Transfers'
import { SignIn } from '../screens/sign-in/SignIn'
import { SessionProvider, useSession } from '../session/SessionProvider'
import { Shell } from './Shell'

// The node is on the LAN, not the internet: never wait for navigator.onLine.
const queryClient = new QueryClient({
  defaultOptions: {
    queries: { networkMode: 'always', retry: false },
    mutations: { networkMode: 'always', retry: false },
  },
})

// Hash routes: the Go server serves one page and needs no fallback.
const router = createHashRouter([
  {
    element: <Shell />,
    children: [
      { index: true, element: <Home /> },
      { path: 'network', element: <NetworkScreen /> },
      // #38: the department screens. The node checks every right; a screen
      // a role cannot use answers no_access, and the screen says why.
      { path: 'patients', element: <FindPatient /> },
      { path: 'patients/:id', element: <PatientPage /> },
      { path: 'patients/:id/shared', element: <SharedFile /> }, // S6, #43
      { path: 'beds', element: <Beds /> },
      { path: 'stock', element: <Stock /> },
      { path: 'staff', element: <Staff /> },
      { path: 'audit', element: <Audit /> },
      { path: 'hospitals', element: <Hospitals /> }, // #182
      // #45: transfers between hospitals, and the evacuation form n°03.
      { path: 'transfers', element: <Transfers /> },
      { path: 'paper', element: <ScanPaper /> }, // #46
      { path: 'transfers/out/:id/form', element: <TransferForm /> },
    ],
  },
  { path: '*', element: <Navigate to="/" replace /> },
])

function Screens() {
  const { status } = useSession()
  if (status === 'loading') return null
  if (status === 'signed-out') return <SignIn />
  return <RouterProvider router={router} />
}

export function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <LanguageProvider>
        <SessionProvider>
          <Screens />
          <MockTag />
        </SessionProvider>
      </LanguageProvider>
    </QueryClientProvider>
  )
}
